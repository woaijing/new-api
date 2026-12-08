package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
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

	keys := []string{"GroupRatio", "UserUsableGroups", "AutoGroups", supplier_setting.ProfilesOption, model.SupplierOnboardingOption, model.SupplierChannelPolicyOption, "general_setting.site_timezone", "LogConsumeEnabled"}
	oldZone := operation_setting.GetGeneralSetting().SiteTimezone
	t.Cleanup(func() { operation_setting.GetGeneralSetting().SiteTimezone = oldZone })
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
		{Key: "LogConsumeEnabled", Value: "true"},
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
	anonymous := check(http.MethodGet, self, "", "", http.StatusUnauthorized)
	assert.NotContains(t, anonymous.Body.String(), "supplier_channel_types")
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
	assert.JSONEq(t, options[1].Value, retainedOption.Value)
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
	for _, config := range []struct {
		enabled string
		zone    string
		types   string
	}{
		{"true", "Asia/Shanghai", "[1,14,24]"},
		{"false", "America/New_York", "[14]"},
		{"true", "UTC", "[]"},
	} {
		require.NoError(t, model.UpdateOption(model.SupplierOnboardingOption, `{"applications_enabled":`+config.enabled+`}`))
		require.NoError(t, model.UpdateOption("general_setting.site_timezone", config.zone))
		require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, `{"types":`+config.types+`}`))

		var status struct {
			Data map[string]common.RawMessage
		}
		public := check(http.MethodGet, "/api/status", "", "", http.StatusOK)
		require.NoError(t, common.Unmarshal(public.Body.Bytes(), &status))
		assert.JSONEq(t, config.enabled, string(status.Data["supplier_applications_enabled"]))
		assert.JSONEq(t, fmt.Sprintf("%q", config.zone), string(status.Data["site_timezone"]))
		assert.NotContains(t, status.Data, "supplier_channel_types")

		var own struct {
			Data struct {
				Types common.RawMessage `json:"supplier_channel_types"`
			}
		}
		require.NoError(t, common.Unmarshal(check(http.MethodGet, self, a, "", http.StatusOK).Body.Bytes(), &own))
		assert.JSONEq(t, config.types, string(own.Data.Types))
	}

	check(http.MethodGet, bPath, a, "", http.StatusForbidden)
	check(http.MethodPut, profile, a, fmt.Sprintf(`{"id":%d,"group_name":%q,"display_name":"Stolen"}`, supplierB.ID, bGroup), http.StatusBadRequest)
	check(http.MethodPut, profile, a, `{"sort":999,"hidden":true}`, http.StatusBadRequest)
	joined := supplier_setting.GetProfile(aGroup).JoinedAt
	require.NotNil(t, joined)
	require.NotNil(t, supplierA.ReviewedAt)
	assert.Equal(t, supplierA.ReviewedAt.Unix(), *joined)
	check(http.MethodPut, profile, a, `{"joined_at":1}`, http.StatusBadRequest)
	check(http.MethodPut, profile, a, `{"website":"http://supplier.example"}`, http.StatusBadRequest)
	check(http.MethodPut, profile, a, `{"display_name":"A Updated","tags":["live"],"long_description":"About A","website":"https://supplier.example"}`, http.StatusOK)
	assert.Equal(t, "A Updated", supplier_setting.GetProfile(aGroup).DisplayName)
	assert.Equal(t, "Supplier B", supplier_setting.GetProfile(bGroup).DisplayName)
	require.NoError(t, model.UpdateOption(supplier_setting.ProfilesOption, fmt.Sprintf(`{%q:{"display_name":"Supplier A","sort":20,"hidden":true}}`, aGroup)))
	check(http.MethodPut, profile, a, `{"description":"Owner profile"}`, http.StatusOK)
	aProfile := supplier_setting.GetProfile(aGroup)
	assert.Equal(t, "A Updated", aProfile.DisplayName)
	assert.Equal(t, "Owner profile", aProfile.Description)
	assert.Equal(t, "About A", aProfile.LongDescription)
	assert.Equal(t, "https://supplier.example", aProfile.Website)
	assert.Equal(t, joined, aProfile.JoinedAt)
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
	require.NoError(t, db.AutoMigrate(&model.SupplierUsageDaily{}, &model.SupplierSettlement{}, &model.SupplierUsageAdjustment{},
		&model.SupplierPayout{}, &model.SupplierLedger{}, &model.SupplierWithdrawal{}))
	t.Cleanup(func() {
		for _, m := range []any{&model.SupplierUsageDaily{}, &model.SupplierSettlement{}, &model.SupplierPayout{}, &model.SupplierLedger{}, &model.SupplierWithdrawal{}} {
			assert.NoError(t, db.Where("supplier_id IN ?", []int{supplierA.ID, supplierB.ID}).Delete(m).Error)
		}
	})
	check(http.MethodPut, "/api/option/", root, `{"key":"LogConsumeEnabled","value":false}`, http.StatusConflict)
	check(http.MethodPut, "/api/supplier/payout", a, `{"info":"private-payout-a"}`, http.StatusOK)
	check(http.MethodPut, "/api/supplier/payout", b, `{"info":"private-payout-b"}`, http.StatusOK)
	check(http.MethodPut, "/api/supplier/payout", a, fmt.Sprintf(`{"info":"changed","supplier_id":%d}`, supplierB.ID), http.StatusBadRequest)
	assert.NotContains(t, check(http.MethodGet, "/api/supplier/payout", a, "", http.StatusOK).Body.String(), "private-payout-b")
	assert.Contains(t, check(http.MethodGet, bPath+"/payout", root, "", http.StatusOK).Body.String(), "private-payout-b")
	check(http.MethodGet, bPath+"/payout", admin, "", http.StatusForbidden)
	foreign := model.SupplierSettlement{SupplierID: supplierB.ID, Week: "2026-10-05", UsageQuota: 125, TotalQuota: 125}
	require.NoError(t, db.Create(&foreign).Error)
	require.NoError(t, db.Create(&model.SupplierUsageDaily{SupplierID: supplierB.ID, ChannelID: 937, ModelName: "exclusive-b", Day: "2026-10-05"}).Error)
	_, err = model.AdjustSupplierBalance(db, supplierB.ID, rootID, 125, "router-fixture", "fixture credit")
	require.NoError(t, err)
	_, err = model.CreateSupplierWithdrawal(db, supplierB.ID, 100, "router-withdraw-b")
	require.NoError(t, err)
	_, err = model.AdjustSupplierBalance(db, supplierA.ID, rootID, 125, "router-fixture", "fixture credit")
	require.NoError(t, err)
	for _, path := range []string{"/usage/daily?channel_id=937", "/settlements", "/withdrawals"} {
		res := check(http.MethodGet, "/api/supplier"+path, a, "", http.StatusOK)
		assert.Contains(t, res.Body.String(), `"total":0`)
		res = check(http.MethodGet, "/api/supplier"+path, b, "", http.StatusOK)
		assert.Contains(t, res.Body.String(), `"total":1`)
	}
	foreignDetail := fmt.Sprintf("/settlements/%d", foreign.ID)
	check(http.MethodGet, "/api/supplier"+foreignDetail, a, "", http.StatusNotFound)
	check(http.MethodGet, "/api/supplier"+foreignDetail, b, "", http.StatusOK)
	check(http.MethodGet, list+foreignDetail, root, "", http.StatusOK)
	check(http.MethodGet, list+foreignDetail, admin, "", http.StatusForbidden)

	check(http.MethodPost, aPath+"/suspend", root, "", http.StatusOK)
	withdraw := httptest.NewRequest(http.MethodPost, "/api/supplier/withdrawals", strings.NewReader(`{"quota":100}`))
	withdraw.Header.Set("Authorization", "Bearer "+a)
	withdraw.Header.Set("Idempotency-Key", "paused-withdrawal")
	withdrawResult := httptest.NewRecorder()
	engine.ServeHTTP(withdrawResult, withdraw)
	require.Equal(t, http.StatusOK, withdrawResult.Code, withdrawResult.Body.String())
	assert.Contains(t, check(http.MethodGet, "/api/supplier/balance", a, "", http.StatusOK).Body.String(), `"frozen_quota":100`)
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
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.Supplier{}, &model.Channel{}, &model.Log{}, &model.SupplierUsageDaily{}))
	require.NoError(t, model.MigrateSupplierAccounting(db))

	main := db.Begin()
	require.NoError(t, main.Error)
	t.Cleanup(func() { assert.NoError(t, main.Rollback().Error) })
	logs := db.Begin()
	require.NoError(t, logs.Error)
	t.Cleanup(func() { assert.NoError(t, logs.Rollback().Error) })
	require.NoError(t, logs.Exec(fmt.Sprintf(`CREATE TEMP TABLE logs (LIKE %q.logs INCLUDING ALL) ON COMMIT DROP`, schema)).Error)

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
	supplierIDs := make(map[string]int)
	createToken := func(prefix, group string) string {
		user := model.User{Username: prefix + run, AffCode: common.GetUUID()[:8], Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: house, AuthVersion: 1}
		require.NoError(t, main.Create(&user).Error)
		if group != "" {
			supplier := model.Supplier{UserID: user.Id, GroupName: &group, Status: model.SupplierActive}
			require.NoError(t, main.Create(&supplier).Error)
			supplierIDs[group] = supplier.ID
		}
		session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "t31-test")
		require.NoError(t, err)
		return session.AccessToken
	}
	tokenA, tokenB, outsider := createToken("a", groupA), createToken("b", groupB), createToken("x", "")
	channels := []model.Channel{
		{Name: "owned-a", Group: groupA, SupplierID: new(supplierIDs[groupA])}, {Name: "owned-b", Group: groupB, SupplierID: new(supplierIDs[groupB])},
		{Name: "house-private", Group: groupA}, {Name: "shared-private", Group: groupA + "," + house},
	}
	require.NoError(t, main.Create(&channels).Error)
	require.NoError(t, model.MigrateSupplierAccounting(main))
	require.NoError(t, main.Delete(&channels[1]).Error)
	require.NoError(t, main.Delete(&channels[2]).Error)

	oldZone := operation_setting.GetGeneralSetting().SiteTimezone
	operation_setting.GetGeneralSetting().SiteTimezone = "America/New_York"
	t.Cleanup(func() { operation_setting.GetGeneralSetting().SiteTimezone = oldZone })
	loc := model.SupplierSettlementLocation()
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, loc).Unix()
	require.NoError(t, main.Create(&model.SupplierUsageDaily{
		SupplierID: supplierIDs[groupA], Day: "2026-01-01", ChannelID: channels[0].Id, ModelName: "one", IncomeQuota: 6,
	}).Error)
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
	require.Len(t, all.Data.Items, 4)
	assert.Equal(t, 4, all.Data.Total)
	assert.Equal(t, "a-next-day", all.Data.Items[0]["request_id"])
	assert.Equal(t, "a-error", all.Data.Items[1]["request_id"])
	item := all.Data.Items[3]
	assert.Equal(t, map[string]any{
		"created_at": float64(day), "request_id": "a-consume", "user_id": float64(101),
		"model_name": "one", "prompt_tokens": float64(11), "completion_tokens": float64(5),
		"quota": float64(7), "use_time": float64(2), "is_stream": true, "type": float64(2),
		"channel_id": float64(channels[0].Id), "channel_name": "owned-a",
		"other": map[string]any{"cache_tokens": float64(7), "cache_creation_tokens": float64(3)},
	}, item)
	require.Len(t, logQueries, 3)
	for _, query := range logQueries[1:] {
		var plan []string
		require.NoError(t, logs.Raw("EXPLAIN "+query).Scan(&plan).Error)
		output := strings.Join(plan, "\n")
		t.Logf("EXPLAIN %s\n%s", query, output)
		assert.Contains(t, output, "Index")
		assert.NotContains(t, output, "Seq Scan")
	}

	assert.Zero(t, readLogs("&user_id=200", tokenA).Data.Total)
	assert.Equal(t, 1, readLogs("&user_id=300", tokenA).Data.Total)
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
		local := time.Unix(at, 0).In(loc)
		key := statsKey{time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).Unix(), row["model_name"].(string)}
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
		if want.Day == day && want.ModelName == "one" {
			want.Revenue = new(int64(6))
		}
		assert.Equal(t, want, stat)
	}
	queryCount := len(logQueries)
	assert.Equal(t, stats, readStats(tokenA))
	assert.Len(t, logQueries, queryCount+1)
	bStats := readStats(tokenB)
	require.Len(t, bStats, 1)
	assert.EqualValues(t, 500, bStats[0].Quota)
}

