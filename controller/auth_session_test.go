package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAuthLogoutRejectsRefreshCookieSessionMismatch(t *testing.T) {
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousSecret := common.SessionSecret
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))
	model.DB = db
	common.RedisEnabled = false
	common.SessionSecret = "auth-logout-mismatch-test-secret"
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.SessionSecret = previousSecret
	})

	user := &model.User{
		Username: "logout-mismatch-user", Password: "unused", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(user).Error)
	sessionA, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "agent-a")
	require.NoError(t, err)
	sessionB, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "agent-b")
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/auth/logout", nil)
	c.Request.Header.Set("Authorization", "Bearer "+sessionA.AccessToken)
	c.Request.Header.Set("X-Auth-Session", sessionA.Session.SID)
	c.Request.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: sessionB.RefreshToken})

	AuthLogout(c)

	assert.Equal(t, http.StatusConflict, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
	assert.Equal(t, "AUTH_SESSION_MISMATCH", response.Code)
	for _, sid := range []string{sessionA.Session.SID, sessionB.Session.SID} {
		stored, err := model.GetUserSessionBySID(sid)
		require.NoError(t, err)
		assert.Equal(t, model.UserSessionStatusActive, stored.Status)
	}
}

func TestWriteAuthSessionErrorMapsSessionGrowthLimits(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name           string
		err            error
		expectedStatus int
		expectedCode   string
	}{
		{
			name:           "active session limit",
			err:            model.ErrUserSessionLimit,
			expectedStatus: http.StatusConflict,
			expectedCode:   "AUTH_SESSION_LIMIT",
		},
		{
			name:           "issuance limit",
			err:            model.ErrUserSessionIssuanceLimit,
			expectedStatus: http.StatusTooManyRequests,
			expectedCode:   "AUTH_SESSION_ISSUANCE_LIMIT",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			writeAuthSessionError(c, test.err)

			assert.Equal(t, test.expectedStatus, recorder.Code)
			var response struct {
				Success bool   `json:"success"`
				Code    string `json:"code"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.False(t, response.Success)
			assert.Equal(t, test.expectedCode, response.Code)
		})
	}
}

func TestSessionLimitDoesNotRecordRejectedLoginAsSuccessful(t *testing.T) {
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousActiveLimit := common.UserSessionActiveLimit
	previousIssuanceLimit := common.UserSessionIssuanceLimit
	previousIssuanceWindow := common.UserSessionIssuanceWindowSeconds
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))
	model.DB = db
	common.RedisEnabled = false
	common.UserSessionActiveLimit = 1
	common.UserSessionIssuanceLimit = 100
	common.UserSessionIssuanceWindowSeconds = int64(common.DefaultUserSessionIssuanceWindowSeconds)
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.UserSessionActiveLimit = previousActiveLimit
		common.UserSessionIssuanceLimit = previousIssuanceLimit
		common.UserSessionIssuanceWindowSeconds = previousIssuanceWindow
	})

	const previousLastLoginAt = int64(123)
	user := &model.User{
		Username: "rejected-login-audit-user", Password: "unused", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, LastLoginAt: previousLastLoginAt,
	}
	require.NoError(t, db.Create(user).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.UserSession{
		SID: "existing-active-session", UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
		Status: model.UserSessionStatusActive, RefreshHash: "hash", LoginMethod: "password",
		CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 3600,
	}).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/login", nil)
	setupLogin(user, nil, c)

	assert.Equal(t, http.StatusConflict, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, previousLastLoginAt, stored.LastLoginAt)
}

func TestRefreshRateLimitLeavesOriginalCookieUsableAndDefersReplayRevocation(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	parsedDSN, err := url.Parse(dsn)
	require.NoError(t, err)
	if configured := parsedDSN.Query().Get("search_path"); configured != "" {
		require.Equal(t, configured, schema)
	}
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))

	previousDB, previousType := model.DB, common.MainDatabaseType()
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	previousSecret, previousSecure := common.SessionSecret, common.SessionCookieSecure
	previousLimit, previousWindow := common.SessionRefreshRateLimitNum, common.SessionRefreshRateLimitDuration
	previousEnabled := common.SessionRefreshRateLimitEnable
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.RedisEnabled, common.RDB = previousRedis, previousClient
		common.SessionSecret, common.SessionCookieSecure = previousSecret, previousSecure
		common.SessionRefreshRateLimitNum, common.SessionRefreshRateLimitDuration = previousLimit, previousWindow
		common.SessionRefreshRateLimitEnable = previousEnabled
		_ = client.Close()
	})
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.RedisEnabled, common.RDB = true, client
	common.SessionSecret, common.SessionCookieSecure = "refresh-rate-limit-test-secret", true
	common.SessionRefreshRateLimitNum, common.SessionRefreshRateLimitDuration = 1, 10
	common.SessionRefreshRateLimitEnable = true

	user := &model.User{
		Username: "t55_" + strings.ReplaceAll(common.GetUUID(), "-", "")[:12],
		Password: "unused", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(user).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.UserSession{}).Error)
		assert.NoError(t, db.Unscoped().Delete(user).Error)
	})
	bundle, err := service.CreateLoginSession(user.Id, "password", "192.0.2.55", "test-agent")
	require.NoError(t, err)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.POST("/api/user/auth/refresh", middleware.SessionCookieOriginGuard(), RefreshAuth)
	refresh := func(token, ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/user/auth/refresh", nil)
		req.RemoteAddr = ip + ":1234"
		req.Header.Set("Origin", "http://example.com")
		if token != "" {
			req.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: token})
		}
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result
	}

	const ip = "192.0.2.55"
	crossOrigin := httptest.NewRequest(http.MethodPost, "/api/user/auth/refresh", nil)
	crossOrigin.Header.Set("Origin", "https://foreign.example")
	crossOrigin.AddCookie(&http.Cookie{Name: service.RefreshCookieName, Value: bundle.RefreshToken})
	rejected := httptest.NewRecorder()
	router.ServeHTTP(rejected, crossOrigin)
	assert.Equal(t, http.StatusForbidden, rejected.Code)
	assert.Empty(t, rejected.Header().Values("Set-Cookie"))
	// A well-formed token with the target SID and a wrong secret must not spend
	// the target session's budget.
	invalid := bundle.Session.SID + "." + strings.Repeat("A", 43)
	require.Equal(t, http.StatusUnauthorized, refresh(invalid, ip).Code)
	first := refresh(bundle.RefreshToken, ip)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	var current string
	for _, cookie := range first.Result().Cookies() {
		if cookie.Name == service.RefreshCookieName {
			current = cookie.Value
		}
	}
	require.NotEmpty(t, current)
	require.NotEqual(t, bundle.RefreshToken, current)

	for _, token := range []string{current, bundle.RefreshToken} {
		limited := refresh(token, ip)
		assert.Equal(t, http.StatusTooManyRequests, limited.Code)
		assert.Equal(t, "10", limited.Header().Get("Retry-After"))
		assert.Empty(t, limited.Header().Values("Set-Cookie"))
	}
	server.FastForward(10 * time.Second)
	// Recovering within the grace window returns the already issued Cookie.
	grace := refresh(bundle.RefreshToken, ip)
	require.Equal(t, http.StatusOK, grace.Code, grace.Body.String())
	assert.Contains(t, grace.Header().Get("Set-Cookie"), current)

	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", bundle.Session.SID).
		Update("previous_valid_until", time.Now().Unix()-1).Error)
	for range common.CriticalRateLimitNum - 1 {
		require.Equal(t, http.StatusUnauthorized, refresh("", ip).Code)
	}
	replay := refresh(bundle.RefreshToken, ip)
	require.Equal(t, http.StatusTooManyRequests, replay.Code)
	assert.Empty(t, replay.Header().Values("Set-Cookie"))
	server.FastForward(10 * time.Second)

	retried := refresh(current, ip)
	require.Equal(t, http.StatusOK, retried.Code, retried.Body.String())
	assert.NotEmpty(t, retried.Header().Get("Set-Cookie"))
	assert.NotContains(t, retried.Header().Get("Set-Cookie"), current)

	// A known replay from an IP with budget still revokes the session.
	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", bundle.Session.SID).
		Update("previous_valid_until", time.Now().Unix()-1).Error)
	require.Equal(t, http.StatusUnauthorized, refresh(current, "192.0.2.56").Code)
	stored, err := model.GetUserSessionBySID(bundle.Session.SID)
	require.NoError(t, err)
	assert.Equal(t, model.UserSessionStatusRevoked, stored.Status)
	assert.Equal(t, "refresh_reuse", stored.RevokedReason)
	revoked := refresh(current, ip)
	assert.Equal(t, http.StatusTooManyRequests, revoked.Code)
	assert.Empty(t, revoked.Header().Values("Set-Cookie"))

	expired, err := service.CreateLoginSession(user.Id, "password", ip, "test-agent")
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.UserSession{}).Where("sid = ?", expired.Session.SID).
		Update("expires_at", time.Now().Unix()-1).Error)
	assert.Equal(t, http.StatusTooManyRequests, refresh(expired.RefreshToken, ip).Code)
	server.FastForward(time.Minute)
	assert.Equal(t, http.StatusUnauthorized, refresh(expired.RefreshToken, "192.0.2.56").Code)
}
