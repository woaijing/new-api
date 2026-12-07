package service

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service/supplierstats"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}

func TestPreferredSupplierGroupsMatchesRelayOrder(t *testing.T) {
	const modelName = "test-preferred-suppliers"
	previousGroups := setting.UserUsableGroups2JSONString()
	previousRatio := ratio_setting.GroupRatio2JSONString()
	previousAuto := setting.AutoGroups2JsonString()
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousRatio))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(previousAuto))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"pref-slow":"Slow","pref-medium":"Medium","pref-fast":"Fast"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"pref-slow":1,"pref-medium":2,"pref-fast":3}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["pref-medium","pref-slow","pref-fast"]`))

	groups := []string{"pref-medium", "pref-slow", "pref-fast"}
	lookup := func(_, group string) (supplierstats.Stats, bool) {
		latency := map[string]int64{"pref-slow": 900, "pref-medium": 300, "pref-fast": 100}[group]
		return supplierstats.Stats{RequestCount: requestRouteOptions.minSamples, SuccessRate: 1, AvgTtftMs: latency}, true
	}
	preferred, basis := PreferredSupplierGroups(newRequestAutoGroupsContext(), modelName, groups, lookup)
	assert.Empty(t, basis)
	for strategy, winner := range map[string]string{"price": "pref-slow", "speed": "pref-fast"} {
		ctx := newRequestAutoGroupsContext()
		common.SetContextKey(ctx, constant.ContextKeyTokenRouteStrategy, strategy)
		order := requestSupplierGroupOrder(ctx, modelName, func(strategy, name, userGroup string, candidates []string) []string {
			ordered, _ := orderSupplierGroups(strategy, name, userGroup, candidates, supplierRouteRatio, lookup, requestRouteOptions, rand.Shuffle)
			return ordered
		})
		require.NotEmpty(t, order.allowed)
		assert.Equal(t, winner, preferred[strategy])
		assert.Equal(t, order.allowed[0], preferred[strategy])
	}
	missingStats := func(string, string) (supplierstats.Stats, bool) { return supplierstats.Stats{}, false }
	preferred, basis = PreferredSupplierGroups(newRequestAutoGroupsContext(), modelName, groups, missingStats)
	assert.Equal(t, "pref-slow", preferred["speed"])
	assert.Equal(t, "insufficient_metrics", basis["speed"])
	assert.Equal(t, "insufficient_metrics", basis["balanced"])

	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyUserSetting, dto.UserSetting{
		DisabledSuppliers: map[string][]string{modelName: {"pref-slow", "pref-fast"}},
	})
	preferred, basis = PreferredSupplierGroups(ctx, modelName, groups, lookup)
	for _, strategy := range []string{"price", "speed", "balanced"} {
		assert.Equal(t, "pref-medium", preferred[strategy])
		assert.Equal(t, "single_candidate", basis[strategy])
	}
	t.Run("ties keep Auto order", func(t *testing.T) {
		tiedStats := func(string, string) (supplierstats.Stats, bool) {
			return supplierstats.Stats{RequestCount: requestRouteOptions.minSamples, SuccessRate: 1, AvgTtftMs: 100}, true
		}
		ctx := newRequestAutoGroupsContext()
		preferred, _ := PreferredSupplierGroups(ctx, modelName, groups, tiedStats)
		assert.Equal(t, "pref-medium", preferred["speed"])
	})

	t.Run("hidden winner is omitted", func(t *testing.T) {
		profiles, err := common.Marshal(supplier_setting.GetProfiles())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, supplier_setting.LoadProfiles(string(profiles))) })
		require.NoError(t, supplier_setting.LoadProfiles(`{"pref-slow":{"hidden":true}}`))
		preferred, basis := PreferredSupplierGroups(newRequestAutoGroupsContext(), modelName, groups, lookup)
		assert.NotContains(t, preferred, "price")
		assert.NotContains(t, basis, "price")
		assert.Equal(t, "pref-fast", preferred["speed"])
	})

}

func TestOrderSupplierGroups(t *testing.T) {
	prices := map[string]float64{"a": 3, "b": 1, "c": 1, "d": 2, "e": 2, "f": 1}
	metrics := map[string]supplierstats.Stats{
		"a": {RequestCount: 20, SuccessRate: 0.9, AvgTtftMs: 88},
		"b": {RequestCount: 20, SuccessRate: 0.9, AvgLatencyMs: 80},
		"d": {RequestCount: 19, SuccessRate: 1, AvgTtftMs: 1},
		"e": {RequestCount: 20, SuccessRate: 0.89, AvgTtftMs: 1},
		"f": {RequestCount: 30, SuccessRate: 1, AvgTtftMs: 90},
	}
	options := routeStrategyOptions{minSamples: 20, minSuccess: 0.9, tieRatio: 0.1, priceWeight: 0.5, speedWeight: 0.5}
	for _, tc := range []struct {
		name, strategy string
		groups, want   []string
		tied           int
	}{
		{name: "manual", strategy: "manual", groups: []string{"e", "a", "b"}, want: []string{"e", "a", "b"}},
		{name: "legacy", groups: []string{"a", "b"}, want: []string{"a", "b"}},
		{name: "stable price", strategy: "price", groups: []string{"a", "c", "b", "f"}, want: []string{"c", "b", "f", "a"}},
		{name: "speed reliability and tie", strategy: "speed", groups: []string{"a", "c", "b", "e", "d", "f"}, want: []string{"a", "b", "f", "c", "e", "d"}, tied: 2},
		{name: "balanced price and speed", strategy: "balanced", groups: []string{"a", "c", "b", "e"}, want: []string{"c", "b", "e", "a"}, tied: 2},
		{name: "no reliable sample", strategy: "speed", groups: []string{"d", "c", "e"}, want: []string{"c", "d", "e"}},
		{name: "one", strategy: "speed", groups: []string{"e"}, want: []string{"e"}},
		{name: "empty", strategy: "balanced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			random := rand.New(rand.NewPCG(1, 2))
			var tied int
			got, _ := orderSupplierGroups(tc.strategy, "model", "user", tc.groups,
				func(user, group, model string) float64 {
					assert.Equal(t, "user", user)
					assert.Equal(t, "model", model)
					return prices[group]
				}, func(model, group string) (supplierstats.Stats, bool) {
					assert.Equal(t, "model", model)
					metric, ok := metrics[group]
					return metric, ok
				}, options, func(n int, swap func(int, int)) {
					tied = n
					random.Shuffle(n, swap)
				})
			assert.Equal(t, tc.tied, tied)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSupplierRoutingOrderSurvivesRetries(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "supplier-retry"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()
	common.RetryTimes = 4

	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenRouteStrategy, "speed")
	latencies := map[string]int64{"default": 100, "vip": 300}
	rank := func(strategy, modelName, userGroup string, groups []string) []string {
		ordered, _ := orderSupplierGroups(strategy, modelName, userGroup, groups,
			func(_, _, _ string) float64 { return 1 },
			func(_, group string) (supplierstats.Stats, bool) {
				return supplierstats.Stats{RequestCount: 20, SuccessRate: 1, AvgTtftMs: latencies[group]}, true
			}, routeStrategyOptions{minSamples: 20, minSuccess: 0.9, tieRatio: 0.1}, rand.Shuffle)
		return ordered
	}
	require.Equal(t, []string{"default", "vip"}, requestSupplierGroupOrder(ctx, modelName, rank).allowed)

	param := &RetryParam{Ctx: ctx, TokenGroup: "auto", ModelName: modelName}
	for attempt := range 4 {
		if attempt == 1 {
			latencies["default"], latencies["vip"] = 300, 100
			assert.Equal(t, []string{"vip", "default"}, rank("speed", modelName, "default", []string{"default", "vip"}))
		}
		channel, group, err := CacheGetRandomSatisfiedChannel(param)
		require.NoError(t, err)
		require.NotNil(t, channel)
		assert.Equal(t, "default", group)
		assert.Equal(t, []string{"default", "vip"}, requestSupplierGroupOrder(ctx, modelName, rank).allowed)
		param.IncreaseRetry()
	}
}

func TestSupplierRoutingCrossGroupRetrySkipsDisabledSupplier(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "supplier-cross-group"
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("3"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP","spare":"Spare"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2,"spare":3}`))
	for i, group := range []string{"default", "vip", "spare"} {
		createChannelSelectAutoGroupsChannel(t, db, 2121+i, group, modelName)
	}
	model.InitChannelCache()
	common.RetryTimes = 1

	ctx := newRequestAutoGroupsContext()
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"default", "vip", "spare"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)
	common.SetContextKey(ctx, constant.ContextKeyUserSetting, dto.UserSetting{DisabledSuppliers: map[string][]string{modelName: {"vip"}}})

	param := &RetryParam{Ctx: ctx, TokenGroup: "auto", ModelName: modelName}
	for _, want := range []int{2121, 2121, 2123} {
		channel, _, err := CacheGetRandomSatisfiedChannel(param)
		require.NoError(t, err)
		require.NotNil(t, channel)
		assert.Equal(t, want, channel.Id)
		param.IncreaseRetry()
	}
}

