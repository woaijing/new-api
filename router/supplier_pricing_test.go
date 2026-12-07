/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestSupplierPricingPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	require.NotEmpty(t, schema)
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s", version, schema)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Supplier{}, &model.User{}, &model.UserSession{},
		&model.UserAccessToken{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.Channel{}, &model.Ability{},
		&model.SystemTask{}, &model.AuditLog{}, &model.Model{}, &model.Vendor{}))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldBatch, oldLogEnabled := common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
	savedConfig := config.GlobalConfig.ExportAllConfigs()
	oldRatios, oldPrices := ratio_setting.ModelRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldGroups := ratio_setting.GroupRatio2JSONString()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false, false
	t.Cleanup(func() {
		model.InvalidatePricingCache()
		require.NoError(t, config.GlobalConfig.LoadFromDB(savedConfig))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.OptionMap = oldOptions
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = oldRedis, oldBatch, oldLogEnabled
	})
	require.NoError(t, authz.Init(db))

	const groupA, groupB = "t29-a", "t29-b"
	const tokenModel, callModel, exprModel = "t29-token", "t29-call", "t29-expr"
	const alias = "t29-token@temperature:0.2"
	const ratiosKey = ratio_setting.GroupModelRatioOption
	keys := []string{ratiosKey, model.SupplierOnboardingOption, "GroupRatio"}
	var previous []model.Option
	require.NoError(t, db.Where("key IN ?", keys).Find(&previous).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("key IN ?", keys).Delete(&model.Option{}).Error)
		if len(previous) > 0 {
			assert.NoError(t, db.Create(&previous).Error)
		}
	})
	options := []model.Option{
		{Key: ratiosKey, Value: `{"t29-b":{"t29-other":0.5}}`},
		{Key: model.SupplierOnboardingOption, Value: `{}`},
		{Key: "GroupRatio", Value: `{"default":1,"t29-a":1.25,"t29-b":1}`},
	}
	require.NoError(t, db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&options).Error)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"t29-token":2,"t29-other":1,"t29-disabled":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t29-call":0.0001}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"t29-expr":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"t29-expr":"tier(\"base\",p * 4)"}`,
	}))
	require.NoError(t, model.LoadOptionsFromDatabase())

	const balance = 100_000
	createUser := func(role int) (model.User, string) {
		user := model.User{Username: "t29-" + common.GetUUID()[:12], AffCode: common.GetUUID()[:8],
			Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, Quota: balance}
		require.NoError(t, db.Create(&user).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.UserSession{}).Error)
			assert.NoError(t, db.Where("user_id = ?", user.Id).Delete(&model.AuditLog{}).Error)
			assert.NoError(t, db.Unscoped().Delete(&user).Error)
		})
		session, err := service.CreateLoginSession(user.Id, "password", "192.0.2.29", "t29-test")
		require.NoError(t, err)
		return user, session.AccessToken
	}
	aUser, aToken := createUser(common.RoleCommonUser)
	bUser, bToken := createUser(common.RoleCommonUser)
	admin, adminToken := createUser(common.RoleRootUser)
	_, customerToken := createUser(common.RoleCommonUser)
	minimum, maximum := 0.2, 1.5
	a := model.Supplier{UserID: aUser.Id, GroupName: new(groupA), Status: model.SupplierActive}
	b := model.Supplier{UserID: bUser.Id, GroupName: new(groupB), Status: model.SupplierActive, RatioMin: &minimum, RatioMax: &maximum}
	require.NoError(t, db.Create(&a).Error)
	require.NoError(t, db.Create(&b).Error)
	t.Cleanup(func() { assert.NoError(t, db.Delete(&model.Supplier{}, []int{a.ID, b.ID}).Error) })

	// Existing option values survive adding the new table and running migration again.
	require.NoError(t, db.AutoMigrate(&model.SupplierPriceChange{}))
	t.Cleanup(func() {
		assert.NoError(t, db.Where("supplier_id IN ?", []int{a.ID, b.ID}).Delete(&model.SupplierPriceChange{}).Error)
	})

	addChannel := func(group string, status int, names ...string) model.Channel {
		channel := model.Channel{Name: "t29-price", Key: "unused", Status: status, Group: group, Models: strings.Join(names, ",")}
		require.NoError(t, db.Create(&channel).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
			assert.NoError(t, db.Delete(&channel).Error)
		})
		for _, name := range names {
			require.NoError(t, db.Create(&model.Ability{Group: group, Model: name, ChannelId: channel.Id, Enabled: true}).Error)
		}
		return channel
	}
	channel := addChannel(groupA, common.ChannelStatusEnabled, tokenModel, callModel, exprModel, alias, "t29-unpriced")
	addChannel(groupA, common.ChannelStatusManuallyDisabled, "t29-disabled")
	addChannel(groupB, common.ChannelStatusEnabled, "t29-other")
	model.InvalidatePricingCache()

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	const pricing = "/api/supplier/pricing"
	const adminHistory = "/api/admin/suppliers/pricing/history"
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.29:4321"
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		return response
	}
	check := func(method, path, token, body string, status int) *httptest.ResponseRecorder {
		response := request(method, path, token, body)
		require.Equal(t, status, response.Code, "%s %s: %s", method, path, response.Body.String())
		return response
	}
	ratios := func() string {
		var entry model.Option
		require.NoError(t, db.Where(map[string]any{"key": ratiosKey}).Take(&entry).Error)
		return entry.Value
	}
	initial := ratios()
	// Probe the same row from another connection while the writer is still
	// resolving models, before an UPDATE could acquire the lock itself.
	probedLock := false
	require.NoError(t, model.UpdateSupplierModelRatios(b.ID, bUser.Id, "",
		map[string]*float64{"t29-other": new(0.5)}, func(name string) (string, bool) {
			probedLock = true
			var option model.Option
			err := db.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
				Where(&model.Option{Key: ratiosKey}).Take(&option).Error
			var pgErr *pgconn.PgError
			if assert.ErrorAs(t, err, &pgErr) {
				assert.Equal(t, "55P03", pgErr.Code)
			}
			return name, true
		}))
	require.True(t, probedLock)
	check(http.MethodPut, "/api/option/", adminToken,
		`{"key":"group_ratio_setting.group_model_ratio","value":"{}"}`, http.StatusConflict)

	// Changing the site defaults changes the inherited limit without
	// narrowing a supplier's explicit override.
	onboarding := db.Model(&model.Option{}).Where(&model.Option{Key: model.SupplierOnboardingOption})
	require.NoError(t, onboarding.Update("value", `{"ratio_min":0.6,"ratio_max":1}`).Error)
	for _, ratio := range []string{"0.5", "1.1"} {
		check(http.MethodPut, pricing, aToken, `{"ratios":{"t29-token":`+ratio+`}}`, http.StatusBadRequest)
	}
	// The current 0.5 is outside the new defaults but valid for supplier B.
	check(http.MethodPut, pricing, bToken, `{"ratios":{"t29-other":0.5}}`, http.StatusOK)
	require.NoError(t, onboarding.Update("value", "{}").Error)
	require.JSONEq(t, initial, ratios())
	check(http.MethodGet, pricing, "", "", http.StatusUnauthorized)
	check(http.MethodPut, pricing, customerToken, `{"ratios":{"t29-token":1}}`, http.StatusForbidden)
	for _, tc := range []struct{ token, body, model, reason string }{
		{aToken, `{"ratios":{"t29-call":1.5,"t29-token":0.0009}}`, tokenModel, "ratio_out_of_bounds"},
		{aToken, `{"ratios":{"t29-token":3.1}}`, tokenModel, "ratio_out_of_bounds"},
		{bToken, `{"ratios":{"t29-other":0.1}}`, "t29-other", "ratio_out_of_bounds"},
		{bToken, `{"ratios":{"t29-other":2}}`, "t29-other", "ratio_out_of_bounds"},
		{aToken, `{"ratios":{"t29-other":1}}`, "t29-other", "model_not_available"},
		{aToken, `{"ratios":{"t29-disabled":1}}`, "t29-disabled", "model_not_available"},
		{aToken, `{"ratios":{"t29-token":1,"t29-token@temperature:0.2":2}}`, alias, "duplicate_billing_model"},
	} {
		response := check(http.MethodPut, pricing, tc.token, tc.body, http.StatusBadRequest)
		var payload map[string]any
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
		assert.Equal(t, tc.model, payload["model"])
		assert.Equal(t, tc.reason, payload["reason"])
	}
	check(http.MethodPut, pricing, aToken, `{"group_name":"t29-b","ratios":{"t29-other":1}}`, http.StatusBadRequest)
	check(http.MethodPut, pricing, aToken, `{"group_name":"t29-b","ratios":{"t29-token":1}}`, http.StatusBadRequest)
	assert.JSONEq(t, initial, ratios())

	quote := check(http.MethodGet, pricing, aToken, "", http.StatusOK)
	var response struct {
		Data []struct {
			Name      string  `json:"model_name"`
			Ratio     float64 `json:"current_ratio"`
			UserPrice struct {
				Base  model.Pricing `json:"base"`
				Ratio float64       `json:"ratio"`
			} `json:"user_price"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quote.Body.Bytes(), &response))
	var names []string
	for _, row := range response.Data {
		names = append(names, row.Name)
		assert.Equal(t, 1.25, row.Ratio)
		assert.Equal(t, row.Ratio, row.UserPrice.Ratio)
		if row.Name == alias {
			assert.Equal(t, 2.0, row.UserPrice.Base.ModelRatio)
		}
	}
	assert.ElementsMatch(t, []string{tokenModel, alias, callModel, exprModel}, names)

	adminBody := func(value, expected string) string {
		payload, err := common.Marshal(map[string]string{"key": ratiosKey, "value": value, "expected_value": expected})
		require.NoError(t, err)
		return string(payload)
	}
	body := adminBody(`{"t29-a":{"t29-expr":2},"t29-b":{"t29-other":0.5}}`, initial)
	beforeWrites := ratio_setting.GetGroupRatioSetting().GroupModelRatio.Snapshot()
	start := make(chan struct{})
	var writers sync.WaitGroup
	for _, write := range []struct{ path, token, body string }{
		{pricing, aToken, `{"ratios":{"t29-token@temperature:0.2":3,"t29-call":2}}`},
		{pricing, bToken, `{"ratios":{"t29-other":1.5}}`},
		{"/api/option/", adminToken, body},
	} {
		writers.Go(func() {
			<-start
			result := request(http.MethodPut, write.path, write.token, write.body)
			assert.Equal(t, http.StatusOK, result.Code, result.Body.String())
		})
	}
	close(start)
	writers.Wait()
	concurrent := `{"t29-a":{"t29-token":3,"t29-call":2,"t29-expr":2},"t29-b":{"t29-other":1.5}}`
	require.JSONEq(t, concurrent, ratios())
	_, oldTokenOverride := beforeWrites.Get(groupA, tokenModel)
	_, oldFixedOverride := beforeWrites.Get(groupA, callModel)
	assert.False(t, oldTokenOverride)
	assert.False(t, oldFixedOverride)
	check(http.MethodPut, "/api/option/", adminToken,
		adminBody(`{"t29-a":{"t29-token":2},"t29-b":{"t29-other":0.5}}`, initial), http.StatusConflict)
	require.JSONEq(t, concurrent, ratios())
	require.NoError(t, db.AutoMigrate(&model.SupplierPriceChange{}))
	require.JSONEq(t, concurrent, ratios())

	charge := func(t *testing.T, name string, tokens, want int) {
		t.Helper()
		var before, after model.User
		require.NoError(t, db.First(&before, aUser.Id).Error)
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{OriginModelName: name, UsingGroup: groupA, UserGroup: "default",
			UserId: aUser.Id, StartTime: time.Now(), IsPlayground: true,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel.Id}}
		if tokens == 0 {
			price, err := helper.ModelPriceHelperPerCall(ctx, info)
			require.NoError(t, err)
			require.NoError(t, service.PostConsumeQuota(info, price.Quota, 0, false))
		} else {
			price, err := helper.ModelPriceHelper(ctx, info, tokens, &relaytypes.TokenCountMeta{})
			require.NoError(t, err)
			info.PriceData = price
			service.PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: tokens, TotalTokens: tokens}, nil)
		}
		require.NoError(t, db.First(&after, aUser.Id).Error)
		assert.Equal(t, want, before.Quota-after.Quota, "wallet debit for %s", name)
		t.Logf("model %s, tokens %d, settled quota %d", name, tokens, before.Quota-after.Quota)
	}
	published := ratio_setting.GetGroupRatioSetting().GroupModelRatio.Snapshot()
	for _, price := range []struct {
		group, model string
		ratio        float64
	}{
		{groupA, tokenModel, 3}, {groupA, callModel, 2},
		{groupA, exprModel, 2}, {groupB, "t29-other", 1.5},
	} {
		ratio, ok := published.Get(price.group, price.model)
		assert.True(t, ok, "%s/%s", price.group, price.model)
		assert.Equal(t, price.ratio, ratio)
	}
	charge(t, alias, 100, 600)
	charge(t, callModel, 100, 100)
	charge(t, exprModel, 100, 400)
	check(http.MethodPut, pricing, aToken, `{"ratios":{"t29-token":0.001,"t29-call":0.001,"t29-expr":0.001}}`, http.StatusOK)
	charge(t, tokenModel, 1, 1)
	charge(t, callModel, 1, 0)
	charge(t, exprModel, 1, 0)
	check(http.MethodPut, pricing, aToken, `{"ratios":{"t29-token":null}}`, http.StatusOK)
	charge(t, tokenModel, 2, 5)
	var groupOption model.Option
	require.NoError(t, db.Take(&groupOption, &model.Option{Key: "GroupRatio"}).Error)
	assert.JSONEq(t, `{"default":1,"t29-a":1.25,"t29-b":1}`, groupOption.Value)
	assert.JSONEq(t, `{"t29-a":{"t29-call":0.001,"t29-expr":0.001},"t29-b":{"t29-other":1.5}}`, ratios())
	// A large enough request distinguishes a surviving low multiplier
	// from fallback to the group multiplier despite integer rounding.
	charge(t, callModel, 100, 0)
	charge(t, exprModel, 100, 0)

	require.NoError(t, db.Model(&a).Update("status", model.SupplierSuspended).Error)
	// State can change after middleware authorizes a request.
	require.ErrorIs(t, model.UpdateSupplierModelRatios(a.ID, aUser.Id, "",
		map[string]*float64{exprModel: new(1.0)}, func(name string) (string, bool) {
			return name, true
		}), model.ErrSupplierForbidden)
	check(http.MethodPut, pricing, aToken, `{"ratios":{"t29-expr":1}}`, http.StatusForbidden)
	check(http.MethodGet, pricing, aToken, "", http.StatusOK)
	check(http.MethodGet, adminHistory, aToken, "", http.StatusForbidden)
	readHistory := func(path, token string) []model.SupplierPriceChange {
		body := check(http.MethodGet, path, token, "", http.StatusOK).Body
		var payload struct {
			Data struct {
				Items []model.SupplierPriceChange `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(body.Bytes(), &payload))
		return payload.Data.Items
	}
	aHistory := readHistory(pricing+"/history", aToken)
	require.Len(t, aHistory, 7)
	for _, row := range aHistory {
		assert.Equal(t, a.ID, row.SupplierID)
		assert.Equal(t, groupA, row.GroupName)
		assert.Equal(t, "192.0.2.29", row.IP)
		assert.False(t, row.CreatedAt.IsZero())
		if row.ActorType == "admin" {
			assert.Equal(t, admin.Id, row.ActorID)
			assert.Equal(t, exprModel, row.Model)
			assert.Nil(t, row.OldRatio)
			require.NotNil(t, row.NewRatio)
			assert.Equal(t, 2.0, *row.NewRatio)
		} else {
			assert.Equal(t, "supplier", row.ActorType)
			assert.Equal(t, aUser.Id, row.ActorID)
		}
	}
	assert.Equal(t, tokenModel, aHistory[0].Model)
	require.NotNil(t, aHistory[0].OldRatio)
	assert.Equal(t, 0.001, *aHistory[0].OldRatio)
	assert.Nil(t, aHistory[0].NewRatio)
	type priceChange struct {
		model, actor string
		old, next    *float64
	}
	changes := make([]priceChange, 0, len(aHistory))
	for _, row := range aHistory {
		changes = append(changes, priceChange{row.Model, row.ActorType, row.OldRatio, row.NewRatio})
	}
	assert.ElementsMatch(t, []priceChange{
		{tokenModel, "supplier", nil, new(3.0)},
		{callModel, "supplier", nil, new(2.0)},
		{exprModel, "admin", nil, new(2.0)},
		{tokenModel, "supplier", new(3.0), new(0.001)},
		{callModel, "supplier", new(2.0), new(0.001)},
		{exprModel, "supplier", new(2.0), new(0.001)},
		{tokenModel, "supplier", new(0.001), nil},
	}, changes)
	bHistory := readHistory(pricing+"/history", bToken)
	require.Len(t, bHistory, 1)
	assert.Equal(t, b.ID, bHistory[0].SupplierID)
	require.NotNil(t, bHistory[0].OldRatio)
	require.NotNil(t, bHistory[0].NewRatio)
	assert.Equal(t, 0.5, *bHistory[0].OldRatio)
	assert.Equal(t, 1.5, *bHistory[0].NewRatio)
	assert.Equal(t, a.ID, readHistory(adminHistory+"?page_size=1", adminToken)[0].SupplierID)
	var count int64
	require.NoError(t, db.Model(&model.SupplierPriceChange{}).Where("supplier_id IN ?", []int{a.ID, b.ID}).Count(&count).Error)
	assert.EqualValues(t, 8, count)

	require.NoError(t, db.Model(&a).Update("status", model.SupplierActive).Error)
	t.Run("display names update the keys used in wallet billing", func(t *testing.T) {
		const taskAlias = "t44-task@effort:high"
		const fallbackAlias = "t29-unpriced@effort:high"
		oldSelfUse := operation_setting.SelfUseModeEnabled
		operation_setting.SelfUseModeEnabled = true
		t.Cleanup(func() { operation_setting.SelfUseModeEnabled = oldSelfUse })
		_, err := jsplugin.DefaultRegistry.Register(`
export const meta = {
  apiVersion: 1, key: "t44-pricing", name: "Pricing Test", version: "1.0.0",
  author: {name: "Test"}, models: ["t44-task@effort:high"], fetchMode: "per_task",
  usageSchema: { jobs: {type: "number", unit: "count",
    description: {en: "Task unit price", zh: "任务单价"}} }
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister("t44-pricing") })
		taskChannel := addChannel(groupA, common.ChannelStatusEnabled, taskAlias)
		taskChannel.SetSetting(dto.ChannelSettings{TaskPluginKey: "t44-pricing"})
		require.NoError(t, db.Model(&taskChannel).Updates(map[string]any{
			"type": constant.ChannelTypeTaskPlugin, "setting": taskChannel.Setting,
		}).Error)
		addChannel(groupA, common.ChannelStatusEnabled, fallbackAlias)
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t29-call":0.0001,"t44-task":0.001,"t44-task@effort:high":0.0002}`))
		model.InvalidatePricingCache()

		for _, tc := range []struct {
			name, billingName     string
			tokens, before, after int
		}{
			{fallbackAlias, "t29-unpriced", 8, 375, 600},
			{taskAlias, taskAlias, 0, 125, 200},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var quotes struct {
					Data []struct {
						Name        string  `json:"model_name"`
						BillingName string  `json:"billing_model_name"`
						Ratio       float64 `json:"current_ratio"`
					} `json:"data"`
				}
				result := check(http.MethodGet, pricing, aToken, "", http.StatusOK)
				require.NoError(t, common.Unmarshal(result.Body.Bytes(), &quotes))
				found := false
				for _, row := range quotes.Data {
					if row.Name == tc.name {
						found = true
						assert.Equal(t, tc.billingName, row.BillingName)
						assert.Equal(t, 1.25, row.Ratio)
					}
				}
				require.True(t, found, result.Body.String())
				charge(t, tc.name, tc.tokens, tc.before)
				check(http.MethodPut, pricing, aToken, `{"ratios":{"`+tc.name+`":2}}`, http.StatusOK)
				charge(t, tc.name, tc.tokens, tc.after)
			})
		}
		assert.JSONEq(t, `{"t29-a":{"t29-call":0.001,"t29-expr":0.001,"t29-unpriced":2,"t44-task@effort:high":2},"t29-b":{"t29-other":1.5}}`, ratios())
	})

}
