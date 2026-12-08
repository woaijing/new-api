package middleware

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useRateLimitMiniRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()

	previousRedisEnabled := common.RedisEnabled
	previousRedisClient := common.RDB
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	require.NoError(t, redisClient.Ping(context.Background()).Err())

	common.RedisEnabled = true
	common.RDB = redisClient
	t.Cleanup(func() {
		_ = redisClient.Close()
		common.RedisEnabled = previousRedisEnabled
		common.RDB = previousRedisClient
	})

	return redisServer, redisClient
}

func performRateLimitRequest(router http.Handler, path string, remoteAddr string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.RemoteAddr = remoteAddr
	router.ServeHTTP(recorder, request)
	return recorder
}

func TestRedisIPRateLimiterThresholdTTLAndNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/limited", rateLimitFactory(2, 37, "TEST"), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	remoteAddr := "192.0.2.10:12345"
	legacyKey := "rateLimit:TEST192.0.2.10"
	_, err := redisServer.Push(legacyKey, "legacy-list-entry")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", remoteAddr).Code)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", remoteAddr).Code)
	limitedResponse := performRateLimitRequest(router, "/limited", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, limitedResponse.Code)
	assert.Equal(t, "37", limitedResponse.Header().Get("Retry-After"))

	key := redisIPRateLimitKey("TEST", "192.0.2.10")
	count, err := redisServer.Get(key)
	require.NoError(t, err)
	assert.Equal(t, "3", count)
	assert.Equal(t, 37*time.Second, redisServer.TTL(key))
	assert.True(t, redisServer.Exists(legacyKey), "the v2 counter must not touch an old list key")
}

func TestRedisUserRateLimiterUsesSharedFixedWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	router.GET(
		"/limited",
		func(c *gin.Context) { c.Set("id", 42) },
		userRateLimitFactory(1, 23, "USER"),
		func(c *gin.Context) { c.Status(http.StatusNoContent) },
	)

	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/limited", "192.0.2.20:12345").Code)
	assert.Equal(t, http.StatusTooManyRequests, performRateLimitRequest(router, "/limited", "198.51.100.20:12345").Code)

	key := redisUserRateLimitKey("USER", 42)
	assert.True(t, redisServer.Exists(key))
	assert.Equal(t, 23*time.Second, redisServer.TTL(key))
}

func TestRedisEmailVerificationRateLimiterPreservesResponseAndTTL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	redisServer, _ := useRateLimitMiniRedis(t)

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	router.GET("/verify", EmailVerificationRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	remoteAddr := "192.0.2.30:12345"
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/verify", remoteAddr).Code)
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/verify", remoteAddr).Code)
	response := performRateLimitRequest(router, "/verify", remoteAddr)
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.JSONEq(t, `{"success":false,"message":"Please wait 30 seconds before requesting another verification code.","message_key":"Please wait {{seconds}} seconds before requesting another verification code.","message_params":{"seconds":30}}`, response.Body.String())

	key := redisIPRateLimitKey(EmailVerificationRateLimitMark, "192.0.2.30")
	assert.True(t, redisServer.Exists(key))
	assert.Equal(t, time.Duration(EmailVerificationDuration)*time.Second, redisServer.TTL(key))
}

func TestRedisFixedWindowIsAtomicUnderConcurrency(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const (
		requestCount = 20
		maximumCount = 7
		duration     = int64(41)
	)
	key := redisIPRateLimitKey("CONCURRENT", "192.0.2.40")

	var allowedCount atomic.Int64
	errorsFound := make(chan error, requestCount)
	var waitGroup sync.WaitGroup
	waitGroup.Add(requestCount)
	for range requestCount {
		go func() {
			defer waitGroup.Done()
			allowed, _, _, err := redisFixedWindowTake(context.Background(), key, maximumCount, duration)
			if err != nil {
				errorsFound <- err
				return
			}
			if allowed {
				allowedCount.Add(1)
			}
		}()
	}
	waitGroup.Wait()
	close(errorsFound)
	for err := range errorsFound {
		require.NoError(t, err)
	}

	assert.Equal(t, int64(maximumCount), allowedCount.Load())
	count, err := redisServer.Get(key)
	require.NoError(t, err)
	assert.Equal(t, "20", count)
	assert.Equal(t, time.Duration(duration)*time.Second, redisServer.TTL(key))
}