func TestSupplierRoutingPreferencesAndAffinity(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "supplier-affinity"
	createChannelSelectAutoGroupsChannel(t, db, 2111, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2112, "default", modelName)
	model.InitChannelCache()

	setting := operation_setting.GetChannelAffinitySetting()
	saved := *setting
	t.Cleanup(func() { *setting = saved })
	rule := operation_setting.ChannelAffinityRule{
		Name: "supplier-affinity-rule", ModelRegex: []string{"^supplier-affinity$"},
		KeySources:      []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Affinity-Key"}},
		IncludeRuleName: true,
		SessionMode:     "strict",
	}
	setting.Enabled = true
	setting.KeepOnChannelDisabled = true
	setting.Rules = []operation_setting.ChannelAffinityRule{rule}

	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("supplier_test_query_count", func(*gorm.DB) { queries++ }))
	for _, tc := range []struct {
		name     string
		disabled []string
		want     int
	}{
		{name: "closed affinity supplier", disabled: []string{"vip"}, want: 2112},
		{name: "all disabled", disabled: []string{"default", "vip"}},
		{name: "reopened affinity supplier", want: 2111},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := buildChannelAffinityCacheKeySuffix(rule, modelName, "auto", tc.name)
			cache := getChannelAffinityCache()
			require.NoError(t, cache.SetWithTTL(key, 2111, time.Minute))
			t.Cleanup(func() { _, _ = cache.DeleteMany([]string{key}) })
			ctx := newRequestAutoGroupsContext()
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			ctx.Request.Header.Set("X-Affinity-Key", tc.name)
			common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
			common.SetContextKey(ctx, constant.ContextKeyTokenRouteStrategy, "price")
			common.SetContextKey(ctx, constant.ContextKeyUserSetting, dto.UserSetting{DisabledSuppliers: map[string][]string{modelName: tc.disabled}})
			channel, _, err := SelectChannelForRequest(ctx, modelName, &RetryParam{Ctx: ctx, TokenGroup: "auto", ModelName: modelName})
			if tc.want == 0 {
				require.NotNil(t, err)
				assert.Equal(t, http.StatusForbidden, err.StatusCode)
				require.NoError(t, i18n.Init())
				assert.Contains(t, i18n.Translate(i18n.LangEn, err.MessageID), "Model Marketplace")
				assert.Contains(t, i18n.Translate(i18n.LangZhCN, err.MessageID), "模型广场")
				assert.Contains(t, i18n.Translate(i18n.LangZhTW, err.MessageID), "模型廣場")
				return
			}
			require.Nil(t, err)
			require.NotNil(t, channel)
			assert.Equal(t, tc.want, channel.Id)
			assert.Equal(t, tc.want == 2111, ShouldSkipRetryAfterChannelAffinityFailure(ctx))
			if len(tc.disabled) != 0 {
				savedID, found, err := cache.Get(key)
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, 2111, savedID)
			}
		})
	}
	assert.Zero(t, queries)
}
