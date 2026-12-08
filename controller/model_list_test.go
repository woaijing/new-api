package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/supplierstats"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type listModelsResponse struct {
	Success bool               `json:"success"`
	Data    []dto.OpenAIModels `json:"data"`
	Object  string             `json:"object"`
}

type userModelsResponse struct {
	Success bool     `json:"success"`
	Data    []string `json:"data"`
}

func setupModelListControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	initModelListColumnNames(t)

	gin.SetMode(gin.TestMode)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db

	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}))

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func initModelListColumnNames(t *testing.T) {
	t.Helper()

	originalIsMasterNode := common.IsMasterNode
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalSQLDSN, hadSQLDSN := os.LookupEnv("SQL_DSN")
	defer func() {
		common.IsMasterNode = originalIsMasterNode
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		if hadSQLDSN {
			require.NoError(t, os.Setenv("SQL_DSN", originalSQLDSN))
		} else {
			require.NoError(t, os.Unsetenv("SQL_DSN"))
		}
	}()

	common.IsMasterNode = false
	common.SQLitePath = fmt.Sprintf("file:%s_init?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, os.Setenv("SQL_DSN", "local"))

	require.NoError(t, model.InitDB())
	if model.DB != nil {
		sqlDB, err := model.DB.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	}
}

func withTieredBillingConfig(t *testing.T, modes map[string]string, exprs map[string]string) {
	t.Helper()

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "billing_setting.") {
			saved[key] = value
		}
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
		model.InvalidatePricingCache()
	})

	modeBytes, err := common.Marshal(modes)
	require.NoError(t, err)
	exprBytes, err := common.Marshal(exprs)
	require.NoError(t, err)

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": string(modeBytes),
		"billing_setting.billing_expr": string(exprBytes),
	}))
	model.InvalidatePricingCache()
}

func withSelfUseModeDisabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = false
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func withSelfUseModeEnabled(t *testing.T) {
	t.Helper()

	original := operation_setting.SelfUseModeEnabled
	operation_setting.SelfUseModeEnabled = true
	t.Cleanup(func() {
		operation_setting.SelfUseModeEnabled = original
	})
}

func decodeListModelsPayload(t *testing.T, recorder *httptest.ResponseRecorder) listModelsResponse {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload listModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Equal(t, "list", payload.Object)
	return payload
}

func decodeListModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) map[string]struct{} {
	t.Helper()

	payload := decodeListModelsPayload(t, recorder)
	ids := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		ids[item.Id] = struct{}{}
	}
	return ids
}

func pricingByModelName(pricings []model.Pricing) map[string]model.Pricing {
	byName := make(map[string]model.Pricing, len(pricings))
	for _, pricing := range pricings {
		byName[pricing.ModelName] = pricing
	}
	return byName
}

func modelSquareData[T any](t *testing.T, handler gin.HandlerFunc, path, userGroup string) T {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	if userGroup != "" {
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
	}
	handler(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response.Data
}

func TestModelSquareGroupVisibility(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"internal":2}`))
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "shared", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "shared", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "private-only", Group: "internal", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "all", ChannelId: 1, Enabled: true},
				{Model: "wildcard", Group: "internal", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			guest := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Equal(t, []string{"default"}, guest["shared"].EnableGroup)
			assert.Equal(t, []string{"all"}, guest["wildcard"].EnableGroup)
			assert.NotContains(t, guest, "private-only")
			member := pricingByModelName(modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", "internal"))
			assert.ElementsMatch(t, []string{"default", "internal"}, member["shared"].EnableGroup)
			assert.Equal(t, []string{"internal"}, member["private-only"].EnableGroup)

			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			ts := time.Now().Add(-time.Hour).Unix()
			require.NoError(t, db.Create(&[]model.PerfMetric{
				{ModelName: "shared", Group: "default", BucketTs: ts, RequestCount: 1, SuccessCount: 1},
				{ModelName: "shared", Group: "internal", BucketTs: ts, RequestCount: 1},
				{ModelName: "private-only", Group: "internal", BucketTs: ts, RequestCount: 1},
			}).Error)
			const detailPath = "/api/perf-metrics?model=shared"
			const summaryPath = "/api/perf-metrics/summary?recent_model=private-only"
			detail := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "")
			require.Len(t, detail.Groups, 1)
			assert.Equal(t, "default", detail.Groups[0].Group)
			denied := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "")
			assert.Empty(t, denied.Groups)
			summary := modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "")
			require.Len(t, summary.Models, 1)
			assert.Equal(t, "shared", summary.Models[0].ModelName)
			assert.Equal(t, 100.0, summary.Models[0].SuccessRate)
			assert.NotContains(t, summary.RecentSuccessSeries, "private-only")
			allowed := modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath+"&group=internal", "internal")
			require.Len(t, allowed.Groups, 1)
			assert.Equal(t, "internal", allowed.Groups[0].Group)

			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
			assert.Empty(t, modelSquareData[[]model.Pricing](t, GetPricing, "/api/pricing", ""))
			assert.Empty(t, modelSquareData[perfmetrics.QueryResult](t, GetPerfMetrics, detailPath, "").Groups)
			assert.Empty(t, modelSquareData[perfmetrics.SummaryAllResult](t, GetPerfMetricsSummary, summaryPath, "").Models)
			dashboard := modelSquareData[perfmetrics.SummaryAllResult](t, GetDashboardPerfMetricsSummary, "/api/data/perf-metrics/summary", "")
			assert.Len(t, dashboard.Models, 2)
			require.NotNil(t, dashboard.Summary)
			assert.Equal(t, 33.33, dashboard.Summary.SuccessRate)
		})
	}
}

func TestModelSquareOrderFollowsSavedSetting(t *testing.T) {
	originalGroups := setting.UserUsableGroups2JSONString()
	originalOrder := *operation_setting.GetModelSquareSetting()
	originalDataExport := common.DataExportEnabled
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups))
		*operation_setting.GetModelSquareSetting() = originalOrder
		common.DataExportEnabled = originalDataExport
	})

	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			// The service caches usage across databases, so usage ordering is
			// covered in the service tests and the query is checked directly below.
			common.DataExportEnabled = false
			*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{SortMode: "manual", SortMetric: "tokens", SortDays: 7, SortModels: []string{}}
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Public"}`))
			vendor := model.Vendor{Name: "Acme", Icon: "Acme.Color"}
			require.NoError(t, db.Create(&vendor).Error)
			require.NoError(t, db.Create(&model.Model{ModelName: "vip-only", Icon: "Vip.Color", VendorID: vendor.Id, Status: 1}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Model: "alpha", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "gamma", Group: "default", ChannelId: 1, Enabled: true},
				{Model: "vip-only", Group: "vip", ChannelId: 1, Enabled: true},
			}).Error)
			model.InvalidatePricingCache()
			t.Cleanup(model.InvalidatePricingCache)

			manual := []string{"gamma", "alpha"}
			for _, step := range []struct {
				key, value string
				rejected   bool
				want       []string
			}{
				{want: []string{}},
				{key: "model_square_setting.sort_models", value: `["gamma","vip-only","alpha","gamma"]`, want: manual},
				{key: "model_square_setting.sort_mode", value: "random", rejected: true, want: manual},
				{key: "model_square_setting.sort_metric", value: "cost", rejected: true, want: manual},
				{key: "model_square_setting.sort_days", value: "3", rejected: true, want: manual},
				{key: "model_square_setting.sort_models", value: `"gamma"`, rejected: true, want: manual},
			} {
				if step.key != "" {
					err := model.UpdateOption(step.key, step.value)
					if step.rejected {
						require.Error(t, err, step.key)
					} else {
						require.NoError(t, err, step.key)
					}
				}
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
				GetPricing(ctx)
				require.Equal(t, http.StatusOK, recorder.Code)
				var response struct {
					ModelOrder map[string][]string `json:"model_order"`
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
				assert.Equal(t, map[string][]string{"recommended": step.want, "requests": {}, "tokens": {}}, response.ModelOrder, step.key)
			}

			// The admin preview offers the models of every group.
			assert.ElementsMatch(t, []modelSquareUsage{
				{ModelName: "alpha"},
				{ModelName: "gamma"},
				{ModelName: "vip-only", Icon: "Vip.Color", VendorName: "Acme", VendorIcon: "Acme.Color"},
			}, modelSquareData[[]modelSquareUsage](t, GetModelSquareUsage, "/api/models/square_usage?days=7", ""))

			require.NoError(t, db.AutoMigrate(&model.QuotaData{}))
			now := time.Now().Unix()
			require.NoError(t, db.Create(&[]model.QuotaData{
				{UserID: 1, Username: "a", ModelName: "alpha", CreatedAt: now - 3600, Count: 3, TokenUsed: 100},
				{UserID: 2, Username: "b", ModelName: "alpha", CreatedAt: now - 7200, Count: 2},
				{UserID: 1, Username: "a", ModelName: "vip-only", CreatedAt: now - 3600, Count: 1},
				{UserID: 1, Username: "a", ModelName: "gamma", CreatedAt: now - 8*24*3600, Count: 9, TokenUsed: 900},
				{UserID: 1, Username: "a", ModelName: "", CreatedAt: now - 3600, Count: 4, TokenUsed: 40},
			}).Error)
			totals, err := model.GetModelUsageTotals(now-7*24*3600, now)
			require.NoError(t, err)
			assert.ElementsMatch(t, []model.ModelUsageTotal{
				{ModelName: "alpha", Requests: 5, Tokens: 100},
				{ModelName: "vip-only", Requests: 1},
			}, totals)
		})
	}
}