func TestRedisFixedWindowResetsAtBoundary(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const duration = int64(10)
	key := redisIPRateLimitKey("BOUNDARY", "192.0.2.50")

	for range 2 {
		allowed, _, _, err := redisFixedWindowTake(context.Background(), key, 2, duration)
		require.NoError(t, err)
		assert.True(t, allowed)
	}
	allowed, _, _, err := redisFixedWindowTake(context.Background(), key, 2, duration)
	require.NoError(t, err)
	assert.False(t, allowed)

	// This reset is intentional fixed-window behavior. A client can consume one
	// full allowance immediately before and another immediately after a boundary.
	redisServer.FastForward(time.Duration(duration) * time.Second)
	for range 2 {
		allowed, _, _, err = redisFixedWindowTake(context.Background(), key, 2, duration)
		require.NoError(t, err)
		assert.True(t, allowed)
	}
}

func TestRedisFixedWindowRepairsCounterWithoutTTL(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	const duration = int64(29)
	key := redisIPRateLimitKey("MISSING-TTL", "192.0.2.51")
	redisServer.Set(key, "5")

	allowed, count, ttl, err := redisFixedWindowTake(context.Background(), key, 3, duration)
	require.NoError(t, err)
	assert.False(t, allowed)
	assert.Equal(t, int64(6), count)
	assert.Equal(t, duration, ttl)
	assert.Equal(t, time.Duration(duration)*time.Second, redisServer.TTL(key))

	redisServer.FastForward(time.Duration(duration) * time.Second)
	assert.False(t, redisServer.Exists(key), "a recovered counter must not remain permanently rate-limited")
}

type rateLimitRedisCommands struct {
	redis.Hook
	calls int
}

func (h *rateLimitRedisCommands) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	h.calls++
	return ctx, nil
}

func (*rateLimitRedisCommands) AfterProcess(context.Context, redis.Cmder) error { return nil }

