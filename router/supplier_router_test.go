package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting"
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
	require.Equal(t, "t27", schema)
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
	_, outsider := createUser("u", common.RoleCommonUser)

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
	require.Equal(t, "t28", schema)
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
	var probes atomic.Int32
	var mode atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+secret) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/models" {
			fmt.Fprintf(w, `{"data":[{"id":"model-a"},{"id":%q}]}`, secret)
			return
		}
		if r.URL.Path == "/v1/embeddings" {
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
			default:
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption,
		`{"max_channels":1,"allow_http":true,"exempt_hosts":["127.0.0.1"]}`))
	require.NoError(t, service.ValidateSupplierUpstream(t.Context(), upstream.URL))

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
	_, tokenB := createSupplier("sb")
	_, root := createUser("sr", common.RoleRootUser)
	house := model.Channel{Name: "house-" + stamp, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusManuallyDisabled, Key: "house-key", Models: "model-a"}
	require.NoError(t, db.Create(&house).Error)
	t.Cleanup(func() { assert.NoError(t, db.Delete(&house).Error) })

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	request := func(method, path, token, body string, code int) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, code, w.Code, "%s %s %s", method, path, w.Body.String())
		assert.NotContains(t, w.Body.String(), secret)
		return w.Body.String()
	}
	const path = "/api/supplier/channels"
	input := fmt.Sprintf(`{"name":"A Channel","type":1,"base_url":%q,"key":%q,"models":"model-a,embedding-model","weight":4}`, upstream.URL, secret)
	request("POST", path, tokenA, `{"id":123}`, 400)
	request("POST", path, tokenA, `{"setting":{"proxy":"http://localhost"}}`, 400)
	var result struct{ Data model.Channel }
	created := request("POST", path, tokenA, input, 200)
	assert.NotContains(t, created, `"key"`)
	require.NoError(t, common.UnmarshalJsonStr(created, &result))
	id := result.Data.Id
	require.Positive(t, id)
	require.Equal(t, common.ChannelStatusManuallyDisabled, result.Data.Status)
	item := fmt.Sprintf("%s/%d", path, id)
	admin := fmt.Sprintf("/api/channel/%d", id)
	request("GET", fmt.Sprintf("%s/%d", path, house.Id), tokenA, "", 404)
	request("GET", item, tokenB, "", 404)
	request("PUT", item, tokenB, `{"name":"stolen"}`, 404)
	request("DELETE", item, tokenB, "", 404)
	request("POST", item+"/test", tokenB, "", 404)
	request("POST", item+"/enable", tokenB, "", 404)
	request("GET", item+"/models", tokenB, "", 404)
	assert.NotContains(t, request("GET", path, tokenB, "", 200), "A Channel")
	assert.Contains(t, request("GET", path, tokenA, "", 200), "A Channel")
	request("POST", path, tokenA, input, 409)
	request("PUT", item, tokenA, `{"id":123,"name":"forged"}`, 400)
	request("PUT", item, tokenA, `{"supplier_id":123,"group":"house"}`, 400)
	assert.Contains(t, request("GET", item+"/models", tokenA, "", 200), "model-a")

	mode.Store(1)
	assert.Contains(t, request("POST", item+"/enable", tokenA, "", 502), "upstream HTTP 401")
	mode.Store(2)
	request("POST", item+"/enable", tokenA, "", 502)
	mode.Store(0)
	require.Equal(t, int32(2), probes.Load())
	request("POST", item+"/test", tokenA, "", 200)
	assert.Contains(t, request("POST", item+"/enable", tokenA, "", 200), `"status":1`)
	require.Equal(t, int32(4), probes.Load())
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
	request("POST", admin+"/status", root, `{"status":2}`, 200)
	request("POST", item+"/enable", tokenA, "", 409)
	assert.Contains(t, request("GET", item, tokenA, "", 200), `"supplier_admin_disabled":true`)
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

	require.NoError(t, model.UpdateOption(model.SupplierChannelPolicyOption, `{"writes_per_minute":1}`))
	// Seed the next window explicitly so assertions are independent of the wall clock.
	futureMinute := time.Now().Add(time.Minute).Unix() / 60
	require.NoError(t, db.Model(&model.Supplier{}).Where("user_id IN (?)", db.Model(&model.User{}).
		Select("id").Where("username IN ?", []string{"sa" + stamp, "sb" + stamp})).
		UpdateColumns(map[string]any{"channel_write_minute": futureMinute, "channel_write_count": 1}).Error)
	request("POST", path, tokenA, input, 429)
	request("POST", path, tokenB, `{}`, 429)
}