type supplierProbeCloseHook struct {
	io.ReadCloser
	afterClose func()
}

func (body supplierProbeCloseHook) Close() error {
	err := body.ReadCloser.Close()
	body.afterClose()
	return err
}

type supplierProbeTransport struct {
	http.RoundTripper
	afterClose func()
}

func (transport supplierProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := transport.RoundTripper.RoundTrip(req)
	if err == nil && response.StatusCode == http.StatusOK && req.URL.Path == "/v1/chat/completions" {
		response.Body = supplierProbeCloseHook{ReadCloser: response.Body, afterClose: transport.afterClose}
	}
	return response, err
}

func TestSupplierChannelsPostgreSQL(t *testing.T) {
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

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldMemory, oldRedis, oldMaster := common.MemoryCacheEnabled, common.RedisEnabled, common.IsMasterNode
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	common.MemoryCacheEnabled, common.RedisEnabled, common.IsMasterNode = true, false, false
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.MemoryCacheEnabled, common.RedisEnabled, common.IsMasterNode = oldMemory, oldRedis, oldMaster
	})
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.UserSession{}, &model.UserAccessToken{},
			&model.CasbinRule{}, &model.AuthzRole{}, &model.Channel{}, &model.Ability{}, &model.AuditLog{},
			&model.SystemTask{}, &model.Supplier{}))
	}
	require.NoError(t, model.MigrateSupplierAccounting(db))
	require.True(t, db.Migrator().HasIndex(&model.Channel{}, "SupplierID"))
	// Use a separate table in the same assigned schema for an additive upgrade.
	type oldChannel struct {
		ID   int
		Name string
		Key  string `gorm:"not null"`
	}
	legacy := db.Table("t28_legacy_channels")
	require.NoError(t, legacy.Migrator().CreateTable(&oldChannel{}))
	t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable("t28_legacy_channels")) })
	require.NoError(t, legacy.Create(&oldChannel{ID: 1, Name: "site channel", Key: "legacy-key"}).Error)
	for range 2 {
		require.NoError(t, db.Table("t28_legacy_channels").AutoMigrate(&model.Channel{}))
	}
	var legacyRow model.Channel
	require.NoError(t, db.Table("t28_legacy_channels").First(&legacyRow, 1).Error)
	assert.Nil(t, legacyRow.SupplierID)
	assert.Equal(t, "site channel", legacyRow.Name)
	assert.Equal(t, "legacy-key", legacyRow.Key)
	var channelReloads, queries atomic.Int32
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("t28:count_queries", func(tx *gorm.DB) {
		queries.Add(1)
		if tx.Statement.Table == "channels" && len(tx.Statement.Vars) == 0 && len(tx.Statement.Selects) == 0 {
			channelReloads.Add(1)
		}
	}))
	require.NoError(t, authz.Init(db))
	model.InitOptionMap()
	t.Cleanup(func() {
		assert.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, "{}"))
		model.InitChannelCache()
	})
	require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, "{}"))
	for _, target := range []string{
		"https://127.0.0.1", "https://10.0.0.1", "https://[::1]", "https://[::ffff:127.0.0.1]",
		"https://169.254.169.254", "https://[fd00:ec2::254]", "https://100.64.0.2", "https://[ff02::1]",
		"https://0.0.0.0", "https://[::]", "https://224.0.0.1", "http://8.8.8.8", "https://localhost",
	} {
		assert.Error(t, service.ValidateSupplierUpstream(t.Context(), target), target)
	}
	conn, err := service.DialSupplierUpstream(t.Context(), "tcp", "localhost:443")
	if conn != nil {
		_ = conn.Close()
	}
	require.ErrorContains(t, err, "blocked")

	const secret = "supplier-test-credential"
	const secondSecret = "supplier-t50-second-credential"
	const badSecret = "supplier-t50-rejected-credential"
	const upstreamFailureMarker = "t50c-upstream-catalog-failure"
	var probes, embeddingProbes, modelFetches atomic.Int32
	var mode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		if authorization == "Bearer "+badSecret {
			probes.Add(1)
			http.Error(w, badSecret, http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(authorization, "Bearer "+secret) && authorization != "Bearer "+secondSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/models" {
			modelFetches.Add(1)
			if mode.Load() == 3 {
				http.Redirect(w, r, "/model-catalog", http.StatusFound)
				return
			}
			if mode.Load() == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprintln(w, upstreamFailureMarker, strings.TrimPrefix(authorization, "Bearer "))
				return
			}
			if mode.Load() == 4 {
				fmt.Fprintf(w, `{"data":[{"id":"model-a"},{"id":%q},{"id":%q}]}`, secret, secondSecret)
			} else {
				fmt.Fprintf(w, `{"data":[{"id":"model-a"},{"id":%q}]}`, secret)
			}
			return
		}
		if r.URL.Path == "/model-catalog" {
			fmt.Fprint(w, `{"data":[{"id":"redirected-model"}]}`)
			return
		}
		if r.URL.Path == "/v1/embeddings" {
			embeddingProbes.Add(1)
			fmt.Fprint(w, `{"data":[{"embedding":[0.5]}]}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/v1/chat/completions") {
			probes.Add(1)
			switch mode.Load() {
			case 1:
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, secret)
			case 2:
				http.Redirect(w, r, "http://localhost:1/private", http.StatusTemporaryRedirect)
			case 5:
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error","code":"invalid_api_key"}}`)
			default:
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)
	serverLog, err := os.CreateTemp(t.TempDir(), "server.log")
	require.NoError(t, err)
	common.LogWriterMu.Lock()
	oldOutput, oldErrorOutput := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = serverLog, serverLog
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = oldOutput, oldErrorOutput
		common.LogWriterMu.Unlock()
		assert.NoError(t, serverLog.Close())
	})
	common.SysLog("supplier channel test log capture")
	require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption,
		`{"max_channels":1,"writes_per_minute":100,"allow_http":true,"exempt_hosts":["127.0.0.1"]}`))
	require.NoError(t, service.ValidateSupplierUpstream(t.Context(), upstream.URL))
	supplierClient, err := service.GetChannelHTTPClient(true, relaydto.ChannelSettings{})
	require.NoError(t, err)
	require.NotNil(t, supplierClient)
	reusedClient, err := service.GetChannelHTTPClient(true, relaydto.ChannelSettings{})
	require.NoError(t, err)
	assert.Same(t, supplierClient, reusedClient, "supplier requests must share the connection pools")

	stamp := fmt.Sprintf("%x", time.Now().UnixNano())
	createUser := func(prefix string, role int) (int, string) {
		user := model.User{Username: prefix + stamp, AffCode: common.GetUUID()[:8], Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.UserSession{}).Error)
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.AuditLog{}).Error)
			assert.NoError(t, db.Unscoped().Delete(&user).Error)
		})
		session, err := service.CreateLoginSession(user.Id, "password", "127.0.0.1", "t28-test")
		require.NoError(t, err)
		return user.Id, session.AccessToken
	}
	createSupplier := func(prefix string) (model.Supplier, string) {
		userID, token := createUser(prefix, common.RoleCommonUser)
		group := prefix + "-" + stamp
		supplier := model.Supplier{UserID: userID, DisplayName: prefix + " name", GroupName: &group, Status: model.SupplierActive}
		require.NoError(t, db.Create(&supplier).Error)
		t.Cleanup(func() {
			channelIDs := db.Model(&model.Channel{}).Select("id").Where("supplier_id = ?", supplier.ID)
			assert.NoError(t, db.Where("channel_id IN (?)", channelIDs).Delete(&model.Ability{}).Error)
			assert.NoError(t, db.Where("supplier_id = ?", supplier.ID).Delete(&model.Channel{}).Error)
			assert.NoError(t, db.Delete(&supplier).Error)
		})
		return supplier, token
	}
	a, tokenA := createSupplier("sa")
	b, tokenB := createSupplier("sb")
	rootID, root := createUser("sr", common.RoleRootUser)
	house := model.Channel{Name: "house-" + stamp, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusManuallyDisabled, Key: "house-key", Models: "model-a"}
	require.NoError(t, db.Create(&house).Error)
	t.Cleanup(func() { assert.NoError(t, db.Delete(&house).Error) })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	serve := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		for _, credential := range []string{secret, secondSecret, badSecret} {
			assert.NotContains(t, w.Body.String(), credential, "%s %s", method, path)
		}
		return w
	}
	request := func(method, path, token, body string, code int) string {
		w := serve(method, path, token, body)
		require.Equal(t, code, w.Code, "%s %s %s", method, path, w.Body.String())

		return w.Body.String()
	}
	const path = "/api/supplier/channels"
	const controlledUpstreamFailure = `{"success":false,"code":"SUPPLIER_UPSTREAM_FAILED","message":"Failed to fetch models","message_key":"Failed to fetch models"}`
	input := fmt.Sprintf(`{"name":"A Channel","type":1,"base_url":%q,"key":%q,"models":"model-a,embedding-model","weight":4}`, upstream.URL, secret)
	request("POST", path, tokenA, `{"id":123}`, 400)
	t.Run("preview_models_and_types", func(t *testing.T) {
		preview := fmt.Sprintf(`{"type":1,"base_url":%q,"key":%q}`, upstream.URL, secret)
		assert.Contains(t, request("POST", path+"/fetch-models", tokenA, preview, 200), "model-a")
		mode.Store(1)
		failed := request("POST", path+"/fetch-models", tokenA, preview, 502)
		assert.NotContains(t, failed, upstreamFailureMarker)
		assert.JSONEq(t, controlledUpstreamFailure, failed)
		mode.Store(0)
		request("POST", path+"/fetch-models", tokenA, strings.Replace(preview, upstream.URL, "http://127.0.0.2:80", 1), 400)
		request("POST", path+"/fetch-models", tokenA, strings.Replace(preview, `"type":1`, `"type":43`, 1), 400)
		foreignSupplier := strings.TrimSuffix(preview, "}") + fmt.Sprintf(`,"supplier_id":%d}`, a.ID)
		request("POST", path+"/fetch-models", tokenB, foreignSupplier, 400)
		request("POST", path+"/fetch-models", "", preview, 401)
		request("GET", "/api/admin/suppliers/channel-types", tokenB, "", 403)
		request("GET", path+"/types", "", "", 401)
		assert.Contains(t, request("GET", path+"/types", tokenA, "", 200), "https://api.openai.com")
		assert.Contains(t, request("GET", "/api/admin/suppliers/channel-types", root, "", 200), "https://api.deepseek.com")
		require.Error(t, model.UpdateOption(model.SupplierChannelPolicyOption, `{"types":[3]}`))
		require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption,
			`{"max_channels":1,"writes_per_minute":100,"types":[1,14,24,43],"allow_http":true,"exempt_hosts":["127.0.0.1"]}`))
		candidate := request("POST", path, tokenA, strings.Replace(input, `"type":1`, `"type":43`, 1), 200)
		var created struct{ Data model.Channel }
		require.NoError(t, common.UnmarshalJsonStr(candidate, &created))
		require.Equal(t, constant.ChannelTypeDeepSeek, created.Data.Type)
		request("DELETE", fmt.Sprintf("%s/%d", path, created.Data.Id), tokenA, "", 200)
		var count int64
		require.NoError(t, db.Model(&model.Channel{}).Where("supplier_id = ?", a.ID).Count(&count).Error)
		assert.Zero(t, count)
	})
	t.Run("check_prices", func(t *testing.T) {
		oldRatios, err := common.Marshal(ratio_setting.GetModelRatioCopy())
		require.NoError(t, err)
		oldPrices, err := common.Marshal(ratio_setting.GetModelPriceCopy())
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, ratio_setting.UpdateModelRatioByJSONString(string(oldRatios)))
			assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(oldPrices)))
		})
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"t50-ratio":1}`))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t50-per-call":0.01}`))
		body := `{"models":"t50-ratio,t50-per-call,gpt-6-astra,t50-unpriced-model,t50-unpriced-model"}`
		assert.JSONEq(t, `{"success":true,"message":"","data":{"unpriced_models":["t50-unpriced-model"]}}`,
			request("POST", path+"/check-models", tokenA, body, 200))
		request("POST", path+"/check-models", tokenB, fmt.Sprintf(`{"models":"model-a","supplier_id":%d}`, a.ID), 400)
		request("POST", path+"/check-models", "", body, 401)
	})
	for _, field := range []string{"supplier_id", "group", "setting", "param_override", "header_override", "status"} {
		t.Run("reject_create_"+field, func(t *testing.T) {
			body := strings.TrimSuffix(input, "}") + fmt.Sprintf(`,%q:null}`, field)
			request("POST", path, tokenA, body, 400)
		})
	}
	var result struct{ Data model.Channel }
	created := request("POST", path, tokenA, input, 200)
	require.NoError(t, common.UnmarshalJsonStr(created, &result))
	id := result.Data.Id
	require.Positive(t, id)
	assert.Contains(t, created, `"unpriced_models":[`)
	require.Equal(t, common.ChannelStatusManuallyDisabled, result.Data.Status)
	item := fmt.Sprintf("%s/%d", path, id)
	admin := fmt.Sprintf("/api/channel/%d", id)
	request("GET", fmt.Sprintf("%s/%d", path, house.Id), tokenA, "", 404)
	request("GET", item, tokenB, "", 404)
	request("PUT", item, tokenB, `{"name":"stolen"}`, 404)
	request("DELETE", item, tokenB, "", 404)
	request("POST", item+"/test", tokenB, "", 404)
	request("POST", item+"/enable", tokenB, "", 404)
	request("POST", item+"/disable", tokenB, "", 404)
	request("GET", item+"/models", tokenB, "", 404)
	otherList := request("GET", path, tokenB, "", 200)
	assert.NotContains(t, otherList, "A Channel")
	assert.NotContains(t, otherList, house.Name)
	request("GET", item, tokenA, "", 200)
	assert.Contains(t, request("GET", path, tokenA, "", 200), "A Channel")
	request("POST", path, tokenA, input, 409)
	request("PUT", item, tokenA, `{"id":123,"name":"forged"}`, 400)
	for _, field := range []string{"supplier_id", "group", "setting", "param_override", "header_override", "status"} {
		t.Run("reject_update_"+field, func(t *testing.T) {
			request("PUT", item, tokenA, fmt.Sprintf(`{"name":"Changed",%q:null}`, field), 400)
		})
	}
	assert.Contains(t, request("GET", item+"/models", tokenA, "", 200), "model-a")

	t.Run("same_origin_redirect", func(t *testing.T) {
		mode.Store(3)
		defer mode.Store(0)
		assert.Contains(t, request("GET", item+"/models", tokenA, "", 200), "redirected-model")
	})

	mode.Store(1)
	assert.Contains(t, request("POST", item+"/test", tokenA, "", 502), "upstream HTTP 401")
	assert.Contains(t, request("POST", item+"/enable", tokenA, "", 502), "upstream HTTP 401")
	failed := request("GET", item+"/models", tokenA, "", 502)
	assert.NotContains(t, failed, upstreamFailureMarker)
	assert.JSONEq(t, controlledUpstreamFailure, failed)
	mode.Store(2)
	request("POST", item+"/enable", tokenA, "", 502)
	mode.Store(0)
	require.Equal(t, int32(3), probes.Load())
	request("POST", item+"/test", tokenA, "", 200)
	assert.Contains(t, request("POST", item+"/enable", tokenA, "", 200), `"status":1`)
	require.Equal(t, int32(5), probes.Load())
	request("POST", item+"/test", tokenA, `{"model":"embedding-model"}`, 200)
	assert.Contains(t, request("PUT", item, tokenA, `{"name":"Changed"}`, 200), `"status":1`)
	assert.Contains(t, request("PUT", item, tokenA, `{"key":"supplier-test-credential-next"}`, 200), `"status":2`)
	saved, err := model.GetChannelById(id, true)
	require.NoError(t, err)
	assert.Equal(t, "supplier-test-credential-next", saved.Key)
	assert.Equal(t, *a.GroupName, saved.Group)
	assert.Equal(t, &a.ID, saved.SupplierID)
	request("POST", item+"/enable", tokenA, "", 200)
	assert.Contains(t, request("PUT", item, tokenA, fmt.Sprintf(`{"base_url":%q}`, upstream.URL+"/changed"), 200), `"status":2`)
	request("PUT", item, tokenA, fmt.Sprintf(`{"base_url":%q}`, upstream.URL), 200)
	request("POST", item+"/enable", tokenA, "", 200)

	require.Eventually(t, func() bool {
		cached, err := model.CacheGetChannel(id)
		return err == nil && cached != nil && cached.Status == common.ChannelStatusEnabled && cached.Name == "Changed"
	}, 4*time.Second, 20*time.Millisecond)
	assert.Equal(t, int32(1), channelReloads.Load(), "the burst should cause one channel reload")
	before := queries.Load()
	selected, err := model.GetRandomSatisfiedChannel(*a.GroupName, "model-a", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, selected)
	assert.Equal(t, id, selected.Id)
	assert.Equal(t, before, queries.Load(), "warm channel selection should issue no queries")
	adminResponse := request("GET", admin, root, "", 200)
	assert.Contains(t, adminResponse, a.DisplayName)
	assert.NotContains(t, adminResponse, `"key"`)
	request("PUT", "/api/channel/", root, fmt.Sprintf(`{"id":%d,"group":"other"}`, id), 400)
	t.Run("shared_admin_fields_and_batch_boundaries", func(t *testing.T) {
		adminPath := "/api/channel/"
		var full struct{ Data common.RawMessage }
		require.NoError(t, common.UnmarshalJsonStr(adminResponse, &full))
		request("PUT", adminPath, root, string(full.Data), 200)
		drawer := fmt.Sprintf(`{"id":%d,"openai_organization":"","status_code_mapping":"","param_override":"","header_override":"","other":null,"setting":"{\"proxy\":\"\",\"force_format\":false,\"system_prompt\":\"\"}","settings":"{\"allow_service_tier\":false,\"upstream_model_update_last_detected_models\":[]}"}`, id)
		request("PUT", adminPath, root, drawer, 200)

		badFields := map[string]string{
			"group": `"another-group"`, "setting": `"{\"proxy\":\"http://invalid.example\"}"`,
			"status": "3", "unknown_setting": "true", "param_override": `"{}"`,
		}
		for field, value := range badFields {
			body := fmt.Sprintf(`{"id":%d,"name":"must-not-save",%q:%s}`, id, field, value)
			assert.Contains(t, request("PUT", adminPath, root, body, 400), field)
		}
		assert.Contains(t, request("GET", item, tokenA, "", 200), "Changed")
		request("PUT", item, tokenA, `{"tag":"hidden"}`, 400)

		tag := "t50-" + stamp
		keys := secret + "\r\n  " + secondSecret + "  \n" + secret + "\n"
		updated := request("PUT", adminPath, root, fmt.Sprintf(
			`{"id":%d,"key":%q,"multi_key_mode":"polling","test_model":"model-a","remark":"plain text","tag":%q}`, id, keys, tag), 200)
		assert.Contains(t, updated, `"key_count":2`)
		assert.Contains(t, updated, `"status":2`)
		assert.Contains(t, updated, `"multi_key_mode":"polling"`)
		assert.Contains(t, updated, `"remark":"plain text"`)
		assert.Contains(t, updated, `"test_model":"model-a"`)
		for _, payload := range []string{
			`{"key":null}`, `{"key":""}`, `{"key":"[abc]"}`, `{"key":"good\n[abc]"}`,
			`{"multi_key_mode":"append"}`, `{"test_model":"unknown"}`,
			fmt.Sprintf(`{"key":%q}`, strings.Repeat("k", 4097)),
			fmt.Sprintf(`{"remark":%q}`, strings.Repeat("字", 256)),
		} {
			request("PUT", item, tokenA, payload, 400)
		}
		var manyKeys []string
		for n := range 21 {
			manyKeys = append(manyKeys, fmt.Sprintf("token-%d", n))
		}
		request("PUT", item, tokenA, fmt.Sprintf(`{"key":%q}`, strings.Join(manyKeys, "\n")), 400)
		response := request("PUT", item, tokenA, `{"remark":"备注","test_model":"embedding-model"}`, 200)
		assert.Contains(t, response, `"key_count":2`)
		assert.Contains(t, response, `"test_model":"embedding-model"`)
		assert.Contains(t, response, "备注")
		assert.NotContains(t, request("GET", item, tokenA, "", 200), tag)
		stored, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.True(t, stored.Key == secret+"\n"+secondSecret, "omitting the key must preserve the normalized set")
		// Exercise the configured default probe model, then count both chat probes.
		request("POST", item+"/test", tokenA, "", 200)
		before := probes.Load()
		request("POST", item+"/enable", tokenA, `{"model":"model-a"}`, 200)
		assert.Equal(t, before+2, probes.Load())
		model.InitChannelCache()
		beforeQueries := queries.Load()
		selected, err := model.GetRandomSatisfiedChannel(*a.GroupName, "model-a", 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		firstKey, firstIndex, firstErr := selected.GetNextEnabledKey()
		secondKey, secondIndex, secondErr := selected.GetNextEnabledKey()
		require.Nil(t, firstErr)
		require.Nil(t, secondErr)
		assert.NotEqual(t, firstIndex, secondIndex)
		assert.True(t, firstKey != secondKey, "polling must rotate the two saved credentials")
		assert.Equal(t, beforeQueries, queries.Load(), "warm multi-key selection must issue no queries")
		request("PUT", item, tokenA, fmt.Sprintf(`{"key":%q}`, secret+"\n"+badSecret), 200)
		before = probes.Load()
		failedEnable := request("POST", item+"/enable", tokenA, `{"model":"model-a"}`, 502)
		var failure struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		require.NoError(t, common.UnmarshalJsonStr(failedEnable, &failure))
		assert.Equal(t, "SUPPLIER_UPSTREAM_FAILED", failure.Code)
		assert.Equal(t, "key 2: upstream HTTP 401", failure.Detail)
		assert.Equal(t, before+2, probes.Load())
		assert.Contains(t, request("GET", item, tokenA, "", 200), `"status":2`)
		request("PUT", item, tokenA, fmt.Sprintf(`{"key":%q}`, keys), 200)
		mode.Store(4)
		assert.Contains(t, request("GET", item+"/models", tokenA, "", 200), "model-a")
		request("GET", fmt.Sprintf("%s/fetch_models/%d", strings.TrimSuffix(adminPath, "/"), id), root, "", 200)
		mode.Store(0)

		request("POST", adminPath+"copy/"+fmt.Sprint(id), root, "", 403)
		for _, action := range []string{"get_key_status", "disable_key", "enable_key", "delete_key", "delete_disabled_keys"} {
			request("POST", adminPath+"multi_key/manage", root, fmt.Sprintf(`{"channel_id":%d,"action":%q,"key_index":0}`, id, action), 403)
		}
		request("POST", adminPath+"batch/tag", root, fmt.Sprintf(`{"ids":[%d,%d],"tag":%q}`, id, house.Id, tag+"-batch"), 200)
		tag += "-batch"
		assert.Contains(t, request("PUT", adminPath+"tag", root, fmt.Sprintf(`{"tag":%q,"groups":"site-test-group","header_override":"{}"}`, tag), 200), `"skipped_supplier_channels":1`)
		assert.Contains(t, request("POST", adminPath+"tag/enabled", root, fmt.Sprintf(`{"tag":%q}`, tag), 200), `"skipped_supplier_channels":1`)
		assert.Contains(t, request("GET", item, tokenA, "", 200), `"status":2`)
		request("POST", item+"/enable", tokenA, "", 200)
		assert.Contains(t, request("POST", adminPath+"tag/disabled", root, fmt.Sprintf(`{"tag":%q}`, tag), 200), `"skipped_supplier_channels":1`)
		stored, err = model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.Equal(t, tag, stored.GetTag())
		assert.Equal(t, *a.GroupName, stored.Group)
		assert.Nil(t, stored.HeaderOverride)
		assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
		assert.Contains(t, request("GET", adminPath, root, "", 200), a.DisplayName)
		request("GET", adminPath+"search?keyword=Changed", root, "", 200)
	})

	t.Run("upstream_model_updates", func(t *testing.T) {
		// Simulate legacy pending settings to ensure neither an explicit
		// apply nor an apply-all can consume them for a supplier.
		stored, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		settings := stored.GetOtherSettings()
		settings.UpstreamModelUpdateCheckEnabled = true
		settings.UpstreamModelUpdateAutoSyncEnabled = true
		settings.UpstreamModelUpdateLastDetectedModels = []string{"pending-model"}
		stored.SetOtherSettings(settings)
		require.NoError(t, db.Model(stored).Update("settings", stored.OtherSettings).Error)
		var beforeAbilities []model.Ability
		require.NoError(t, db.Where("channel_id = ?", id).Order("model").Find(&beforeAbilities).Error)

		const endpoint = "/api/channel/upstream_updates"
		body := fmt.Sprintf(`{"id":%d,"add_models":["pending-model"]}`, id)
		mode.Store(4)
		t.Cleanup(func() { mode.Store(0) })
		assert.Contains(t, request("POST", endpoint+"/detect", root, body, 200), `"success":true`)
		request("POST", endpoint+"/apply", root, body, 403)
		assert.Contains(t, request("POST", endpoint+"/apply_all", root, "", 200), `"skipped_supplier_channels":1`)
		after, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.Equal(t, stored, after)
		var afterAbilities []model.Ability
		require.NoError(t, db.Where("channel_id = ?", id).Order("model").Find(&afterAbilities).Error)
		assert.Equal(t, beforeAbilities, afterAbilities)
	})

	t.Run("admin_test_model", func(t *testing.T) {
		model.InitChannelCache()
		before := embeddingProbes.Load()
		assert.Contains(t, request("GET", fmt.Sprintf("/api/channel/test/%d", id), root, "", 200), `"success":true`)
		assert.Equal(t, before+2, embeddingProbes.Load())
		before = probes.Load()
		assert.Contains(t, request("GET", fmt.Sprintf("/api/channel/test/%d?model=model-a", id), root, "", 200), `"success":true`)
		assert.Equal(t, before+2, probes.Load())
	})

	t.Run("automatic_key_disable_and_recovery", func(t *testing.T) {
		previous := common.AutomaticDisableChannelEnabled
		common.AutomaticDisableChannelEnabled = true
		t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previous })
		require.NoError(t, i18n.Init())
		model.InitChannelCache()
		mode.Store(5)
		t.Cleanup(func() { mode.Store(0) })
		const relayModel = "model-a"
		stored, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		revision := stored.SupplierRevision
		keys := []string{secret, secondSecret}
		disabled := make(map[int]int)
		for attempt := range keys {
			selected, err := model.GetRandomSatisfiedChannel(*a.GroupName, relayModel, 0, nil)
			require.NoError(t, err)
			require.NotNil(t, selected)
			key, keyIndex, apiErr := selected.GetNextEnabledKey()
			require.Nil(t, apiErr)
			require.True(t, keyIndex >= 0 && keyIndex < len(keys))
			require.True(t, key == keys[keyIndex])
			require.NotContains(t, disabled, keyIndex)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, upstream.URL+"/v1/chat/completions", nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+key)
			response, err := supplierClient.Do(req)
			require.NoError(t, err)
			upstreamErr := service.RelayErrorHandler(t.Context(), response, false, key)
			require.True(t, service.ShouldDisableChannel(upstreamErr))
			service.DisableChannel(*types.NewChannelError(id, selected.Type, selected.Name, true, key, selected.GetAutoBan()), "Unauthorized")

			stored, err = model.GetChannelById(id, true)
			require.NoError(t, err)
			disabled[keyIndex] = common.ChannelStatusAutoDisabled
			assert.Equal(t, disabled, stored.ChannelInfo.MultiKeyStatusList)
			assert.Equal(t, revision+int64(attempt)+1, stored.SupplierRevision)
			assert.False(t, stored.SupplierAdminDisabled)
			wantStatus := common.ChannelStatusEnabled
			if attempt == 1 {
				wantStatus = common.ChannelStatusAutoDisabled
			}
			assert.Equal(t, wantStatus, stored.Status)
			cached, err := model.CacheGetChannel(id)
			require.NoError(t, err)
			assert.Equal(t, stored.ChannelInfo.MultiKeyStatusList, cached.ChannelInfo.MultiKeyStatusList)
			assert.Equal(t, wantStatus, cached.Status)
			var ability model.Ability
			require.NoError(t, db.Where("channel_id = ? AND model = ?", id, relayModel).First(&ability).Error)
			assert.Equal(t, attempt == 0, ability.Enabled)
		}
		assert.Equal(t, model.ChannelStatusReasonAllKeysDisabled, stored.GetOtherInfo()["status_reason"])
		selected, err := model.GetRandomSatisfiedChannel(*a.GroupName, relayModel, 0, nil)
		require.NoError(t, err)
		assert.Nil(t, selected)
		mode.Store(0)
		request("POST", item+"/enable", tokenA, "", 409)
		assert.Contains(t, request("PUT", item, tokenA, fmt.Sprintf(`{"key":%q}`, secret+"\n"+secondSecret), 200), `"status":2`)
		request("POST", item+"/test", tokenA, "", 200)
		assert.Contains(t, request("POST", item+"/enable", tokenA, "", 200), `"status":1`)
		model.InitChannelCache()
		selected, err = model.GetRandomSatisfiedChannel(*a.GroupName, relayModel, 0, nil)
		require.NoError(t, err)
		require.NotNil(t, selected)
		assert.Empty(t, selected.ChannelInfo.MultiKeyStatusList)
	})

	request("POST", admin+"/status", root, `{"status":2}`, 200)
	assert.False(t, model.UpdateChannelStatus(id, secret, common.ChannelStatusAutoDisabled, "Unauthorized"))
	request("POST", item+"/enable", tokenA, "", 409)
	assert.Contains(t, request("GET", item, tokenA, "", 200), `"supplier_admin_disabled":true`)
	enable := request("POST", admin+"/status", root, `{"status":1}`, 200)
	assert.JSONEq(t, `{"success":true,"message":"","data":true,"supplier_enable_required":true}`, enable)
	var enabledChannel model.Channel
	require.NoError(t, db.First(&enabledChannel, id).Error)
	assert.False(t, enabledChannel.SupplierAdminDisabled)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, enabledChannel.Status)
	repeat := request("POST", admin+"/status", root, `{"status":1}`, 200)
	assert.JSONEq(t, `{"success":true,"message":"","data":false,"supplier_enable_required":true}`, repeat)
	site := request("POST", fmt.Sprintf("/api/channel/%d/status", house.Id), root, `{"status":1}`, 200)
	assert.JSONEq(t, `{"success":true,"message":"","data":true}`, site)

	require.NoError(t, db.Model(&a).Update("status", model.SupplierSuspended).Error)
	request("GET", item, tokenA, "", 200)
	request("DELETE", item, tokenA, "", 403)
	require.NoError(t, db.Model(&a).Update("status", model.SupplierActive).Error)
	request("POST", item+"/test", "", "", 401)
	request("DELETE", item, tokenA, "", 200)
	request("GET", item, tokenA, "", 404)
	require.Eventually(t, func() bool {
		_, err := model.CacheGetChannel(id)
		return err != nil
	}, 4*time.Second, 20*time.Millisecond)

	t.Run("configuration_changes_after_probe", func(t *testing.T) {
		created := request("POST", path, tokenA, input, 200)
		var channel struct{ Data model.Channel }
		require.NoError(t, common.UnmarshalJsonStr(created, &channel))
		item := fmt.Sprintf("%s/%d", path, channel.Data.Id)
		for _, change := range []struct {
			name string
			body string
		}{
			{"address", fmt.Sprintf(`{"base_url":%q}`, upstream.URL+"/reconfigured")},
			{"type", fmt.Sprintf(`{"type":%d}`, constant.ChannelTypeAnthropic)},
		} {
			t.Run(change.name, func(t *testing.T) {
				original := supplierClient.Transport
				var edit *httptest.ResponseRecorder
				supplierClient.Transport = supplierProbeTransport{RoundTripper: original, afterClose: func() {
					// The probe has read and validated the successful response before
					// closing its body. The enable transaction has yet to start.
					edit = serve("PUT", item, tokenA, change.body)
				}}
				t.Cleanup(func() { supplierClient.Transport = original })
				probesBefore := probes.Load()
				enable := serve("POST", item+"/enable", tokenA, "")
				require.NotNil(t, edit, "the probe response was not closed")
				require.Equal(t, http.StatusOK, edit.Code, edit.Body.String())
				assert.Equal(t, probesBefore+1, probes.Load())
				assert.Equal(t, http.StatusConflict, enable.Code, enable.Body.String())
				assert.Contains(t, request("GET", item, tokenA, "", 200), `"status":2`)
			})
			request("PUT", item, tokenA, fmt.Sprintf(`{"type":%d,"base_url":%q}`,
				constant.ChannelTypeOpenAI, upstream.URL), 200)
		}
		request("DELETE", item, tokenA, "", 200)
	})

	t.Run("admin_batch_delete", func(t *testing.T) {
		var created struct{ Data model.Channel }
		require.NoError(t, common.UnmarshalJsonStr(request("POST", path, tokenA, input, 200), &created))
		request("POST", "/api/channel/batch", root, fmt.Sprintf(`{"ids":[%d]}`, created.Data.Id), 200)
		request("GET", fmt.Sprintf("%s/%d", path, created.Data.Id), tokenA, "", 404)
	})

	t.Run("concurrent_create_limit", func(t *testing.T) {
		require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption,
			`{"max_channels":2,"writes_per_minute":100,"allow_http":true,"exempt_hosts":["127.0.0.1"]}`))
		const attempts = 10
		var ready, done sync.WaitGroup
		ready.Add(attempts)
		start := make(chan struct{})
		var responses [attempts]*httptest.ResponseRecorder
		for i := range responses {
			done.Go(func() {
				ready.Done()
				<-start
				responses[i] = serve("POST", path, tokenA, input)
			})
		}
		ready.Wait()
		close(start)
		done.Wait()
		var created, conflicts int
		for _, response := range responses {
			switch response.Code {
			case http.StatusOK:
				created++
			case http.StatusConflict:
				conflicts++
			default:
				t.Errorf("unexpected HTTP status %d: %s", response.Code, response.Body.String())
			}
		}
		assert.Equal(t, 2, created)
		assert.Equal(t, 8, conflicts)
		var count int64
		require.NoError(t, db.Model(&model.Channel{}).Where("supplier_id = ?", a.ID).Count(&count).Error)
		assert.EqualValues(t, 2, count)
	})

	t.Run("server_logs_exclude_channel_keys", func(t *testing.T) {
		logged, err := os.ReadFile(serverLog.Name())
		require.NoError(t, err)
		require.Contains(t, string(logged), "supplier channel test log capture")
		var auditLogs []model.AuditLog
		require.NoError(t, db.Where("user_id IN (?)", db.Model(&model.User{}).
			Select("id").Where("username IN ?", []string{"sa" + stamp, "sb" + stamp, "sr" + stamp})).
			Find(&auditLogs).Error)
		require.True(t, slices.ContainsFunc(auditLogs, func(event model.AuditLog) bool {
			return event.UserId == rootID && event.Action == "channel.update" && event.Success
		}), "expected a successful site channel update in the audit log")
		audit, err := common.Marshal(auditLogs)
		require.NoError(t, err)
		for _, credential := range []string{secret, secondSecret, badSecret} {
			assert.False(t, strings.Contains(string(logged), credential), "server log contains a channel credential")
			assert.False(t, strings.Contains(string(audit), credential), "audit log contains a channel credential")
		}
	})

	require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption,
		`{"writes_per_minute":1,"allow_http":true,"exempt_hosts":["127.0.0.1"]}`))
	// Seed the window explicitly so the successful preview consumes the only write,
	// even if the wall clock crosses a minute boundary.
	futureMinute := time.Now().Add(time.Minute).Unix() / 60
	require.NoError(t, db.Model(&a).UpdateColumns(map[string]any{
		"channel_write_minute": futureMinute, "channel_write_count": 1,
	}).Error)
	require.NoError(t, db.Model(&b).UpdateColumns(map[string]any{
		"channel_write_minute": futureMinute, "channel_write_count": 0,
	}).Error)
	request("POST", path, tokenA, input, 429)
	preview := fmt.Sprintf(`{"type":1,"base_url":%q,"key":%q}`, upstream.URL, secret)
	beforeFetches := modelFetches.Load()
	assert.Contains(t, request("POST", path+"/fetch-models", tokenB, preview, 200), "model-a")
	afterFetches := modelFetches.Load()
	require.Equal(t, beforeFetches+1, afterFetches, "a valid preview must reach the upstream")
	assert.Contains(t, request("POST", path+"/fetch-models", tokenB, preview, 429), `"code":"SUPPLIER_RATE_LIMITED"`)
	assert.Equal(t, afterFetches, modelFetches.Load(), "a rate-limited preview must not reach the upstream")
}