func TestRedisFailurePolicies(t *testing.T) {
	const childEnv = "T26_RATE_LIMIT_BREAKER_TEST"
	if os.Getenv(childEnv) != "1" {
		// The production probe has process lifetime. Keep its global state out
		// of the other middleware tests.
		t.Setenv(childEnv, "1")
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRedisFailurePolicies$")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	redisServer := miniredis.RunT(t)
	t.Setenv("REDIS_CONN_STRING", "redis://"+redisServer.Addr())
	t.Setenv("REDIS_FAILURE_THRESHOLD", "2")
	t.Setenv("REDIS_PROBE_INITIAL_MS", "20")
	t.Setenv("REDIS_PROBE_MAX_MS", "100")
	t.Setenv("REDIS_PROBE_SUCCESSES", "2")
	require.NoError(t, common.InitRedisClient())
	require.True(t, common.RedisHealthy())
	t.Cleanup(func() { _ = common.RDB.Close() })
	commands := &rateLimitRedisCommands{}
	common.RDB.AddHook(commands)

	var logs bytes.Buffer
	gin.DefaultErrorWriter = &logs
	common.GlobalApiRateLimitEnable = true
	common.GlobalApiRateLimitNum = 2
	common.GlobalApiRateLimitDuration = 30
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 1
	common.CriticalRateLimitDuration = 30
	setting.ModelRequestRateLimitEnabled = true
	setting.ModelRequestRateLimitDurationMinutes = 1
	setting.ModelRequestRateLimitCount = 0
	setting.ModelRequestRateLimitSuccessCount = 1

	router := gin.New()
	require.NoError(t, router.SetTrustedProxies(nil))
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	router.GET("/api/status", GlobalAPIRateLimit(), ok)
	router.POST("/api/user/login", CriticalRateLimit(), ok)
	router.GET("/user", func(c *gin.Context) { c.Set("id", 7) }, UserCriticalRateLimit("test"), ok)
	router.GET("/email", EmailVerificationRateLimit(), ok)
	router.GET("/model", func(c *gin.Context) { c.Set("id", 8) }, ModelRequestRateLimit(), ok)

	const ip = "192.0.2.60:12345"
	assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/api/status", ip).Code)

	redisServer.Close()
	for range 2 {
		assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/api/status", ip).Code)
	}
	require.False(t, common.RedisHealthy())
	require.Equal(t, 3, commands.calls, "one healthy request and two failed Redis commands")

	status := performRateLimitRequest(router, "/api/status", ip)
	assert.Equal(t, http.StatusTooManyRequests, status.Code)
	assert.Equal(t, "30", status.Header().Get("Retry-After"))

	for _, tc := range []struct {
		method, path string
		limit        int
	}{
		{http.MethodPost, "/api/user/login", 1},
		{http.MethodGet, "/user", 1},
		{http.MethodGet, "/email", 2},
		{http.MethodGet, "/model", 1},
	} {
		for attempt := range tc.limit + 1 {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.RemoteAddr = ip
			if tc.path == "/user" && attempt == tc.limit {
				req.RemoteAddr = "192.0.2.61:12345"
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if attempt < tc.limit {
				assert.Equal(t, http.StatusOK, response.Code, tc.path)
			} else {
				assert.Equal(t, http.StatusTooManyRequests, response.Code, tc.path)
			}
		}
	}
	assert.Equal(t, 3, commands.calls, "open breaker must bypass Redis commands")
	assert.Equal(t, 1, strings.Count(logs.String(), "Redis rate limiting unavailable"))

	require.NoError(t, redisServer.Restart())
	require.Eventually(t, common.RedisHealthy, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, http.StatusOK, performRateLimitRequest(router, "/api/status", ip).Code)
	assert.Equal(t, 4, commands.calls, "the request returned to Redis after recovery")
	assert.Equal(t, http.StatusTooManyRequests, performRateLimitRequest(router, "/api/status", ip).Code)
}

func TestRedisRateLimiterRequestContextErrors(t *testing.T) {
	useRateLimitMiniRedis(t)

	canceledContext := func() context.Context {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx
	}
	expiredContext := func() context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		cancel()
		return ctx
	}

	tests := []struct {
		name       string
		path       string
		requestCtx func() context.Context
		wantStatus int
		wantLogged bool
	}{
		{name: "IP limiter client canceled", path: "/ip", requestCtx: canceledContext, wantStatus: 499},
		{name: "user limiter client canceled", path: "/user", requestCtx: canceledContext, wantStatus: 499},
		{name: "IP limiter deadline exceeded", path: "/ip", requestCtx: expiredContext, wantStatus: http.StatusInternalServerError, wantLogged: true},
		{name: "user limiter deadline exceeded", path: "/user", requestCtx: expiredContext, wantStatus: http.StatusInternalServerError, wantLogged: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			common.LogWriterMu.Lock()
			previousErrorWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			restoreErrorWriter := func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = previousErrorWriter
				common.LogWriterMu.Unlock()
			}
			t.Cleanup(restoreErrorWriter)

			downstreamCalled := false
			downstream := func(c *gin.Context) {
				downstreamCalled = true
				c.Status(http.StatusNoContent)
			}
			router := gin.New()
			require.NoError(t, router.SetTrustedProxies(nil))
			router.GET("/ip", rateLimitFactory(1, 30, "CTX-IP"), downstream)
			router.GET("/user", func(c *gin.Context) { c.Set("id", 9) }, userRateLimitFactory(1, 30, "CTX-USER"), downstream)

			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(tt.requestCtx(), http.MethodGet, tt.path, nil)
			request.RemoteAddr = "192.0.2.63:12345"
			router.ServeHTTP(recorder, request)
			restoreErrorWriter()

			assert.Equal(t, tt.wantStatus, recorder.Code)
			assert.Empty(t, recorder.Body.String())
			assert.False(t, downstreamCalled)
			assert.Equal(t, tt.wantLogged, strings.Contains(logs.String(), "rate limit check failed"), logs.String())
		})
	}
}