func decodeUserModelsResponse(t *testing.T, recorder *httptest.ResponseRecorder) []string {
	t.Helper()

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload userModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	return payload.Data
}

func TestGetUserModelsFiltersByRequestedGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1002,
		Username: "playground-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-default-only-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-disabled-model", ChannelId: 1, Enabled: false},
	}).Error)

	defaultRecorder := httptest.NewRecorder()
	defaultContext, _ := gin.CreateTestContext(defaultRecorder)
	defaultContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=default", nil)
	defaultContext.Set("id", 1002)

	GetUserModels(defaultContext)

	defaultModels := decodeUserModelsResponse(t, defaultRecorder)
	require.ElementsMatch(t, []string{"zz-default-only-model"}, defaultModels)

	vipRecorder := httptest.NewRecorder()
	vipContext, _ := gin.CreateTestContext(vipRecorder)
	vipContext.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=vip", nil)
	vipContext.Set("id", 1002)

	GetUserModels(vipContext)

	require.Empty(t, decodeUserModelsResponse(t, vipRecorder))
}

func TestGetUserModelsExpandsAutoGroupsInConfiguredOrder(t *testing.T) {
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalSpecialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
		specialGroups.Clear()
		specialGroups.AddAll(originalSpecialGroups)
	})

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip","default","unavailable"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"自动分组","default":"默认分组","unavailable":"不可用分组"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	specialGroups.Clear()
	specialGroups.Set("default", map[string]string{
		"+:vip":         "VIP 分组",
		"-:unavailable": "",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "playground-auto-model-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-model", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-shared-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-shared-model", ChannelId: 2, Enabled: true},
		{Group: "unavailable", Model: "zz-unavailable-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/user/models?group=auto", nil)
	context.Set("id", 1003)

	GetUserModels(context)

	models := decodeUserModelsResponse(t, recorder)
	require.Len(t, models, 3)
	assert.ElementsMatch(t, []string{"zz-vip-model", "zz-shared-model"}, models[:2])
	assert.Equal(t, "zz-default-model", models[2])
}

func TestListModelsIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-tiered-visible-model":      "tiered_expr",
		"zz-tiered-empty-expr-model":   "tiered_expr",
		"zz-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-tiered-empty-expr-model": "   ",
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&model.User{
		Id:       1001,
		Username: "model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1001)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-tiered-visible-model")
	require.NotContains(t, ids, "zz-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-unpriced-model")

	pricingByName := pricingByModelName(model.GetPricing())
	visiblePricing, ok := pricingByName["zz-tiered-visible-model"]
	require.True(t, ok)
	require.Equal(t, "tiered_expr", visiblePricing.BillingMode)
	require.NotEmpty(t, visiblePricing.BillingExpr)

	emptyExprPricing, ok := pricingByName["zz-tiered-empty-expr-model"]
	require.True(t, ok)
	require.Empty(t, emptyExprPricing.BillingMode)
	require.Empty(t, emptyExprPricing.BillingExpr)

	missingExprPricing, ok := pricingByName["zz-tiered-missing-expr-model"]
	require.True(t, ok)
	require.Empty(t, missingExprPricing.BillingMode)
	require.Empty(t, missingExprPricing.BillingExpr)
}

func TestListModelsUsesAdvancedCustomEndpointTypesFromPricingCache(t *testing.T) {
	withSelfUseModeEnabled(t)
	db := setupModelListControllerTestDB(t)

	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		model.InvalidatePricingCache()
	})

	require.NoError(t, db.Create(&model.User{
		Id:       1003,
		Username: "advanced-custom-model-list-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	channel := &model.Channel{
		Id:     701,
		Type:   constant.ChannelTypeAdvancedCustom,
		Key:    "advanced-custom-key",
		Status: common.ChannelStatusEnabled,
		Name:   "advanced-custom-channel",
		Group:  "default",
		Models: "gemini-3.5-flash",
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{
					IncomingPath: "/v1/chat/completions",
					UpstreamPath: "/v1/chat/completions",
				},
				{
					IncomingPath: "/v1/responses",
					UpstreamPath: "/v1beta/models/{model}:generateContent",
					Converter:    "openai_responses_to_gemini_generate_content",
					Models:       []string{"re:^gemini-"},
				},
			},
		},
	})
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "default",
		Model:     "gemini-3.5-flash",
		ChannelId: 701,
		Enabled:   true,
	}).Error)

	model.InitChannelCache()
	model.GetPricing()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", 1003)

	ListModels(ctx, constant.ChannelTypeOpenAI)

	payload := decodeListModelsPayload(t, recorder)
	require.Len(t, payload.Data, 1)
	require.Equal(t, "gemini-3.5-flash", payload.Data[0].Id)
	require.Equal(t, []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
	}, payload.Data[0].SupportedEndpointTypes)
}

