package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestSupplierOnboardingPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	parsedDSN, err := url.Parse(dsn)
	require.NoError(t, err)
	if configured := parsedDSN.Query().Get("search_path"); configured != "" {
		require.Equal(t, configured, schema)
	}
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldMemory, oldMaster, oldRedis := common.MemoryCacheEnabled, common.IsMasterNode, common.RedisEnabled
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.MemoryCacheEnabled, common.IsMasterNode, common.RedisEnabled = true, false, false
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.MemoryCacheEnabled, common.IsMasterNode, common.RedisEnabled = oldMemory, oldMaster, oldRedis
	})
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.UserSession{}, &model.UserAccessToken{},
		&model.CasbinRule{}, &model.AuthzRole{}, &model.Channel{}, &model.Ability{}, &model.AuditLog{}, &model.SystemTask{}))
	require.NoError(t, authz.Init(db))

	keys := []string{"GroupRatio", "UserUsableGroups", "AutoGroups", supplier_setting.ProfilesOption, model.SupplierOnboardingOption}
	var previous []model.Option
	require.NoError(t, db.Where("key IN ?", keys).Find(&previous).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("key IN ?", keys).Delete(&model.Option{}).Error)
		if len(previous) != 0 {
			assert.NoError(t, db.Create(&previous).Error)
		}
		model.InitOptionMap()
	})
	options := []model.Option{
		{Key: "GroupRatio", Value: `{"default":1,"t27-house":2}`},
		{Key: "UserUsableGroups", Value: `{"default":"Default","auto":"Auto","t27-house":"House"}`},
		{Key: "AutoGroups", Value: `["t27-house"]`},
		{Key: supplier_setting.ProfilesOption, Value: `{"t27-house":{"display_name":"House"}}`},
		{Key: model.SupplierOnboardingOption, Value: `{"applications_enabled":true,"default_commission_bps":2000,"ratio_min":0.001,"ratio_max":3}`},
	}
	require.NoError(t, db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&options).Error)
	require.NoError(t, db.AutoMigrate(&model.Supplier{}))
	model.InitOptionMap()

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	run := fmt.Sprintf("%x", time.Now().UnixNano())
	createUser := func(prefix string, role int) (int, string) {
		name := prefix + run
		user := model.User{Username: name, AffCode: common.GetUUID()[:8], Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.Supplier{}).Error)
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.UserSession{}).Error)
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.AuditLog{}).Error)
			assert.NoError(t, db.Unscoped().Delete(&user).Error)
		})
		session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "t27-test")
		require.NoError(t, err)
		return user.Id, session.AccessToken
	}
	rootID, root := createUser("r", common.RoleRootUser)
	_, admin := createUser("m", common.RoleAdminUser)
	aUserID, a := createUser("a", common.RoleCommonUser)
	_, b := createUser("b", common.RoleCommonUser)
	outsiderID, outsider := createUser("u", common.RoleCommonUser)

	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		return response
	}
	check := func(method, path, token, body string, status int) *httptest.ResponseRecorder {
		response := request(method, path, token, body)
		require.Equal(t, status, response.Code, "%s %s: %s", method, path, response.Body.String())
		return response
	}
	readSupplier := func(response *httptest.ResponseRecorder) model.Supplier {
		var payload struct {
			Success bool
			Data    model.Supplier
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		require.True(t, payload.Success, response.Body.String())
		return payload.Data
	}
	const apply = "/api/supplier/apply"
	const list = "/api/admin/suppliers"
	const self = "/api/supplier/self"
	const profile = "/api/supplier/profile"
	const application = "/api/supplier/application"
	const applicationA = `{"display_name":"Supplier A","contact":"private-a@example.test"}`
	check(http.MethodGet, self, "", "", http.StatusUnauthorized)
	check(http.MethodGet, self, outsider, "", http.StatusForbidden)
	check(http.MethodGet, list, outsider, "", http.StatusForbidden)
	check(http.MethodGet, list, admin, "", http.StatusForbidden)
	check(http.MethodPost, apply, admin, applicationA, http.StatusForbidden)
	require.NoError(t, model.UpdateOption(model.SupplierOnboardingOption, `{"applications_enabled":false}`))
	check(http.MethodPost, apply, outsider, applicationA, http.StatusForbidden)
	require.NoError(t, model.UpdateOption(model.SupplierOnboardingOption, `{"applications_enabled":true}`))

	supplierA := readSupplier(check(http.MethodPost, apply, a, applicationA, http.StatusOK))
	assert.Equal(t, model.SupplierPending, supplierA.Status)
	assert.Nil(t, supplierA.GroupName)
	assert.Equal(t, 2000, supplierA.CommissionBPS)
	check(http.MethodGet, self, a, "", http.StatusForbidden)
	check(http.MethodPost, apply, a, applicationA, http.StatusConflict)
	aPath := fmt.Sprintf("%s/%d", list, supplierA.ID)
	check(http.MethodPost, aPath+"/approve", root, `{"group_name":"t27-house"}`, http.StatusConflict)
	check(http.MethodPost, aPath+"/reject", root, `{"review_note":"Need details"}`, http.StatusOK)
	rejected := readSupplier(check(http.MethodGet, application, a, "", http.StatusOK))
	assert.Equal(t, model.SupplierRejected, rejected.Status)
	assert.Equal(t, "Need details", rejected.ReviewNote)
	assert.Equal(t, rootID, *rejected.ReviewedBy)
	reapplied := readSupplier(check(http.MethodPost, apply, a, applicationA, http.StatusOK))
	assert.Equal(t, supplierA.ID, reapplied.ID)
	assert.Equal(t, model.SupplierPending, reapplied.Status)
	assert.Empty(t, reapplied.ReviewNote)
	assert.Nil(t, reapplied.ReviewedBy)

	var duplicateRequests sync.WaitGroup
	duplicateStart := make(chan struct{})
	responses := make([]*httptest.ResponseRecorder, 2)
	for i := range responses {
		duplicateRequests.Go(func() {
			<-duplicateStart
			responses[i] = request(http.MethodPost, apply, b, `{"display_name":"Supplier B","contact":"private-b@example.test"}`)
		})
	}
	close(duplicateStart)
	duplicateRequests.Wait()
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, []int{responses[0].Code, responses[1].Code})
	supplierB := readSupplier(check(http.MethodGet, application, b, "", http.StatusOK))
	bPath := fmt.Sprintf("%s/%d", list, supplierB.ID)
	require.NoError(t, db.AutoMigrate(&model.Supplier{}))
	var retainedOption model.Option
	require.NoError(t, db.Where("key = ?", "GroupRatio").Take(&retainedOption).Error)
	assert.JSONEq(t, options[0].Value, retainedOption.Value)
	assert.Equal(t, supplierA.ID, readSupplier(check(http.MethodGet, application, a, "", http.StatusOK)).ID)
	require.Error(t, db.Create(&model.Supplier{UserID: aUserID, Status: model.SupplierPending, DisplayName: "duplicate"}).Error)

	check(http.MethodPost, aPath+"/approve", root, `{"commission_bps":10001}`, http.StatusBadRequest)
	assert.Equal(t, model.SupplierPending, readSupplier(check(http.MethodGet, application, a, "", http.StatusOK)).Status)
	assert.NotContains(t, setting.GetAutoGroups(), fmt.Sprintf("sup-%d", supplierA.ID))

	var wg sync.WaitGroup
	start := make(chan struct{})
	var approval *httptest.ResponseRecorder
	var updateErr error
	wg.Go(func() {
		<-start
		approval = request(http.MethodPost, aPath+"/approve", root, `{"commission_bps":1234,"ratio_min":0.01,"review_note":"Approved"}`)
	})
	wg.Go(func() {
		<-start
		updateErr = model.UpdateOption("GroupRatio", `{"default":1,"t27-house":2.5}`)
	})
	close(start)
	wg.Wait()
	require.NoError(t, updateErr)
	require.Equal(t, http.StatusOK, approval.Code, approval.Body.String())
	supplierA = readSupplier(approval)
	require.NotNil(t, supplierA.GroupName)
	aGroup := *supplierA.GroupName
	assert.Equal(t, fmt.Sprintf("sup-%d", supplierA.ID), aGroup)
	assert.Equal(t, "Approved", supplierA.ReviewNote)
	assert.Equal(t, 1234, supplierA.CommissionBPS)
	assert.Equal(t, 2.5, ratio_setting.GetGroupRatioCopy()["t27-house"])
	assert.Equal(t, float64(1), ratio_setting.GetGroupRatioCopy()[aGroup])
	assert.Contains(t, setting.GetAutoGroups(), aGroup)
	assert.Equal(t, "Supplier A", setting.GetUserUsableGroupsCopy()[aGroup])
	assert.Equal(t, "Supplier A", supplier_setting.GetProfile(aGroup).DisplayName)

	check(http.MethodPost, bPath+"/approve", root, fmt.Sprintf(`{"group_name":%q}`, aGroup), http.StatusConflict)
	bGroup := "t27-b-" + run
	check(http.MethodPost, bPath+"/approve", root, fmt.Sprintf(`{"group_name":%q}`, bGroup), http.StatusOK)
	require.Error(t, db.Create(&model.Supplier{UserID: -aUserID, Status: model.SupplierActive, GroupName: supplierA.GroupName}).Error)
	check(http.MethodPost, apply, a, applicationA, http.StatusConflict)
	assert.NotContains(t, check(http.MethodGet, self, a, "", http.StatusOK).Body.String(), "private-b@example.test")
	check(http.MethodGet, bPath, a, "", http.StatusForbidden)
	check(http.MethodPut, profile, a, fmt.Sprintf(`{"id":%d,"group_name":%q,"display_name":"Stolen"}`, supplierB.ID, bGroup), http.StatusBadRequest)
	check(http.MethodPut, profile, a, `{"sort":999,"hidden":true}`, http.StatusBadRequest)
	check(http.MethodPut, profile, a, `{"display_name":"A Updated","tags":["live"]}`, http.StatusOK)
	assert.Equal(t, "A Updated", supplier_setting.GetProfile(aGroup).DisplayName)
	assert.Equal(t, "Supplier B", supplier_setting.GetProfile(bGroup).DisplayName)
	require.NoError(t, model.UpdateOption(supplier_setting.ProfilesOption, fmt.Sprintf(`{%q:{"display_name":"Supplier A","sort":20,"hidden":true}}`, aGroup)))
	check(http.MethodPut, profile, a, `{"description":"Owner profile"}`, http.StatusOK)
	aProfile := supplier_setting.GetProfile(aGroup)
	assert.Equal(t, "A Updated", aProfile.DisplayName)
	assert.Equal(t, "Owner profile", aProfile.Description)
	assert.Equal(t, []string{"live"}, aProfile.Tags)
	assert.Equal(t, 20, aProfile.Sort)
	assert.True(t, aProfile.Hidden)
	assert.Equal(t, "Supplier B", supplier_setting.GetProfile(bGroup).DisplayName)
	check(http.MethodPut, aPath, root, `{"ratio_min":null,"ratio_max":2}`, http.StatusOK)
	assert.Contains(t, check(http.MethodGet, self, a, "", http.StatusOK).Body.String(), `"effective_ratio_min":0.001`)
	assert.Contains(t, check(http.MethodGet, list+"?status=active&p=1&page_size=1", root, "", http.StatusOK).Body.String(), `"page_size":1`)
	check(http.MethodPut, "/api/option/", root, `{"key":"GroupRatio","value":"{}","expected_value":"{}"}`, http.StatusConflict)

	channelModel := "t27-model-" + run
	var supplierChannelID int
	for _, group := range []string{aGroup, "t27-house"} {
		channel := model.Channel{Name: channelModel + group, Models: channelModel, Group: group, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI}
		require.NoError(t, channel.Insert())
		if group == aGroup {
			supplierChannelID = channel.Id
		}
		t.Cleanup(func() { assert.NoError(t, channel.Delete()) })
	}
	model.InitChannelCache()
	var queries atomic.Int64
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("t27:count", func(*gorm.DB) { queries.Add(1) }))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove("t27:count")) })
	selectGroup := func(group, wantGroup string, pin bool) {
		t.Helper()
		before := queries.Load()
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
		if group == "auto" && !pin {
			common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{aGroup, "t27-house"})
		}
		if pin {
			service.GetChannelConstraints(ctx).AddPin(dto.ChannelPin{ChannelId: supplierChannelID, Source: dto.PinSourceToken, Rank: dto.PinRankToken})
		}
		channel, _, selectErr := service.SelectChannelForRequest(ctx, channelModel, &service.RetryParam{Ctx: ctx, ModelName: channelModel, TokenGroup: group})
		if wantGroup != "" {
			require.Nil(t, selectErr)
			require.NotNil(t, channel)
			assert.Equal(t, wantGroup, channel.Group)
		} else {
			require.NotNil(t, selectErr)
			assert.Equal(t, http.StatusForbidden, selectErr.StatusCode)
		}
		assert.Equal(t, before, queries.Load(), "warm route selection queried PostgreSQL")
	}
	selectGroup(aGroup, aGroup, false)
	selectGroup("auto", aGroup, false)
	selectGroup("auto", aGroup, true)
	check(http.MethodPost, aPath+"/suspend", root, "", http.StatusOK)
	selectGroup(aGroup, "", false)
	selectGroup("auto", "t27-house", false)
	selectGroup("auto", "", true)
	selectGroup("t27-house", "t27-house", false)
	check(http.MethodGet, self, a, "", http.StatusOK)
	check(http.MethodPut, profile, a, `{"description":"paused"}`, http.StatusForbidden)
	require.NoError(t, model.RefreshSupplierRouting())
	selectGroup(aGroup, "", false)
	check(http.MethodPost, aPath+"/resume", root, "", http.StatusOK)
	selectGroup(aGroup, aGroup, false)
	selectGroup("auto", aGroup, false)

	t.Run("user blocks", func(t *testing.T) {
		const blockPath = "/api/supplier/user-blocks"
		const nonexistentID = 1 << 30
		supplierID := supplierA.ID
		adminPath := aPath + "/user-blocks"
		require.NoError(t, db.AutoMigrate(&model.SupplierUserBlock{}))
		t.Cleanup(func() {
			assert.NoError(t, db.Where("supplier_id = ?", supplierID).Delete(&model.SupplierUserBlock{}).Error)
			assert.NoError(t, model.RefreshSupplierUserBlocks())
		})
		target := fmt.Sprintf(`{"user_id":%d,"reason":"test"}`, outsiderID)
		absent := fmt.Sprintf(`{"user_id":%d}`, nonexistentID)
		targetPath := fmt.Sprintf("/%d", outsiderID)
		absentPath := fmt.Sprintf("/%d", nonexistentID)
		require.NoError(t, model.UpdateOption(model.SupplierOnboardingOption, `{"max_blocked_users":2}`))

		newRoute := func(userID int, groups ...string) *gin.Context {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			ctx.Request.Header.Set("X-Block-Affinity", run)
			ctx.Set("id", userID)
			common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, groups)
			return ctx
		}
		assertRoute := func(ctx *gin.Context, group, want string) *service.ChannelSelectError {
			t.Helper()
			before := queries.Load()
			channel, selected, selectErr := service.SelectChannelForRequest(ctx, channelModel, &service.RetryParam{Ctx: ctx, ModelName: channelModel, TokenGroup: group})
			assert.Equal(t, before, queries.Load(), "warm route selection queried PostgreSQL")
			if want == "" {
				require.NotNil(t, selectErr)
				return selectErr
			}
			require.Nil(t, selectErr)
			require.NotNil(t, channel)
			assert.Equal(t, want, selected)
			return nil
		}

		require.NoError(t, db.AutoMigrate(&model.Token{}))
		keys := map[string]string{"auto": "autot35" + run, aGroup: "fixedt35" + run}
		for group, key := range keys {
			token := model.Token{UserId: outsiderID, Name: key, Key: key, Group: group,
				Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
			if group == "auto" {
				require.NoError(t, token.SetAutoGroups([]string{aGroup, "t27-house"}))
			}
			require.NoError(t, db.Create(&token).Error)
			t.Cleanup(func() { assert.NoError(t, db.Unscoped().Delete(&token).Error) })
		}
		relayRouter := gin.New()
		relayRouter.GET("/v1/route", middleware.TokenAuth(), func(c *gin.Context) {
			group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			before := queries.Load()
			_, selected, selectErr := service.SelectChannelForRequest(c, channelModel, &service.RetryParam{Ctx: c, ModelName: channelModel, TokenGroup: group})
			assert.Equal(t, before, queries.Load(), "warm route selection queried PostgreSQL after authentication")
			if selectErr != nil {
				c.String(selectErr.StatusCode, string(selectErr.Code))
				return
			}
			c.String(http.StatusOK, selected)
		})
		checkKey := func(group string, status int, result string) {
			t.Helper()
			req := httptest.NewRequest(http.MethodGet, "/v1/route", nil)
			req.Header.Set("Authorization", "Bearer sk-"+keys[group])
			response := httptest.NewRecorder()
			relayRouter.ServeHTTP(response, req)
			require.Equal(t, status, response.Code, response.Body.String())
			assert.Equal(t, result, response.Body.String())
		}
		checkKey(aGroup, http.StatusOK, aGroup)
		checkKey("auto", http.StatusOK, aGroup)

		affinity := operation_setting.GetChannelAffinitySetting()
		previousAffinity := *affinity
		t.Cleanup(func() { *affinity = previousAffinity })
		affinity.Enabled = true
		affinity.Rules = []operation_setting.ChannelAffinityRule{{
			Name: "supplier-block-" + run, ModelRegex: []string{"^" + regexp.QuoteMeta(channelModel) + "$"},
			KeySources:      []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Block-Affinity"}},
			IncludeRuleName: true, SessionMode: "strict",
		}}
		warm := newRoute(outsiderID, "t27-house", aGroup)
		assertRoute(warm, "auto", "t27-house")
		service.RecordChannelAffinity(warm, supplierChannelID)
		t.Cleanup(func() { service.ClearCurrentChannelAffinityCache(warm) })
		assertRoute(newRoute(outsiderID, "t27-house", aGroup), "auto", aGroup)

		retryCtx := newRoute(outsiderID, aGroup, "t27-house")
		common.SetContextKey(retryCtx, constant.ContextKeyTokenCrossGroupRetry, true)
		retry := &service.RetryParam{Ctx: retryCtx, ModelName: channelModel, TokenGroup: "auto"}
		before := queries.Load()
		_, group, err := service.CacheGetRandomSatisfiedChannel(retry)
		require.NoError(t, err)
		require.Equal(t, aGroup, group)
		assert.Equal(t, before, queries.Load())
		only := &service.RetryParam{Ctx: newRoute(outsiderID, aGroup), ModelName: channelModel, TokenGroup: "auto"}
		_, _, err = service.CacheGetRandomSatisfiedChannel(only)
		require.NoError(t, err)

		check(http.MethodPost, blockPath, "", target, http.StatusUnauthorized)
		existsResult := check(http.MethodPost, blockPath, a, target, http.StatusOK)
		absentResult := check(http.MethodPost, blockPath, a, absent, http.StatusOK)
		assert.JSONEq(t, existsResult.Body.String(), absentResult.Body.String())
		checkKey(aGroup, http.StatusForbidden, "access_denied")
		checkKey("auto", http.StatusOK, "t27-house")
		check(http.MethodPost, blockPath, a, target, http.StatusOK)
		assert.Contains(t, check(http.MethodPost, blockPath, a, `{"user_id":1073741825}`, http.StatusConflict).Body.String(), "SUPPLIER_USER_BLOCK_LIMIT")
		check(http.MethodGet, adminPath, b, "", http.StatusForbidden)
		check(http.MethodDelete, adminPath+targetPath, b, "", http.StatusForbidden)
		check(http.MethodPost, blockPath, b, fmt.Sprintf(`{"user_id":%d,"supplier_id":%d}`, outsiderID, supplierID), http.StatusBadRequest)
		check(http.MethodDelete, blockPath+targetPath, b, "", http.StatusOK)
		assert.Contains(t, check(http.MethodGet, blockPath+"?supplier_id="+fmt.Sprint(supplierID), b, "", http.StatusOK).Body.String(), `"total":0`)
		assert.Contains(t, check(http.MethodGet, adminPath+"?page_size=1", root, "", http.StatusOK).Body.String(), `"total":2`)
		require.NoError(t, db.AutoMigrate(&model.SupplierUserBlock{}))
		duplicate := model.SupplierUserBlock{SupplierID: supplierID, UserID: outsiderID}
		require.Error(t, db.Create(&duplicate).Error)

		before = queries.Load()
		retry.IncreaseRetry()
		_, group, err = service.CacheGetRandomSatisfiedChannel(retry)
		require.NoError(t, err)
		assert.Equal(t, "t27-house", group)
		assert.Equal(t, before, queries.Load())
		only.IncreaseRetry()
		_, _, err = service.CacheGetRandomSatisfiedChannel(only)
		assert.ErrorIs(t, err, service.ErrSuppliersDisabled)
		assert.Equal(t, before, queries.Load())
		assertRoute(newRoute(outsiderID, aGroup, "t27-house"), "auto", "t27-house")
		assertRoute(newRoute(aUserID, aGroup, "t27-house"), "auto", aGroup)
		assertRoute(newRoute(outsiderID, "t27-house", aGroup), "auto", "t27-house")
		fixed := assertRoute(newRoute(outsiderID), aGroup, "")
		auto := assertRoute(newRoute(outsiderID, aGroup), "auto", "")
		disabled := newRoute(aUserID, aGroup)
		common.SetContextKey(disabled, constant.ContextKeyUserSetting, relaydto.UserSetting{DisabledSuppliers: map[string][]string{channelModel: {aGroup}}})
		assert.Equal(t, assertRoute(disabled, "auto", ""), fixed)
		assert.Equal(t, fixed, auto)
		assert.Equal(t, http.StatusForbidden, fixed.StatusCode)

		// A database change (as from another node) is applied on refresh.
		require.NoError(t, db.Delete(&duplicate).Error)
		assertRoute(newRoute(outsiderID), aGroup, "")
		require.NoError(t, model.RefreshSupplierUserBlocks())
		assertRoute(newRoute(outsiderID), aGroup, aGroup)
		check(http.MethodPost, blockPath, a, target, http.StatusOK)
		check(http.MethodPost, aPath+"/suspend", root, "", http.StatusOK)
		check(http.MethodGet, blockPath, a, "", http.StatusOK)
		check(http.MethodDelete, blockPath+absentPath, a, "", http.StatusForbidden)
		check(http.MethodDelete, adminPath+targetPath, root, "", http.StatusOK)
		check(http.MethodPost, aPath+"/resume", root, "", http.StatusOK)
		check(http.MethodDelete, blockPath+absentPath, a, "", http.StatusOK)
		assertRoute(newRoute(outsiderID), aGroup, aGroup)
		checkKey(aGroup, http.StatusOK, aGroup)
		checkKey("auto", http.StatusOK, aGroup)
	})

	identity, err := service.ParseAccessToken(a)
	require.NoError(t, err)
	revoked, err := model.RevokeUserSession(aUserID, identity.SessionID, "t27-test")
	require.NoError(t, err)
	require.True(t, revoked)
	check(http.MethodGet, self, a, "", http.StatusUnauthorized)
	check(http.MethodPut, profile, a, `{"description":"revoked"}`, http.StatusUnauthorized)

	var auditCount int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("user_id = ? AND route LIKE ? AND success = ?", rootID, list+"%", true).Count(&auditCount).Error)
	assert.GreaterOrEqual(t, auditCount, int64(6))
}

func TestSupplierDataPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	require.NotEmpty(t, schema)
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.Supplier{}, &model.Channel{}, &model.Log{}))

	main := db.Begin()
	require.NoError(t, main.Error)
	t.Cleanup(func() { assert.NoError(t, main.Rollback().Error) })
	logs := db.Begin()
	require.NoError(t, logs.Error)
	t.Cleanup(func() { assert.NoError(t, logs.Rollback().Error) })
	require.NoError(t, logs.Exec("CREATE TEMP TABLE logs (LIKE t31.logs INCLUDING ALL) ON COMMIT DROP").Error)

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMemory, oldRedis := common.MemoryCacheEnabled, common.RedisEnabled
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB, model.LOG_DB = main, logs
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.MemoryCacheEnabled, common.RedisEnabled = oldMemory, oldRedis
		common.SetDatabaseTypes(oldMainType, oldLogType)
	})

	run := fmt.Sprintf("%x", time.Now().UnixNano())
	groupA, groupB, house := "t31-a-"+run, "t31-b-"+run, "default"
	createToken := func(prefix, group string) string {
		user := model.User{Username: prefix + run, AffCode: common.GetUUID()[:8], Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: house, AuthVersion: 1}
		require.NoError(t, main.Create(&user).Error)
		if group != "" {
			require.NoError(t, main.Create(&model.Supplier{UserID: user.Id, GroupName: &group, Status: model.SupplierActive}).Error)
		}
		session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "t31-test")
		require.NoError(t, err)
		return session.AccessToken
	}
	tokenA, tokenB, outsider := createToken("a", groupA), createToken("b", groupB), createToken("x", "")
	channels := []model.Channel{
		{Name: "owned-a", Group: groupA}, {Name: "owned-b", Group: groupB},
		{Name: "house-private", Group: house}, {Name: "shared-private", Group: groupA + "," + house},
	}
	require.NoError(t, main.Create(&channels).Error)

	const day int64 = 1767225600
	const sensitive = `{"cache_tokens":7,"cache_creation_tokens":3,"CACHE_TOKENS":99,"admin_info":{"secret":"private-admin"},"root_info":{"secret":"private-root"},"audit_info":{"secret":"private-audit"},"channel_id":999,"channel_conversion":"private-conversion","content_parts":["private-content"],"username":"private-other-user","ip":"private-other-ip"}`
	fixtures := []model.Log{
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeConsume, CreatedAt: day, RequestId: "a-consume", UserId: 101, ModelName: "one", PromptTokens: 11, CompletionTokens: 5, Quota: 7, UseTime: 2, IsStream: true, Username: "private-username", TokenName: "private-token", TokenId: 20, Ip: "192.0.2.10", Content: "private-error", UpstreamRequestId: "private-upstream", Other: sensitive},
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeError, CreatedAt: day + 1, RequestId: "a-error", UserId: 101, ModelName: "one", UseTime: 7},
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeConsume, CreatedAt: day + 86400, RequestId: "a-next-day", UserId: 102, ModelName: "two", PromptTokens: 2, CompletionTokens: 3, Quota: 4, UseTime: 1},
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeRefund, CreatedAt: day + 2, RequestId: "a-refund", UserId: 101, ModelName: "one", Quota: 7},
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeManage, CreatedAt: day + 2, RequestId: "a-manage"},
		{Group: groupA, ChannelId: channels[0].Id, Type: model.LogTypeConsume, CreatedAt: day + 86401, RequestId: "a-end"},
		{Group: groupB, ChannelId: channels[1].Id, Type: model.LogTypeConsume, CreatedAt: day, RequestId: "b-consume", UserId: 200, ModelName: "one", Quota: 500},
		{Group: house, ChannelId: channels[2].Id, Type: model.LogTypeConsume, CreatedAt: day, RequestId: "house-consume", UserId: 300},
		{Group: groupA, ChannelId: channels[2].Id, Type: model.LogTypeError, CreatedAt: day, RequestId: "wrong-channel", UserId: 300},
		{Group: groupA, ChannelId: channels[3].Id, Type: model.LogTypeError, CreatedAt: day, RequestId: "shared-channel", UserId: 300},
		{Group: house, ChannelId: channels[0].Id, Type: model.LogTypeError, CreatedAt: day, RequestId: "wrong-group", UserId: 300},
	}
	require.NoError(t, logs.Create(&fixtures).Error)

	require.NoError(t, logs.Exec(`INSERT INTO logs ("group", created_at, type, channel_id)
		SELECT CASE WHEN i % 1000 = 0 THEN ? ELSE 'bulk-' || (i % 137) END,
		       ? + i, 2, ?
		FROM generate_series(1, 300000) AS i`, groupA, day-400000, channels[0].Id).Error)
	require.NoError(t, logs.Exec("ANALYZE pg_temp.logs").Error)
	var logQueries []string
	require.NoError(t, logs.Callback().Query().After("gorm:query").Register("t31:capture_logs", func(tx *gorm.DB) {
		if tx.Statement.Table == "logs" {
			logQueries = append(logQueries, tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, logs.Callback().Query().Remove("t31:capture_logs")) })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	const logsPath = "/api/supplier/logs"
	const statsPath = "/api/supplier/stats"
	window := fmt.Sprintf("?start_timestamp=%d&end_timestamp=%d", day, day+86401)
	get := func(path, credential string, status int) []byte {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		require.Equal(t, status, response.Code, "%s: %s", path, response.Body.String())
		return response.Body.Bytes()
	}

	for _, path := range []string{logsPath, statsPath} {
		get(path+window, "", http.StatusUnauthorized)
		get(path+window, outsider, http.StatusForbidden)
		get(path, tokenA, http.StatusBadRequest)
		get(fmt.Sprintf("%s?start_timestamp=%d&end_timestamp=%d", path, day, day+31*86400+1), tokenA, http.StatusBadRequest)
	}
	type logPage struct {
		Data struct {
			Page     int              `json:"page"`
			PageSize int              `json:"page_size"`
			Total    int              `json:"total"`
			Items    []map[string]any `json:"items"`
		}
	}
	readLogs := func(query, credential string) logPage {
		var payload logPage
		require.NoError(t, common.Unmarshal(get(logsPath+window+query, credential, http.StatusOK), &payload))
		return payload
	}
	all := readLogs("&group="+groupB+"&supplier_id=999", tokenA)
	require.Len(t, all.Data.Items, 3)
	assert.Equal(t, 3, all.Data.Total)
	assert.Equal(t, "a-next-day", all.Data.Items[0]["request_id"])
	assert.Equal(t, "a-error", all.Data.Items[1]["request_id"])
	item := all.Data.Items[2]
	assert.Equal(t, map[string]any{
		"created_at": float64(day), "request_id": "a-consume", "user_id": float64(101),
		"model_name": "one", "prompt_tokens": float64(11), "completion_tokens": float64(5),
		"quota": float64(7), "use_time": float64(2), "is_stream": true, "type": float64(2),
		"channel_id": float64(channels[0].Id), "channel_name": "owned-a",
		"other": map[string]any{"cache_tokens": float64(7), "cache_creation_tokens": float64(3)},
	}, item)
	require.Len(t, logQueries, 2)
	for _, query := range logQueries {
		var plan []string
		require.NoError(t, logs.Raw("EXPLAIN "+query).Scan(&plan).Error)
		output := strings.Join(plan, "\n")
		t.Logf("EXPLAIN %s\n%s", query, output)
		assert.Contains(t, output, "Index")
		assert.NotContains(t, output, "Seq Scan")
	}

	assert.Zero(t, readLogs("&user_id=200", tokenA).Data.Total)
	assert.Zero(t, readLogs("&user_id=300", tokenA).Data.Total)
	assert.Zero(t, readLogs("&request_id=b-consume", tokenA).Data.Total)
	assert.Zero(t, readLogs(fmt.Sprintf("&channel_id=%d", channels[1].Id), tokenA).Data.Total)
	assert.Zero(t, readLogs("&user_id=300", tokenB).Data.Total)
	b := readLogs("", tokenB)
	require.Len(t, b.Data.Items, 1)
	assert.Equal(t, "b-consume", b.Data.Items[0]["request_id"])
	page := readLogs(fmt.Sprintf("&include_refunds=true&model_name=one&user_id=101&channel_id=%d&p=2&page_size=1", channels[0].Id), tokenA)
	require.Len(t, page.Data.Items, 1)
	assert.Equal(t, "a-error", page.Data.Items[0]["request_id"])
	assert.Equal(t, 3, page.Data.Total)
	assert.Equal(t, 2, page.Data.Page)
	assert.Equal(t, 1, page.Data.PageSize)

	readStats := func(credential string) []model.SupplierUsageStat {
		var payload struct {
			Data struct{ Items []model.SupplierUsageStat }
		}
		body := get(statsPath+window, credential, http.StatusOK)
		assert.Contains(t, string(body), `"revenue":null`)
		require.NoError(t, common.Unmarshal(body, &payload))
		return payload.Data.Items
	}

	type statsKey struct {
		day   int64
		model string
	}
	expected := make(map[statsKey]model.SupplierUsageStat)
	for _, row := range all.Data.Items {
		at := int64(row["created_at"].(float64))
		key := statsKey{at - at%86400, row["model_name"].(string)}
		stat := expected[key]
		stat.Day, stat.ModelName = key.day, key.model
		stat.RequestCount++
		if int(row["type"].(float64)) == model.LogTypeConsume {
			stat.SuccessCount++
		}
		stat.PromptTokens += int64(row["prompt_tokens"].(float64))
		stat.CompletionTokens += int64(row["completion_tokens"].(float64))
		stat.Quota += int64(row["quota"].(float64))
		stat.AvgUseTime += row["use_time"].(float64)
		expected[key] = stat
	}
	stats := readStats(tokenA)
	require.Len(t, stats, len(expected))
	for _, stat := range stats {
		key := statsKey{stat.Day, stat.ModelName}
		want, found := expected[key]
		require.True(t, found)
		delete(expected, key)
		want.SuccessRate = float64(want.SuccessCount) / float64(want.RequestCount)
		want.AvgUseTime /= float64(want.RequestCount)
		assert.Equal(t, want, stat)
	}
	queryCount := len(logQueries)
	assert.Equal(t, stats, readStats(tokenA))
	assert.Len(t, logQueries, queryCount)
	bStats := readStats(tokenB)
	require.Len(t, bStats, 1)
	assert.EqualValues(t, 500, bStats[0].Quota)
}