func TestGlobalWebRateLimitCountsFrontendFilesInStaticBucket(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousWebEnable, previousWebNum, previousWebDuration := common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration
	previousStaticEnable, previousStaticNum, previousStaticDuration := common.GlobalStaticRateLimitEnable, common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration
	t.Cleanup(func() {
		common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = previousWebEnable, previousWebNum, previousWebDuration
		common.GlobalStaticRateLimitEnable, common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration = previousStaticEnable, previousStaticNum, previousStaticDuration
	})
	common.GlobalWebRateLimitEnable, common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration = true, 2, 41
	common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration = 2, 43

	frontendDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(frontendDir, "static", "js"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(frontendDir, "static", "js", "app.js"), []byte("app"), 0o644))
	frontendFS := static.LocalFile(frontendDir, false)

	const clientIP = "192.0.2.70"
	const remoteAddr = clientIP + ":12345"

	t.Run("static limiter disabled by default", func(t *testing.T) {
		redisServer, _ := useRateLimitMiniRedis(t)
		common.GlobalStaticRateLimitEnable = false
		router := gin.New()
		require.NoError(t, router.SetTrustedProxies(nil))
		router.NoRoute(GlobalWebRateLimit(frontendFS), func(c *gin.Context) { c.Status(http.StatusNoContent) })

		for range 5 {
			assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		}
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/channels", remoteAddr).Code)
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/missing.js", remoteAddr).Code)
		pageResponse := performRateLimitRequest(router, "/channels", remoteAddr)
		assert.Equal(t, http.StatusTooManyRequests, pageResponse.Code)
		assert.Equal(t, "41", pageResponse.Header().Get("Retry-After"))

		webCount, err := redisServer.Get(redisIPRateLimitKey("GW", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "3", webCount)
		assert.False(t, redisServer.Exists(redisIPRateLimitKey("GS", clientIP)))
	})

	t.Run("static limiter enabled uses its own bucket", func(t *testing.T) {
		redisServer, _ := useRateLimitMiniRedis(t)
		common.GlobalStaticRateLimitEnable = true
		router := gin.New()
		require.NoError(t, router.SetTrustedProxies(nil))
		router.NoRoute(GlobalWebRateLimit(frontendFS), func(c *gin.Context) { c.Status(http.StatusNoContent) })

		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/static/js/app.js", remoteAddr).Code)
		staticResponse := performRateLimitRequest(router, "/static/js/app.js", remoteAddr)
		assert.Equal(t, http.StatusTooManyRequests, staticResponse.Code)
		assert.Equal(t, "43", staticResponse.Header().Get("Retry-After"))
		assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/channels", remoteAddr).Code)

		staticCount, err := redisServer.Get(redisIPRateLimitKey("GS", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "3", staticCount)
		webCount, err := redisServer.Get(redisIPRateLimitKey("GW", clientIP))
		require.NoError(t, err)
		assert.Equal(t, "1", webCount)
	})
}

func TestSessionRefreshRateLimitSeparatesLoginSessionsAndInvalidCredentials(t *testing.T) {
	require.Equal(t, 20, common.CriticalRateLimitNum)
	require.EqualValues(t, 20*60, common.CriticalRateLimitDuration)
	require.Equal(t, 120, common.SessionRefreshRateLimitNum)
	require.EqualValues(t, 20*60, common.SessionRefreshRateLimitDuration)
	previousRedis, previousCritical := common.RedisEnabled, common.CriticalRateLimitEnable
	previousRefresh := common.SessionRefreshRateLimitEnable
	t.Cleanup(func() {
		common.RedisEnabled, common.CriticalRateLimitEnable = previousRedis, previousCritical
		common.SessionRefreshRateLimitEnable = previousRefresh
	})
	common.CriticalRateLimitEnable, common.SessionRefreshRateLimitEnable = true, true

	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			common.RedisEnabled = false
			var redisServer *miniredis.Miniredis
			if backend == "redis" {
				redisServer, _ = useRateLimitMiniRedis(t)
			}
			router := gin.New()
			require.NoError(t, router.SetTrustedProxies(nil))
			router.GET("/login", CriticalRateLimit(), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			for path, sid := range map[string]string{
				"/session-a": common.GetUUID(),
				"/session-b": common.GetUUID(),
				"/invalid":   "",
			} {
				router.GET(path, func(c *gin.Context) {
					if AllowSessionRefresh(c, sid) {
						c.Status(http.StatusNoContent)
					}
				})
			}
			take := func(path, ip string) *httptest.ResponseRecorder {
				return performRateLimitRequest(router, path, ip+":1234")
			}
			const ip = "192.0.2.55"
			for range 120 {
				require.Equal(t, http.StatusNoContent, take("/session-a", ip).Code)
			}
			limitedSession := take("/session-a", ip)
			assert.Equal(t, http.StatusTooManyRequests, limitedSession.Code)
			assert.Equal(t, "1200", limitedSession.Header().Get("Retry-After"))
			for range 20 {
				require.Equal(t, http.StatusNoContent, take("/login", ip).Code)
				require.Equal(t, http.StatusNoContent, take("/invalid", ip).Code)
			}
			login := take("/login", ip)
			assert.Equal(t, http.StatusTooManyRequests, login.Code)
			assert.Equal(t, "1200", login.Header().Get("Retry-After"))
			assert.Equal(t, http.StatusTooManyRequests, take("/invalid", ip).Code)
			assert.Equal(t, http.StatusNoContent, take("/session-b", ip).Code)
			assert.Equal(t, http.StatusNoContent, take("/invalid", "192.0.2.56").Code)
			if redisServer != nil {
				redisServer.FastForward(20 * time.Minute)
				assert.Equal(t, http.StatusNoContent, take("/login", ip).Code)
			}
		})
	}
}