func TestListModelsTokenLimitIncludesTieredBillingModel(t *testing.T) {
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{
		"zz-token-tiered-visible-model":      "tiered_expr",
		"zz-token-tiered-empty-expr-model":   "tiered_expr",
		"zz-token-tiered-missing-expr-model": "tiered_expr",
	}, map[string]string{
		"zz-token-tiered-visible-model":    `tier("base", p * 1 + c * 2)`,
		"zz-token-tiered-empty-expr-model": "",
	})
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "zz-token-tiered-visible-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-empty-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-tiered-missing-expr-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-token-unpriced-model", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-token-tiered-visible-model":      true,
		"zz-token-tiered-empty-expr-model":   true,
		"zz-token-tiered-missing-expr-model": true,
		"zz-token-unpriced-model":            true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)

	ids := decodeListModelsResponse(t, recorder)
	require.Contains(t, ids, "zz-token-tiered-visible-model")
	require.NotContains(t, ids, "zz-token-tiered-empty-expr-model")
	require.NotContains(t, ids, "zz-token-tiered-missing-expr-model")
	require.NotContains(t, ids, "zz-token-unpriced-model")
}

func TestListModelsTokenLimitUsesResolvedCustomAutoGroups(t *testing.T) {
	withSelfUseModeEnabled(t)
	originalMax := setting.GetMaxTokenAutoGroups()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("5"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMax)))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "vip", Model: "zz-vip-allowed", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "zz-vip-denied", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "zz-default-outside-snapshot", ChannelId: 1, Enabled: true},
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"zz-vip-allowed":              true,
		"zz-default-outside-snapshot": true,
		"zz-not-enabled":              true,
	})

	ListModels(ctx, constant.ChannelTypeOpenAI)
	ids := decodeListModelsResponse(t, recorder)
	require.Equal(t, map[string]struct{}{"zz-vip-allowed": {}}, ids)

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default"}`))
	emptyRecorder := httptest.NewRecorder()
	emptyCtx, _ := gin.CreateTestContext(emptyRecorder)
	emptyCtx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	common.SetContextKey(emptyCtx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(emptyCtx, constant.ContextKeyTokenModelLimit, map[string]bool{"zz-vip-allowed": true})

	require.NotPanics(t, func() {
		ListModels(emptyCtx, constant.ChannelTypeAnthropic)
	})
	var anthropicResponse struct {
		Data    []dto.AnthropicModel `json:"data"`
		FirstID string               `json:"first_id"`
		LastID  string               `json:"last_id"`
	}
	require.NoError(t, common.Unmarshal(emptyRecorder.Body.Bytes(), &anthropicResponse))
	require.Empty(t, anthropicResponse.Data)
	require.Empty(t, anthropicResponse.FirstID)
	require.Empty(t, anthropicResponse.LastID)
}

func TestSetupLoginDoesNotTouchPasswordWhenPasswordFieldOmitted(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}, &model.UserSession{}, &model.TwoFA{}, &model.PasskeyCredential{}))

	hashedPassword, err := common.Password2Hash("CurrentPassword123")
	require.NoError(t, err)
	user := &model.User{
		Username: "twofa-user",
		Password: hashedPassword,
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)

	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		setupLogin(&model.User{
			Id:          user.Id,
			AuthVersion: user.AuthVersion,
			Username:    user.Username,
			Role:        user.Role,
			Status:      user.Status,
			Group:       user.Group,
		}, nil, c)
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, hashedPassword, stored.Password)
}

func TestPricingSupplierQuotesAndStats(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run supplier pricing tests")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })

	var version string
	require.NoError(t, tx.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s", version)
	require.NoError(t, tx.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}, &model.Option{}, &model.SystemTask{}, &model.Supplier{}, &model.PerfMetricDaily{}, &model.PerfMetric{}))
	previousDB, previousExport := model.DB, common.DataExportEnabled
	previousOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = previousOptions })
	model.DB, common.DataExportEnabled = tx, false
	model.InvalidatePricingCache()
	supplierOverviewCache.Lock()
	clear(supplierOverviewCache.byGroup)
	supplierOverviewCache.Unlock()
	t.Cleanup(func() {
		model.DB, common.DataExportEnabled = previousDB, previousExport
		model.InvalidatePricingCache()
		supplierOverviewCache.Lock()
		clear(supplierOverviewCache.byGroup)
		supplierOverviewCache.Unlock()
	})

	ratios := ratio_setting.GetGroupRatioSetting()
	restoreModelRatios, err := ratios.GroupModelRatio.MarshalJSON()
	require.NoError(t, err)
	restoreProfiles, err := common.Marshal(supplier_setting.GetProfiles())
	require.NoError(t, err)
	previousUsable := setting.UserUsableGroups2JSONString()
	previousRatio := ratio_setting.GroupRatio2JSONString()
	previousSpecial := ratio_setting.GroupGroupRatio2JSONString()
	previousTierGroups := ratios.GroupSpecialUsableGroup.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousUsable))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatio))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(previousSpecial))
		require.NoError(t, ratios.GroupModelRatio.UnmarshalJSON(restoreModelRatios))
		require.NoError(t, supplier_setting.LoadProfiles(string(restoreProfiles)))
		ratios.GroupSpecialUsableGroup.Clear()
		ratios.GroupSpecialUsableGroup.AddAll(previousTierGroups)
	})

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"t10-special":"Special","t10-model":"Model","t10-base":"Base","t10-hidden":"Hidden","t10-private":"Private"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"t10-special":2,"t10-model":2,"t10-base":2,"t10-hidden":2,"t10-private":2}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"t10-tier":{"t10-special":0.5}}`))
	ratios.GroupSpecialUsableGroup.Set("t10-tier", map[string]string{"-:t10-private": ""})
	require.NoError(t, ratios.GroupModelRatio.UnmarshalJSON([]byte("{}")))
	require.NoError(t, supplier_setting.LoadProfiles("{}"))

	const modelName = "t10-pricing-model"
	savedModelRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedModelRatios)) })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"t10-pricing-model":37.5}`))
	var abilities []model.Ability
	for _, group := range []string{"t10-special", "t10-model", "t10-base", "t10-hidden", "t10-private"} {
		abilities = append(abilities, model.Ability{Group: group, Model: modelName, ChannelId: 100010, Enabled: true})
	}
	abilities = append(abilities, model.Ability{Group: "t10-private", Model: "t10-private-model", ChannelId: 100010, Enabled: true})
	require.NoError(t, tx.Create(&abilities).Error)

	request := func(handler gin.HandlerFunc, path, userGroup string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, userGroup)
		handler(ctx)
		return recorder
	}
	readPricing := func(userGroup string) map[string]any {
		response := request(GetPricing, "/api/pricing", userGroup)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var body map[string]any
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		require.Equal(t, true, body["success"])
		return body
	}

	baseline := readPricing("t10-tier")
	assert.Equal(t, map[string]any{}, baseline["group_model_ratio"])
	assert.Equal(t, map[string]any{"display_name": "t10-base", "description": "", "icon": "", "tags": []any{}, "sort": float64(0)}, baseline["suppliers"].(map[string]any)["t10-base"])
	assert.Equal(t, map[string]any{"t10-special": 0.5, "t10-model": 2.0, "t10-base": 2.0, "t10-hidden": 2.0}, baseline["group_ratio"])
	assert.Equal(t, map[string]any{"t10-special": "Special", "t10-model": "Model", "t10-base": "Base", "t10-hidden": "Hidden", "t10-tier": "User group"}, baseline["usable_group"])
	assert.Equal(t, "a42d372ccf0b5dd13ecf71203521f9d2", baseline["pricing_version"])
	found := false
	for _, row := range baseline["data"].([]any) {
		item := row.(map[string]any)
		assert.NotEqual(t, "t10-private-model", item["model_name"])
		if item["model_name"] == modelName {
			found = true
			assert.ElementsMatch(t, []any{"t10-special", "t10-model", "t10-base", "t10-hidden"}, item["enable_groups"])
		}
	}
	assert.True(t, found)

	for _, invalid := range []string{
		`{"website":"http://example.com"}`,
		`{"website":"javascript:alert(1)"}`,
		`{"website":"https:///missing-host"}`,
		`{"website":"https://example.org/` + strings.Repeat("a", 513) + `"}`,
		`{"joined_at":1740000000.5}`,
		`{"long_description":"` + strings.Repeat("界", 4001) + `"}`,
	} {
		assert.Error(t, model.UpdateOption(supplier_setting.ProfilesOption, `{"t10-model":`+invalid+`}`))
	}
	profileJSON := `{"t10-model":{"display_name":"Named","description":"Description","long_description":"Line one\nLine two","website":"https://example.com","joined_at":1740000000,"icon":"https://example.com/icon.png","tags":["tag"],"sort":3},"t10-hidden":{"hidden":true,"joined_at":null},"t10-private":{"display_name":"Private"}}`
	require.NoError(t, model.UpdateOption(supplier_setting.ProfilesOption, profileJSON))
	var saved model.Option
	require.NoError(t, tx.First(&saved, "key = ?", supplier_setting.ProfilesOption).Error)
	assert.JSONEq(t, profileJSON, saved.Value)

	require.NoError(t, ratios.GroupModelRatio.UnmarshalJSON([]byte(`{"t10-special":{"t10-pricing-model":1.5},"t10-model":{"t10-pricing-model":1.25},"t10-private":{"t10-pricing-model":1.75},"t10-hidden":{"t10-pricing-model":1.6}}`)))
	pricing := readPricing("t10-tier")
	suppliers := pricing["suppliers"].(map[string]any)
	assert.NotContains(t, suppliers, "t10-hidden")
	assert.NotContains(t, suppliers, "t10-private")
	assert.Equal(t, map[string]any{"display_name": "Named", "description": "Description", "long_description": "Line one\nLine two", "website": "https://example.com", "joined_at": float64(1740000000), "icon": "https://example.com/icon.png", "tags": []any{"tag"}, "sort": float64(3)}, suppliers["t10-model"])
	overrides := pricing["group_model_ratio"].(map[string]any)
	assert.Equal(t, map[string]any{"t10-model": map[string]any{modelName: 1.25}}, overrides)

	for _, group := range []string{"t10-special", "t10-model", "t10-base"} {
		ratio := pricing["group_ratio"].(map[string]any)[group]
		if models, ok := overrides[group].(map[string]any); ok {
			if override, exists := models[modelName]; exists {
				ratio = override
			}
		}
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		actual := helper.HandleGroupRatio(ctx, &relaycommon.RelayInfo{UserGroup: "t10-tier", UsingGroup: group, OriginModelName: modelName})
		assert.Equal(t, actual.GroupRatio, ratio, group)
	}

	anonymous := readPricing("")
	assert.Contains(t, anonymous["suppliers"], "t10-private")
	assert.NotContains(t, anonymous["suppliers"], "t10-hidden")
	assert.Equal(t, map[string]any{modelName: 1.5}, anonymous["group_model_ratio"].(map[string]any)["t10-special"])
	var sqlCalls atomic.Int64
	countSQL := func(*gorm.DB) { sqlCalls.Add(1) }
	const callback = "t10:count_sql"
	require.NoError(t, tx.Callback().Query().Before("gorm:query").Register(callback, countSQL))
	require.NoError(t, tx.Callback().Row().Before("gorm:row").Register(callback, countSQL))
	require.NoError(t, tx.Callback().Raw().Before("gorm:raw").Register(callback, countSQL))
	t.Cleanup(func() {
		assert.NoError(t, tx.Callback().Query().Remove(callback))
		assert.NoError(t, tx.Callback().Row().Remove(callback))
		assert.NoError(t, tx.Callback().Raw().Remove(callback))
	})

	t.Run("supplier overview", func(t *testing.T) {
		const fixed = "t37-fixed"
		const expression = "t37-expression"
		oldPrices := ratio_setting.ModelPrice2JSONString()
		defer func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices)) }()
		withTieredBillingConfig(t, map[string]string{expression: "tiered_expr"},
			map[string]string{expression: `tier("free", p * 0)`})
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t37-fixed":0.125,"t37-expression":0}`))
		vendor := model.Vendor{Name: "T37 vendor"}
		require.NoError(t, tx.Create(&vendor).Error)
		contextLengths := map[string]*int64{fixed: new(int64(32_768)), expression: new(int64(131_072))}
		for _, name := range []string{modelName, fixed, expression} {
			require.NoError(t, tx.Create(&model.Model{ModelName: name, VendorID: vendor.Id, Status: 1,
				ModelCatalogMetadata: model.ModelCatalogMetadata{ContextLength: contextLengths[name]}}).Error)
		}
		shanghai, err := time.LoadLocation("Asia/Shanghai")
		require.NoError(t, err)
		now := time.Now().In(shanghai)
		require.NoError(t, tx.Create(&[]model.PerfMetricDaily{
			{Date: now.AddDate(0, 0, -2).Format(time.DateOnly), Timezone: shanghai.String(), ModelName: modelName, Group: "t10-model", SampleCount: 30, SuccessCount: 24},
			{Date: now.AddDate(0, 0, -7).Format(time.DateOnly), Timezone: shanghai.String(), ModelName: fixed, Group: "t10-model", SampleCount: 10, SuccessCount: 6},
			{Date: now.AddDate(0, 0, -8).Format(time.DateOnly), Timezone: shanghai.String(), ModelName: fixed, Group: "t10-model", SampleCount: 100, SuccessCount: 100},
			{Date: now.AddDate(0, 0, -2).Format(time.DateOnly), Timezone: shanghai.String(), ModelName: modelName, Group: "t10-base", SampleCount: 5, SuccessCount: 5},
		}).Error)
		for _, name := range []string{fixed, expression} {
			require.NoError(t, tx.Create(&model.Ability{Group: "t10-model", Model: name, ChannelId: 100010, Enabled: true}).Error)
		}
		model.InvalidatePricingCache()

		router := gin.New()
		router.Use(func(c *gin.Context) {
			common.SetContextKey(c, constant.ContextKeyUserGroup, "t10-tier")
			if c.GetHeader("Test-Preferences") == "disabled" {
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{
					DisabledSuppliers: map[string][]string{modelName: {"t10-model"}},
				})
			}
		})
		router.GET("/suppliers", GetPricingSuppliers)
		router.GET("/suppliers/:name", middleware.DisableCache(), GetPricingSupplier)
		fetch := func(path, preferences string) *httptest.ResponseRecorder {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Test-Preferences", preferences)
			router.ServeHTTP(recorder, req)
			return recorder
		}
		coldSQLStart := sqlCalls.Load()
		list := fetch("/suppliers", "")
		require.Equal(t, http.StatusOK, list.Code)
		t.Logf("cold overview SQL=%d", sqlCalls.Load()-coldSQLStart)
		sqlCalls.Store(0)
		var populatedList struct{ Data []map[string]any }
		require.NoError(t, common.Unmarshal(list.Body.Bytes(), &populatedList))
		rowsByGroup := make(map[string]map[string]any)
		for _, row := range populatedList.Data {
			rowsByGroup[row["name"].(string)] = row
		}
		require.Contains(t, rowsByGroup, "t10-model")
		require.Contains(t, rowsByGroup, "t10-base")
		assert.EqualValues(t, 131_072, rowsByGroup["t10-model"]["max_context_length"])
		assert.Equal(t, 0.75, rowsByGroup["t10-model"]["availability_7d"])
		assert.NotContains(t, rowsByGroup["t10-base"], "max_context_length")
		assert.NotContains(t, rowsByGroup["t10-base"], "availability_7d")
		assert.NotContains(t, list.Body.String(), "t10-hidden")
		assert.NotContains(t, list.Body.String(), "t10-private")
		var priceRow map[string]any
		for _, row := range pricing["data"].([]any) {
			if row.(map[string]any)["model_name"] == modelName {
				priceRow = row.(map[string]any)
			}
		}
		require.NotNil(t, priceRow)
		for group, ratio := range map[string]float64{"t10-special": 0.5, "t10-model": 1.25, "t10-base": 2} {
			response := fetch("/suppliers/"+group, "disabled")
			require.Equal(t, http.StatusOK, response.Code)
			var body struct{ Data supplierOverview }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
			assert.Equal(t, 1, body.Data.ModelFamilyCount)
			if group == "t10-model" {
				require.NotNil(t, body.Data.MaxContextLength)
				require.NotNil(t, body.Data.Availability7d)
				assert.EqualValues(t, 131_072, *body.Data.MaxContextLength)
				assert.Equal(t, 0.75, *body.Data.Availability7d)
				assert.Equal(t, 3, body.Data.ModelCount)
				require.NotNil(t, body.Data.MinRequestPrice)
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{OriginModelName: fixed, UserGroup: "t10-tier", UsingGroup: group}
				price, err := helper.ModelPriceHelper(ctx, info, 0, &relaytypes.TokenCountMeta{})
				require.NoError(t, err)
				require.True(t, price.UsePrice)
				assert.Equal(t, 0.125, price.ModelPrice)
				assert.Equal(t, 2.0, price.GroupRatioInfo.GroupRatio)
				assert.Equal(t, 125000, price.QuotaToPreConsume)
				assert.Equal(t, float64(price.QuotaToPreConsume)/common.QuotaPerUnit, *body.Data.MinRequestPrice)
			} else {
				assert.Equal(t, 1, body.Data.ModelCount)
				assert.Nil(t, body.Data.MinRequestPrice)
				assert.NotContains(t, response.Body.String(), `"max_context_length"`)
				assert.NotContains(t, response.Body.String(), `"availability_7d"`)
			}
			require.NotNil(t, body.Data.MinInputPrice)
			assert.Equal(t, priceRow["model_ratio"].(float64)*2*ratio, *body.Data.MinInputPrice, group)
			assert.Equal(t, group == "t10-model", body.Data.Disabled)
		}
		assert.Zero(t, sqlCalls.Load())
		assert.JSONEq(t, list.Body.String(), fetch("/suppliers", "").Body.String())
		assert.Contains(t, fetch("/suppliers/t10-model", "").Body.String(), `"disabled":false`)
		publicList := request(GetPricingSuppliers, "/api/pricing/suppliers", "")
		require.Equal(t, http.StatusOK, publicList.Code)
		var publicBody struct{ Data []supplierOverview }
		require.NoError(t, common.Unmarshal(publicList.Body.Bytes(), &publicBody))
		foundSpecial := false
		for _, row := range publicBody.Data {
			if row.Name == "t10-special" {
				foundSpecial = true
				require.NotNil(t, row.MinInputPrice)
				assert.Equal(t, priceRow["model_ratio"].(float64)*2*1.5, *row.MinInputPrice)
			}
		}
		assert.True(t, foundSpecial)
		// The anonymous request above warmed a different user-group cache.
		sqlCalls.Store(0)
		measure404 := func(path string) (*httptest.ResponseRecorder, time.Duration) {
			start := time.Now()
			response := fetch(path, "")
			return response, time.Since(start)
		}
		hidden, hiddenElapsed := measure404("/suppliers/t10-hidden")
		unknown, unknownElapsed := measure404("/suppliers/no-supplier")
		_, unknownFirst := measure404("/suppliers/no-supplier")
		_, hiddenSecond := measure404("/suppliers/t10-hidden")
		t.Logf("warm 404 hidden=%s/%s unknown=%s/%s, warm overview SQL=%d",
			hiddenElapsed, hiddenSecond, unknownElapsed, unknownFirst, sqlCalls.Load())
		assert.Zero(t, sqlCalls.Load())
		assert.Equal(t, http.StatusNotFound, hidden.Code)
		assert.Equal(t, hidden.Code, unknown.Code)
		assert.Equal(t, hidden.Body.String(), unknown.Body.String())
		assert.Equal(t, hidden.Result().Header, unknown.Result().Header)
	})

	t.Run("hourly supplier visibility pagination and fixed queries", func(t *testing.T) {
		originalGroups := setting.UserUsableGroups2JSONString()
		defer func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalGroups)) }()
		defer func() { model.DB = tx }()
		hour := time.Now().Truncate(time.Hour).Add(-2 * time.Hour).Unix()
		require.NoError(t, tx.Create(&[]model.PerfMetric{
			{ModelName: modelName, Group: "t10-model", BucketTs: hour, RequestCount: 20, SuccessCount: 20},
			{ModelName: "t37-fixed", Group: "t10-model", BucketTs: hour + 300, RequestCount: 60, SuccessCount: 20},
			{ModelName: modelName, Group: "t10-hidden", BucketTs: hour, RequestCount: 100},
			{ModelName: modelName, Group: "t10-private", BucketTs: hour, RequestCount: 100},
		}).Error)
		router := gin.New()
		router.GET("/suppliers/:name", GetPricingSupplier)
		fetchDetail := func(path string) *httptest.ResponseRecorder {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
			return recorder
		}
		for _, tc := range []struct {
			groups string
			count  int
		}{
			{`{"t10-model":"Model","t10-hidden":"Hidden"}`, 1},
			{`{"t10-model":"Model","t10-base":"Base","t10-special":"Special","t10-hidden":"Hidden"}`, 3},
		} {
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(tc.groups))
			model.DB = tx.Session(&gorm.Session{})
			supplierOverviewCache.Lock()
			delete(supplierOverviewCache.byGroup, "")
			supplierOverviewCache.Unlock()
			model.GetPricing() // Measure the metrics queries with the existing catalog warm.
			sqlCalls.Store(0)
			list := request(GetPricingSuppliers, "/api/pricing/suppliers", "")
			require.Equal(t, http.StatusOK, list.Code)
			assert.EqualValues(t, 2, sqlCalls.Load(), "cold list (%d suppliers)", tc.count)
			assert.NotContains(t, list.Body.String(), "t10-hidden")
			assert.NotContains(t, list.Body.String(), "t10-private")
			var suppliers struct{ Data []supplierOverview }
			require.NoError(t, common.Unmarshal(list.Body.Bytes(), &suppliers))
			assert.Len(t, suppliers.Data, tc.count)

			sqlCalls.Store(0)
			detail := fetchDetail("/suppliers/t10-model?p=2&page_size=1")
			require.Equal(t, http.StatusOK, detail.Code)
			assert.Zero(t, sqlCalls.Load(), "warm supplier detail")
			var response struct {
				Data struct {
					supplierOverview
					Models struct {
						Page  int
						Total int
						Items []struct {
							ModelName       string                         `json:"model_name"`
							Availability24h perfmetrics.HourlyAvailability `json:"availability_24h"`
						}
					}
				}
			}
			require.NoError(t, common.Unmarshal(detail.Body.Bytes(), &response))
			require.NotNil(t, response.Data.Availability24h)
			assert.Equal(t, []perfmetrics.HourlyPoint{{Ts: hour, RequestCount: 80, SuccessCount: 40, SuccessRate: 50}}, response.Data.Availability24h.Series)
			assert.Equal(t, 2, response.Data.Models.Page)
			assert.Equal(t, 3, response.Data.Models.Total)
			require.Len(t, response.Data.Models.Items, 1)
			assert.Equal(t, "t37-expression", response.Data.Models.Items[0].ModelName)
			assert.Empty(t, response.Data.Models.Items[0].Availability24h.Series)
			assert.Equal(t, http.StatusNotFound, fetchDetail("/suppliers/t10-hidden").Code)
			assert.Equal(t, http.StatusNotFound, fetchDetail("/suppliers/t10-private").Code)

			sqlCalls.Store(0)
			summary := request(GetPerfMetricsSummary, "/api/perf-metrics/summary?recent_model="+modelName+"&recent_model=t37-fixed", "")
			require.Equal(t, http.StatusOK, summary.Code, summary.Body.String())
			assert.EqualValues(t, 2, sqlCalls.Load(), "cold summary (%d suppliers)", tc.count)
			var models struct{ Data perfmetrics.SummaryAllResult }
			require.NoError(t, common.Unmarshal(summary.Body.Bytes(), &models))
			assert.EqualValues(t, 20, models.Data.Availability24h[modelName].RequestCount)
			sqlCalls.Store(0)
			require.Equal(t, http.StatusOK, request(GetPerfMetricsSummary, "/api/perf-metrics/summary?recent_model=t37-fixed&recent_model="+modelName, "").Code)
			assert.Zero(t, sqlCalls.Load(), "warm summary")
		}
	})

	delete(pricing, "suppliers")
	delete(pricing, "group_model_ratio")
	delete(baseline, "suppliers")
	delete(baseline, "group_model_ratio")
	assert.Equal(t, baseline, pricing)

	// Invalidate the pricing TTL to catch any implicit cache refresh in the stats handler.
	model.InvalidatePricingCache()
	sqlCalls.Store(0)

	const statsPath = "/api/pricing/supplier-stats?model="
	cacheHitRate := 0.5
	value := supplierstats.Stats{CacheHitRate: &cacheHitRate, RequestCount: 4, SuccessRate: 0.75, AvgTtftMs: 20, AvgLatencyMs: 400, AvgTps: 12.5, WindowSec: 3600}
	statsResponse := request(func(c *gin.Context) {
		getPricingSupplierStats(c, func(name, group string) (supplierstats.Stats, bool) {
			assert.Equal(t, modelName, name)
			assert.NotContains(t, []string{"t10-hidden", "t10-private"}, group)
			return value, group == "t10-model"
		})
	}, statsPath+modelName, "t10-tier")
	require.Equal(t, http.StatusOK, statsResponse.Code)
	var body map[string]any
	require.NoError(t, common.Unmarshal(statsResponse.Body.Bytes(), &body))
	// Check the complete public response so extra channel fields cannot slip through decoding.
	assert.Equal(t, map[string]any{
		"success":          true,
		"snapshot_age_sec": float64(-1),
		"preferred":        map[string]any{},
		"basis":            map[string]any{},
		"data": map[string]any{
			"t10-model": map[string]any{
				"request_count":  float64(4),
				"success_rate":   0.75,
				"avg_ttft_ms":    float64(20),
				"avg_latency_ms": float64(400),
				"avg_tps":        12.5,
				"window_sec":     float64(3600),
				"cache_hit_rate": 0.5,
			},
		},
	}, body)

	for _, tc := range []struct {
		name string
		want int
	}{
		{modelName, http.StatusOK},
		{"unknown", http.StatusNotFound},
		{"t10-private-model", http.StatusNotFound},
		{strings.Repeat("a", 129), http.StatusBadRequest},
		{"", http.StatusBadRequest},
	} {
		response := request(GetPricingSupplierStats, statsPath+tc.name, "t10-tier")
		assert.Equal(t, tc.want, response.Code, response.Body.String())
		if tc.want == http.StatusOK {
			assert.Contains(t, response.Body.String(), `"data":{}`)
		}
	}
	assert.Zero(t, sqlCalls.Load())

	t.Run("uptime filters hidden and unavailable groups before totaling", func(t *testing.T) {
		shanghai, err := time.LoadLocation("Asia/Shanghai")
		require.NoError(t, err)
		date := time.Now().In(shanghai).AddDate(0, 0, -1).Format(time.DateOnly)
		rows := []model.PerfMetricDaily{
			{Date: date, Timezone: shanghai.String(), ModelName: modelName, Group: "t10-model", SampleCount: 25, SuccessCount: 20, FailureCount: 5},
			{Date: date, Timezone: shanghai.String(), ModelName: modelName, Group: "t10-special", SampleCount: 5, SuccessCount: 5},
			{Date: date, Timezone: shanghai.String(), ModelName: modelName, Group: "t10-private", SampleCount: 100},
			{Date: date, Timezone: shanghai.String(), ModelName: modelName, Group: "t10-hidden", SampleCount: 100},
		}
		require.NoError(t, tx.Create(&rows).Error)
		response := request(GetPricingUptime, "/api/pricing/uptime?days=1&model="+modelName, "t10-tier")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var body struct {
			Data struct {
				Overall []map[string]any
				Groups  map[string][]map[string]any
			}
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, []map[string]any{{"date": date, "sample_count": float64(30), "uptime_rate": 25.0 / 30}}, body.Data.Overall)
		assert.Contains(t, body.Data.Groups, "t10-model")
		assert.NotContains(t, body.Data.Groups, "t10-hidden")
		assert.NotContains(t, body.Data.Groups, "t10-private")
		assert.Equal(t, []map[string]any{{"date": date, "sample_count": float64(5), "insufficient": true}}, body.Data.Groups["t10-special"])
	})

	t.Run("supplier stats preferences", func(t *testing.T) {
		sqlCalls.Store(0)
		originalAutoGroups := setting.AutoGroups2JsonString()
		t.Cleanup(func() { require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups)) })
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t10-model","t10-base","t10-special"]`))
		latencies := map[string]int64{"t10-model": 300, "t10-base": 100, "t10-special": 900}
		response := request(func(c *gin.Context) {
			getPricingSupplierStats(c, func(_, group string) (supplierstats.Stats, bool) {
				latency, ok := latencies[group]
				return supplierstats.Stats{RequestCount: 1000, SuccessRate: 1, AvgTtftMs: latency}, ok
			})
		}, statsPath+modelName, "t10-tier")
		require.Equal(t, http.StatusOK, response.Code)
		var body struct {
			Preferred map[string]string `json:"preferred"`
			Basis     map[string]string `json:"basis"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, "t10-special", body.Preferred["price"])
		assert.Equal(t, "t10-base", body.Preferred["speed"])
		assert.NotEmpty(t, body.Preferred["balanced"])
		assert.Empty(t, body.Basis)
		assert.Zero(t, sqlCalls.Load())
		t.Run("suspended supplier excluded even with enabled abilities", func(t *testing.T) {
			suspended := model.Supplier{UserID: 100037, GroupName: new("t10-special"), Status: model.SupplierSuspended}
			require.NoError(t, tx.Create(&suspended).Error)
			t.Cleanup(func() {
				require.NoError(t, tx.Delete(&suspended).Error)
				require.NoError(t, model.RefreshSupplierRouting())
			})
			require.NoError(t, model.RefreshSupplierRouting())
			sqlCalls.Store(0)
			response := request(GetPricingSupplierStats, statsPath+modelName, "t10-tier")
			require.Equal(t, http.StatusOK, response.Code)
			var result struct{ Preferred map[string]string }
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, "t10-model", result.Preferred["price"])
			assert.Zero(t, sqlCalls.Load())
		})

	})

	t.Run("billing model variants", func(t *testing.T) {
		const base = "t18-billing-model"
		const low = base + "@effort:low"
		const high = base + "@effort:high"
		const preferred = "t10-model"
		const fallback = "t10-base"
		originalPrices := ratio_setting.ModelPrice2JSONString()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(originalPrices)) })
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t18-billing-model":0.02}`))
		require.NoError(t, ratios.GroupModelRatio.UnmarshalJSON([]byte(`{
			"t10-model":{"t18-billing-model":0.25,"t18-billing-model@effort:high":8},
			"t10-base":{"t18-billing-model@effort:high":0.1}
		}`)))
		for i, group := range []string{fallback, preferred} {
			id := 100018 + i
			require.NoError(t, tx.Create(&model.Channel{
				Id: id, Name: group, Group: group, Key: "test", Type: constant.ChannelTypeOpenAI,
				Status: common.ChannelStatusEnabled, Models: strings.Join([]string{base, low, high}, ","),
			}).Error)
			for _, name := range []string{base, low, high} {
				require.NoError(t, tx.Create(&model.Ability{Group: group, Model: name, ChannelId: id, Enabled: true}).Error)
			}
		}
		originalCache := common.MemoryCacheEnabled
		common.MemoryCacheEnabled = true
		model.InitChannelCache()
		t.Cleanup(func() {
			common.MemoryCacheEnabled = originalCache
			if originalCache && previousDB != nil {
				model.DB = previousDB
				model.InitChannelCache()
				model.DB = tx
			}
		})
		model.InvalidatePricingCache()
		// This group serves the fixed-price model only through its alias, so another row cannot hide a missing alias price.
		require.NoError(t, tx.Create(&model.Ability{Group: "t10-special", Model: high, ChannelId: 100018, Enabled: true}).Error)
		quotes := readPricing("t10-tier")
		const aliasTier = "t37-alias-price-tier"
		aliasQuotes := readPricing(aliasTier)
		var aliasPrice any
		for _, quote := range aliasQuotes["data"].([]any) {
			row := quote.(map[string]any)
			if row["model_name"] == high {
				aliasPrice = row["model_price"]
			}
		}
		require.Equal(t, 0.02, aliasPrice)
		overview := request(GetPricingSuppliers, "/api/pricing/suppliers", aliasTier)
		require.Equal(t, http.StatusOK, overview.Code)
		var result struct{ Data []supplierOverview }
		require.NoError(t, common.Unmarshal(overview.Body.Bytes(), &result))
		foundAliasSupplier := false
		for _, row := range result.Data {
			if row.Name == "t10-special" {
				foundAliasSupplier = true
				require.NotNil(t, row.MinRequestPrice)
				ratio := aliasQuotes["group_ratio"].(map[string]any)["t10-special"].(float64)
				assert.Equal(t, aliasPrice.(float64)*ratio, *row.MinRequestPrice)
			}
		}
		assert.True(t, foundAliasSupplier)
		groupModels := quotes["group_model_ratio"].(map[string]any)
		assert.NotContains(t, groupModels, fallback)
		sqlCalls.Store(0)
		for _, tc := range []struct{ name, model string }{
			{"reasoning suffix", low},
			{"ordinary model", base},
			{"conflicting variant override", high},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, strategy := range []string{"price", "balanced"} {
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
					common.SetContextKey(ctx, constant.ContextKeyUserGroup, "t10-tier")
					common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{fallback, preferred})
					common.SetContextKey(ctx, constant.ContextKeyTokenRouteStrategy, strategy)
					_, group, err := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
						Ctx: ctx, TokenGroup: "auto", ModelName: tc.model,
					})
					require.NoError(t, err)
					assert.Equal(t, preferred, group, strategy)
				}
				for group, want := range map[string]float64{preferred: 0.25, fallback: 2} {
					quote := quotes["group_ratio"].(map[string]any)[group]
					if byModel, ok := groupModels[group].(map[string]any); ok {
						if override, exists := byModel[tc.model]; exists {
							quote = override
						}
					}
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
					info := &relaycommon.RelayInfo{OriginModelName: tc.model, UserGroup: "t10-tier", UsingGroup: group}
					price, err := helper.ModelPriceHelper(ctx, info, 1000, &relaytypes.TokenCountMeta{})
					require.NoError(t, err)
					assert.Equal(t, base, info.GetBillingModelName())
					assert.Equal(t, want, quote, group)
					assert.Equal(t, quote, price.GroupRatioInfo.GroupRatio, group)
				}
			})
		}
		assert.Zero(t, sqlCalls.Load())
	})

	t.Run("unconfigured and configured aliases", func(t *testing.T) {
		require.NoError(t, i18n.Init())
		withSelfUseModeDisabled(t)
		const group = "t37b-quotes"
		const alias = "t37b-quote@effort:high"
		const base = "t37b-quote"
		const userID = 103710
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"t37b-quotes":"Quotes"}`))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"t37b-quotes":2}`))
		supplier := model.Supplier{UserID: userID, GroupName: new(group), Status: model.SupplierActive}
		require.NoError(t, tx.Create(&supplier).Error)
		channel := model.Channel{Id: 103710, Name: group, Group: group, Type: constant.ChannelTypeOpenAI,
			Key: "test", Status: common.ChannelStatusEnabled, Models: alias}
		require.NoError(t, tx.Create(&channel).Error)
		require.NoError(t, tx.Create(&model.Ability{Group: group, Model: alias, ChannelId: channel.Id, Enabled: true}).Error)

		previousPrices := ratio_setting.ModelPrice2JSONString()
		previousModelRatios := ratio_setting.ModelRatio2JSONString()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
		})
		for _, tc := range []struct {
			name, prices, modelRatios, mode, expression string
			wantPrice, wantRatio                        float64
			rejected, selfUse                           bool
		}{
			{name: "unconfigured alias", rejected: true},
			{name: "site-wide fallback accepted", selfUse: true, wantRatio: 37.5},
			{name: "zero ratio alias", modelRatios: `{"t37b-quote":0}`},
			{name: "fixed alias", prices: `{"t37b-quote":0.125}`, wantPrice: 0.125},
			{name: "token alias", modelRatios: `{"t37b-quote":2}`, wantRatio: 2},
			{name: "expression alias", mode: "tiered_expr", expression: `tier("base", p * 2)`},
			{name: "expression without formula overrides fixed price", prices: `{"t37b-quote":0.125}`, mode: "tiered_expr", rejected: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if tc.selfUse {
					withSelfUseModeEnabled(t)
				}
				if tc.prices == "" {
					tc.prices = "{}"
				}
				if tc.modelRatios == "" {
					tc.modelRatios = "{}"
				}
				modes, expressions := map[string]string{}, map[string]string{}
				if tc.mode != "" {
					modes[base] = tc.mode
				}
				if tc.expression != "" {
					expressions[base] = tc.expression
				}
				withTieredBillingConfig(t, modes, expressions)
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(tc.prices))
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(tc.modelRatios))
				model.InvalidatePricingCache()
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{OriginModelName: alias, UsingGroup: group}
				actual, err := helper.ModelPriceHelper(ctx, info, 1000, &relaytypes.TokenCountMeta{})
				assert.Equal(t, base, info.GetBillingModelName())

				supplierResponse := request(func(c *gin.Context) {
					c.Set("id", userID)
					c.Set("supplier_identity", middleware.SupplierIdentity{ID: supplier.ID, GroupName: group, Status: supplier.Status})
					GetSupplierPricing(c)
				}, "/api/supplier/pricing", "")
				require.Equal(t, http.StatusOK, supplierResponse.Code, supplierResponse.Body.String())
				var supplierBody struct{ Data []supplierModelPrice }
				require.NoError(t, common.Unmarshal(supplierResponse.Body.Bytes(), &supplierBody))
				overviewResponse := request(GetPricingSuppliers, "/api/pricing/suppliers", t.Name())
				require.Equal(t, http.StatusOK, overviewResponse.Code)
				var overviewBody struct{ Data []supplierOverview }
				require.NoError(t, common.Unmarshal(overviewResponse.Body.Bytes(), &overviewBody))
				var overview *supplierOverview
				for _, row := range overviewBody.Data {
					if row.Name == group {
						overview = &row
					}
				}
				require.NotNil(t, overview)
				assert.Equal(t, 1, overview.ModelCount)
				if tc.rejected {
					assert.Error(t, err)
					assert.Empty(t, supplierBody.Data)
					assert.Nil(t, overview.MinInputPrice)
					assert.Nil(t, overview.MinRequestPrice)
					return
				}
				require.NoError(t, err)
				require.Len(t, supplierBody.Data, 1)
				quote := supplierBody.Data[0]
				assert.Equal(t, actual.GroupRatioInfo.GroupRatio, quote.CurrentRatio)
				var marketRow map[string]any
				for _, row := range readPricing("")["data"].([]any) {
					if row.(map[string]any)["model_name"] == alias {
						marketRow = row.(map[string]any)
					}
				}
				require.NotNil(t, marketRow)
				assert.Equal(t, float64(quote.BasePrice.QuotaType), marketRow["quota_type"])
				assert.Equal(t, quote.BasePrice.ModelPrice, marketRow["model_price"])
				assert.Equal(t, quote.BasePrice.ModelRatio, marketRow["model_ratio"])
				if tc.mode == "tiered_expr" {
					require.NotNil(t, info.TieredBillingSnapshot)
					assert.Equal(t, info.TieredBillingSnapshot.ExprString, quote.BasePrice.BillingExpr)
					assert.Equal(t, quote.BasePrice.BillingExpr, marketRow["billing_expr"])
					assert.Nil(t, overview.MinInputPrice)
					assert.Nil(t, overview.MinRequestPrice)
				} else if actual.UsePrice {
					assert.Equal(t, tc.wantPrice, actual.ModelPrice)
					require.NotNil(t, overview.MinRequestPrice)
					assert.Equal(t, quote.BasePrice.ModelPrice*quote.CurrentRatio, *overview.MinRequestPrice)
					assert.Equal(t, float64(actual.QuotaToPreConsume)/common.QuotaPerUnit, *overview.MinRequestPrice)
				} else {
					assert.Equal(t, tc.wantRatio, actual.ModelRatio)
					assert.Equal(t, actual.ModelRatio, quote.BasePrice.ModelRatio)
					require.NotNil(t, overview.MinInputPrice)
					assert.Equal(t, quote.BasePrice.ModelRatio*quote.CurrentRatio*1_000_000/common.QuotaPerUnit, *overview.MinInputPrice)
				}
			})
		}
	})

	t.Run("plugin quote paths", func(t *testing.T) {
		const base = "t37b-plugin"
		const alias = base + "@effort:high"
		previousPrices := ratio_setting.ModelPrice2JSONString()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t37b-plugin":0.125,"t37b-plugin@effort:high":0.25}`))

		for _, tc := range []struct {
			name     string
			usage    map[string]jsplugin.UsageFieldSchema
			variants []model.PricingPluginVariant
			ordinary bool
		}{
			{name: "task usage schema", usage: map[string]jsplugin.UsageFieldSchema{}},
			{name: "task provider variants", variants: []model.PricingPluginVariant{{PluginKey: "fixture"}}},
			{name: "HTTP price alongside task variants", variants: []model.PricingPluginVariant{{PluginKey: "fixture"}}, ordinary: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				row := model.Pricing{ModelName: alias, QuotaType: 1, ModelPrice: 0.25,
					BillingUsageSchema: tc.usage, BillingPluginVariants: tc.variants, OrdinaryPricing: tc.ordinary}
				effective, priced := row.SetBaseModelPricing(service.ResolveBillingModelName(alias))
				require.True(t, priced)
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{OriginModelName: alias, UsingGroup: "t37b-quotes"}
				if tc.ordinary {
					actual, err := helper.ModelPriceHelper(ctx, info, 1000, &relaytypes.TokenCountMeta{})
					require.NoError(t, err)
					assert.Equal(t, base, effective)
					assert.Equal(t, actual.ModelPrice, row.ModelPrice)
				} else {
					actual, err := helper.ModelPriceHelperPerCall(ctx, info)
					require.NoError(t, err)
					assert.Equal(t, alias, effective)
					assert.Equal(t, actual.ModelPrice, row.ModelPrice)
				}
				assert.Equal(t, tc.usage, row.BillingUsageSchema)
				assert.Equal(t, tc.variants, row.BillingPluginVariants)
			})
		}
	})

	t.Run("warm requests while the database query is blocked", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			coldOverview bool
		}{
			{"cold overview and warm overview", true},
			{"forced refresh and warm market", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				const warmGroup = "t37b-warm"
				warm := request(GetPricingSuppliers, "/api/pricing/suppliers", warmGroup)
				require.Equal(t, http.StatusOK, warm.Code)
				if tc.coldOverview {
					model.InvalidatePricingCache()
				}

				entered, release := make(chan struct{}), make(chan struct{})
				const blockCallback = "t37b:block_pricing_directory"
				var blockOnce atomic.Bool
				require.NoError(t, tx.Callback().Row().Before("gorm:row").Register(blockCallback, func(db *gorm.DB) {
					if db.Statement.Table == "abilities" && blockOnce.CompareAndSwap(false, true) {
						close(entered)
						<-release
					}
				}))
				defer func() { assert.NoError(t, tx.Callback().Row().Remove(blockCallback)) }()

				refreshDone := make(chan struct{})
				go func() {
					defer close(refreshDone)
					if tc.coldOverview {
						request(GetPricingSuppliers, "/api/pricing/suppliers", "t37b-cold")
					} else {
						model.RefreshPricing()
					}
				}()
				var done chan *httptest.ResponseRecorder
				defer func() {
					close(release)
					<-refreshDone
					if done != nil {
						<-done
					}
				}()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatal("pricing refresh did not reach the PostgreSQL query")
				}
				handler := GetPricing
				if tc.coldOverview {
					handler = GetPricingSuppliers
				}
				done = make(chan *httptest.ResponseRecorder, 1)
				go func(result chan<- *httptest.ResponseRecorder) {
					result <- request(handler, "/api/pricing", warmGroup)
				}(done)
				select {
				case response := <-done:
					done = nil
					assert.Equal(t, http.StatusOK, response.Code)
				case <-time.After(5 * time.Second):
					t.Error("cached request blocked by the PostgreSQL refresh")
				}
			})
		}
	})
}
