package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestProcessChannelErrorUsesSnapshotWithoutLeakingChannelMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousErrorLogEnabled := constant.ErrorLogEnabled

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Log{}))
	model.DB, model.LOG_DB = database, database
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		constant.ErrorLogEnabled = previousErrorLogEnabled
		require.NoError(t, sqlDB.Close())
	})

	startRelayLogWriterForTest(t)
	require.NoError(t, database.Create(&model.User{Id: 7, Username: "log-owner", Group: "default"}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("username", "log-owner")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 11)
	ctx.Set("original_model", "gpt-test")
	ctx.Set("group", "default")
	ctx.Set("channel_id", 202)
	ctx.Set("channel_name", "mutable-context-channel")
	ctx.Set("channel_type", 9)
	ctx.Set("use_channel", []string{"101"})
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))

	channelSnapshot := types.ChannelError{
		ChannelId:   101,
		ChannelType: 1,
		ChannelName: "snapshot-channel",
		AutoBan:     false,
	}
	apiErr := types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	processChannelError(ctx, channelSnapshot, apiErr, nil)

	flushRelayLogsForTest(t)
	var stored model.Log
	require.NoError(t, database.First(&stored).Error)
	assert.Equal(t, channelSnapshot.ChannelId, stored.ChannelId)
	storedOther, err := common.StrToMap(stored.Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), storedOther["status_code"])
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, storedOther, key)
	}
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"101"}, adminInfo["use_channel"])

	logs, total, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, logs, 1)
	assert.Equal(t, channelSnapshot.ChannelId, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	userOther, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userOther, "admin_info")
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, userOther, key)
	}
}

// These fixtures use a single worker to preserve order in assertions that
// examine successive events from one request.
func startRelayLogWriterForTest(t *testing.T) {
	t.Helper()
	t.Setenv("LOG_WRITER_BATCH_ENABLED", "true")
	t.Setenv("LOG_WRITER_WORKERS", "1")
	t.Setenv("LOG_WRITER_FLUSH_MS", "1")
	t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
	model.StartLogWriter()
	t.Cleanup(model.StopLogWriter)
}

func flushRelayLogsForTest(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		return model.GetLogWriterStats().Queued == 0
	}, 3*time.Second, time.Millisecond)
	require.Zero(t, model.GetLogWriterStats().Spooled)
}

func TestRelaySupplierRetryRejectsInsufficientSubscription(t *testing.T) {
	testRelaySupplierRetryBilling(t, "", false)
}

func TestChannelTimeoutSupplierRetryBilling(t *testing.T) {
	t.Run("sufficient balance", func(t *testing.T) {
		testRelaySupplierRetryBilling(t, "headers", true)
	})
	t.Run("insufficient balance", func(t *testing.T) {
		testRelaySupplierRetryBilling(t, "headers", false)
	})
	t.Run("response body before client output", func(t *testing.T) {
		testRelaySupplierRetryBilling(t, "body", true)
	})
	t.Run("stream before client output", func(t *testing.T) {
		testRelaySupplierRetryBilling(t, "stream", true)
	})
}

func TestChannelAttemptTimeoutSettlesInterruptedStream(t *testing.T) {
	for _, mode := range []string{"ratio", "fixed", "expression"} {
		t.Run(mode, func(t *testing.T) {
			testRelaySupplierRetryBilling(t, mode, true)
		})
	}
}

func TestRelaySupplierAttemptMetrics(t *testing.T) {
	for _, tc := range []struct {
		name       string
		affordable bool
	}{
		{"timeout", true},
		{"rate-limit", true},
		{"canceled", true},
		{"insufficient", false},
		{"token-top-up", true},
		{"database-admission", true},
		{"no-backup", true},
		{"single", true},
		{"coze-poll", true},
		{"coze-detail", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testRelaySupplierRetryBilling(t, "metrics-"+tc.name, tc.affordable)
		})
	}
}

type relayAttemptTestTransport func(*http.Request) (*http.Response, error)

func (transport relayAttemptTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func testRelaySupplierRetryBilling(t *testing.T, timeout string, affordable bool) {
	t.Helper()

	if os.Getenv("TEST_POSTGRES_DSN") == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	t.Setenv("TEST_TASK_DB_DIALECT", string(common.DatabaseTypePostgreSQL))
	scenario, metricsTest := strings.CutPrefix(timeout, "metrics-")
	partial := timeout == "ratio" || timeout == "fixed" || timeout == "expression"
	streaming := partial || timeout == "stream"
	if streaming {
		oldStreamingTimeout := constant.StreamingTimeout
		constant.StreamingTimeout = 30
		t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })
	}
	tables := []any{&model.Log{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}}
	if metricsTest {
		tables = append(tables, &model.PerfMetric{})
	}
	db, dialect := openTaskDialectDatabase(t, tables...)
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMemory, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldErrors, oldConsume := constant.ErrorLogEnabled, common.LogConsumeEnabled
	oldRetries, oldMaster := common.RetryTimes, common.IsMasterNode
	oldMetrics := strconv.FormatBool(perf_metrics_setting.GetSetting().Enabled)
	oldGroups, oldRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
	oldMaxGroups := setting.GetMaxTokenAutoGroups()
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldModelRatios := ratio_setting.ModelRatio2JSONString()
	oldCompletion := ratio_setting.CompletionRatio2JSONString()
	oldRetryCodes := operation_setting.AutomaticRetryStatusCodesToString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetMainDatabaseType(oldMain)
		require.NoError(t, model.InitLogDB())
		model.LOG_DB = oldLogDB
		common.SetLogDatabaseType(oldLog)
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldMemory, oldBatch
		constant.ErrorLogEnabled, common.LogConsumeEnabled = oldErrors, oldConsume
		common.RetryTimes, common.IsMasterNode = oldRetries, oldMaster
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.enabled": oldMetrics}))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(strconv.Itoa(oldMaxGroups)))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModelRatios))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletion))
		require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(oldRetryCodes))
	})
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode = false
	model.DB = db
	common.SetMainDatabaseType(dialect)
	require.NoError(t, model.InitLogDB())
	var schema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	t.Logf("database schema: %s", schema)
	// Subscription refund opens a second transaction while holding the
	// pre-consume record lock on the first connection.
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.enabled": strconv.FormatBool(metricsTest)}))
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false, false
	constant.ErrorLogEnabled, common.LogConsumeEnabled = false, affordable && !metricsTest
	common.RetryTimes = 1
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"r17-a":"A","r17-b":"B","r17-c":"C"}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("3"))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"r17-a":1,"r17-b":3,"r17-c":4}`))
	modelName := "r17-chat"
	if metricsTest {
		modelName = "t22-" + scenario
	}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"`+modelName+`":0.01}`))
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("429"))
	require.NoError(t, i18n.Init())
	service.InitHttpClient()

	const balance = 100_000
	const initialReserve = 5_000
	if timeout == "ratio" || timeout == "expression" {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString("{}"))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"r17-chat":2}`))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"r17-chat":3}`))
	}
	if timeout == "expression" {
		withTieredBillingConfig(t, map[string]string{modelName: "tiered_expr"}, map[string]string{modelName: "p * 2 + c * 4"})
	}
	if timeout == "fixed" {
		// A tool call adds a settlement charge to the fixed base price. This
		// makes settling at the reservation observable in the fixed-price case.
		operation_setting.SetToolPriceForTest("r20_lookup", 1)
		t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("r20_lookup") })
	}
	user := model.User{Username: "r17-retry", AffCode: "r17-retry", Quota: balance, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "r17-retry-test-token", RemainQuota: balance, Status: common.TokenStatusEnabled}
	if scenario == "token-top-up" {
		// Cover the initial reservation, but leave too little for the backup.
		token.RemainQuota = initialReserve
	}
	require.NoError(t, db.Create(&token).Error)
	if scenario == "database-admission" {
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("r22:database_admission", func(update *gorm.DB) {
			if update.Statement.Table == db.NamingStrategy.TableName("Token") {
				_ = update.AddError(model.ErrRelayDatabaseBusy)
			}
		}))
	}
	plan := model.SubscriptionPlan{Title: "R17 subscription"}
	require.NoError(t, db.Create(&plan).Error)
	now := time.Now()
	subscriptionQuota := int64(10_000)
	if affordable {
		subscriptionQuota = 20_000
	}
	sub := model.UserSubscription{UserId: user.Id, PlanId: plan.Id, AmountTotal: subscriptionQuota, Status: "active", StartTime: now.Unix(), EndTime: now.Add(time.Hour).Unix()}
	require.NoError(t, db.Create(&sub).Error)

	var hits [3]atomic.Int32
	var firstReservation, secondReservation atomic.Int64
	firstReservation.Store(-1)
	channels := make([]model.Channel, 3)
	groups := []string{"r17-a", "r17-b", "r17-c"}
	for i, group := range groups {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits[i].Add(1)
			if i == 0 {
				var stored model.UserSubscription
				if assert.NoError(t, db.First(&stored, sub.Id).Error) {
					firstReservation.Store(stored.AmountUsed)
				}
				if timeout != "" {
					_, _ = io.Copy(io.Discard, r.Body)
					if timeout == "body" {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusOK)
						w.(http.Flusher).Flush()
					}
					if streaming {
						w.Header().Set("Content-Type", "text/event-stream")
						w.WriteHeader(http.StatusOK)
						if partial {
							_, _ = io.WriteString(w, `data: {"id":"partial","model":"r17-chat","choices":[{"delta":{"content":"partial output"}}]}`+"\n\n")
							if timeout == "fixed" {
								_, _ = io.WriteString(w, `data: {"id":"partial","model":"r17-chat","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"r20_lookup","arguments":"{}"}}]}}]}`+"\n\n")
							}
							_, _ = io.WriteString(w, `data: {"id":"partial","model":"r17-chat","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`+"\n\n")
						}
						w.(http.Flusher).Flush()
					}
					<-r.Context().Done()
					return
				}
			}
			if i == 1 && affordable {
				var stored model.UserSubscription
				if assert.NoError(t, db.First(&stored, sub.Id).Error) {
					secondReservation.Store(stored.AmountUsed)
				}
				if streaming {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, `data: {"id":"retry","model":"r17-chat","choices":[{"delta":{"content":"settled"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`+"\n\ndata: [DONE]\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"retry","object":"chat.completion","model":"r17-chat","choices":[{"message":{"role":"assistant","content":"settled"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"rate limited","type":"rate_limit_error"}}`)
		}))
		t.Cleanup(upstream.Close)
		baseURL := upstream.URL
		channels[i] = model.Channel{Name: group, Group: group, Models: modelName, BaseURL: &baseURL, Key: "test-key", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, AutoBan: common.GetPointer(0)}
		if i == 0 {
			switch timeout {
			case "metrics-coze-poll", "metrics-coze-detail":
				channels[i].Type = constant.ChannelTypeCoze
				channels[i].SetSetting(dto.ChannelSettings{AttemptTimeout: 3})
			case "metrics-timeout":
				channels[i].SetSetting(dto.ChannelSettings{AttemptTimeout: 2})
			case "headers":
				channels[i].SetSetting(dto.ChannelSettings{ResponseHeaderTimeout: 1})
			case "body", "stream", "ratio", "fixed", "expression":
				channels[i].SetSetting(dto.ChannelSettings{AttemptTimeout: 1})
			}
		}
		require.NoError(t, db.Create(&channels[i]).Error)
		require.NoError(t, channels[i].AddAbilities(db))
	}

	// Refund runs asynchronously. Observe its last SQL update before reading
	// the balances or tearing down the fixture.
	refunded := make(chan error, 1)
	require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("r17:token_refund", func(update *gorm.DB) {
		if update.Statement.Table == db.NamingStrategy.TableName("Token") {
			if remaining, ok := update.Statement.Dest.(map[string]any); ok {
				if expr, ok := remaining["remain_quota"].(clause.Expr); ok && expr.SQL == "remain_quota + ?" {
					select {
					case refunded <- update.Error:
					default:
					}
				}
			}
		}
	}))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestBody := `{"model":"` + modelName + `","user":"test-user","messages":[{"role":"user","content":"hello"}]}`
	if streaming {
		requestBody = `{"model":"r17-chat","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"hello"}]}`
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(requestBody))
	language, timeoutMessage := "en", "Upstream request timed out"
	switch timeout {
	case "fixed":
		language, timeoutMessage = "zh-CN", "上游请求超时"
	case "expression":
		language, timeoutMessage = "zh-TW", "上游請求逾時"
	}
	c.Request.Header.Set("Accept-Language", language)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, common.RequestIdKey, "r17-subscription-retry")
	common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
	common.SetContextKey(c, constant.ContextKeyUserGroup, groups[0])
	common.SetContextKey(c, constant.ContextKeyUsingGroup, groups[0])
	common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
	common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "auto")
	common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, groups)
	common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "subscription_only"})
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channels[0], modelName))

	if metricsTest {
		// Keep long-lived janitors and pooled pgx timers out of the virtual clock.
		require.NoError(t, model.PurgeSubscriptionPlanCache())
		sqlDB.SetMaxIdleConns(0)
		var metricsAt time.Time
		var polls []time.Duration
		client := service.GetHttpClient()
		transport := client.Transport
		t.Cleanup(func() { client.Transport = transport })
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			metricsAt = time.Now()
			common.SetContextKey(c, constant.ContextKeyRequestStartTime, metricsAt.Add(-10*time.Second))
			client.Transport = relayAttemptTestTransport(func(req *http.Request) (*http.Response, error) {
				if err := req.Context().Err(); err != nil {
					return nil, err
				}
				response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}}
				body := `{"id":"test","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"settled"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
				if strings.HasPrefix(req.URL.String(), *channels[0].BaseURL+"/") {
					switch req.URL.Path {
					case "/v3/chat":
						hits[0].Add(1)
						// Start the next selection at the backup group once this provider fails.
						common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, 1)
						body = `{"code":0,"data":{"conversation_id":"conversation","id":"chat"}}`
					case "/v3/chat/retrieve":
						polls = append(polls, time.Since(metricsAt))
						if len(polls) > 3 {
							return nil, errors.New("Coze polled at or after the attempt deadline")
						}
						body = `{"code":0,"data":{"status":"in_progress"}}`
						if scenario == "coze-detail" {
							time.Sleep(2 * time.Second)
							body = `{"code":0,"data":{"status":"completed"}}`
						}
					case "/v3/chat/message/list":
						reader, writer := io.Pipe()
						go func() {
							<-req.Context().Done()
							_ = writer.CloseWithError(req.Context().Err())
						}()
						response.Body = reader
						return response, nil
					default:
						hits[0].Add(1)
						common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, 1)
						switch scenario {
						case "timeout":
							<-req.Context().Done()
							return nil, req.Context().Err()
						case "canceled":
							cancel()
							return nil, context.Canceled
						case "rate-limit", "insufficient", "token-top-up", "no-backup":
							if scenario == "no-backup" {
								common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, len(groups))
							}
							time.Sleep(2 * time.Second)
							response.StatusCode = http.StatusTooManyRequests
							body = `{"error":{"message":"rate limited","type":"rate_limit_error"}}`
						}
					}
				} else {
					hits[1].Add(1)
				}
				response.Body = io.NopCloser(strings.NewReader(body))
				return response, nil
			})
			Relay(c, types.RelayFormatOpenAI)
		})
		if !affordable || scenario == "canceled" || scenario == "token-top-up" || scenario == "no-backup" {
			select {
			case err := <-refunded:
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("billing refund did not finish")
			}
		}
		summaries, err := perfmetrics.QuerySupplierSummaries(t.Context(), metricsAt.Add(-time.Hour).Unix(), metricsAt.Add(time.Hour).Unix())
		require.NoError(t, err)
		primary := summaries[perfmetrics.SupplierKey{Model: modelName, Group: groups[0]}]
		backup := summaries[perfmetrics.SupplierKey{Model: modelName, Group: groups[1]}]
		if scenario != "database-admission" {
			assert.EqualValues(t, 1, hits[0].Load())
		}
		switch scenario {
		case "single":
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			assert.Equal(t, perfmetrics.SupplierSummary{RequestCount: 1, SuccessRate: 1, AvgLatencyMs: 10_000, AvgTps: 0.1, CacheHitRate: new(0.0)}, primary)
			assert.Zero(t, backup)
		case "canceled":
			assert.Zero(t, primary)
			assert.Zero(t, backup)
		case "database-admission":
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
			assert.Zero(t, primary)
			assert.Zero(t, backup)
			assert.Zero(t, hits[0].Load())
			assert.Zero(t, hits[1].Load())
		case "insufficient", "token-top-up", "no-backup":
			status, code := http.StatusForbidden, types.ErrorCodeInsufficientUserQuota
			switch scenario {
			case "token-top-up":
				code = types.ErrorCodePreConsumeTokenQuotaFailed
			case "no-backup":
				status, code = http.StatusInternalServerError, types.ErrorCodeGetChannelFailed
			}
			require.Equal(t, status, recorder.Code, recorder.Body.String())
			var response struct {
				Error types.OpenAIError `json:"error"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, string(code), response.Error.Code)
			assert.Equal(t, perfmetrics.SupplierSummary{RequestCount: 1, AvgLatencyMs: 2_000}, primary)
			assert.Zero(t, backup)
			assert.Zero(t, hits[1].Load())
		default:
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			assert.EqualValues(t, 1, hits[1].Load())
			assert.Equal(t, perfmetrics.SupplierSummary{RequestCount: 1, SuccessRate: 1, CacheHitRate: new(0.0)}, backup)
			elapsed := int64(2_000)
			switch scenario {
			case "coze-poll":
				assert.Equal(t, []time.Duration{0, time.Second, 2 * time.Second}, polls)
				elapsed = 3_000
			case "coze-detail":
				assert.Equal(t, []time.Duration{0}, polls)
				elapsed = 3_000
			}
			assert.Equal(t, perfmetrics.SupplierSummary{RequestCount: 1, AvgLatencyMs: elapsed}, primary)
		}
		return
	}

	Relay(c, types.RelayFormatOpenAI)

	if partial {
		charge := map[string]int{"ratio": 140, "fixed": 5500, "expression": 50}[timeout]
		require.GreaterOrEqual(t, firstReservation.Load(), int64(0))
		require.NotEqualValues(t, charge, firstReservation.Load(), "settlement must differ from the reservation")
		if timeout == "fixed" {
			assert.EqualValues(t, initialReserve, firstReservation.Load())
		}
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "partial output")
		assert.Contains(t, recorder.Body.String(), timeoutMessage)
		assert.Contains(t, recorder.Body.String(), string(types.ErrorCodeChannelTimeout))
		assert.EqualValues(t, 1, hits[0].Load())
		assert.Zero(t, hits[1].Load())
		assert.Zero(t, hits[2].Load())
		require.NoError(t, db.First(&sub, sub.Id).Error)
		assert.EqualValues(t, charge, sub.AmountUsed)
		require.NoError(t, db.First(&token, token.Id).Error)
		assert.Equal(t, balance-charge, token.RemainQuota)
		var logs []model.Log
		require.NoError(t, db.Where("type = ? AND token_id = ?", model.LogTypeConsume, token.Id).Find(&logs).Error)
		require.Len(t, logs, 1)
		assert.Equal(t, charge, logs[0].Quota)
		assert.Equal(t, channels[0].Id, logs[0].ChannelId)
		assert.Equal(t, groups[0], logs[0].Group)
		assert.Equal(t, 10, logs[0].PromptTokens)
		assert.Equal(t, 20, logs[0].CompletionTokens)
		var other struct {
			StreamStatus struct {
				EndReason string `json:"end_reason"`
				EndError  string `json:"end_error"`
			} `json:"stream_status"`
		}
		require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
		assert.Equal(t, "timeout", other.StreamStatus.EndReason)
		assert.Equal(t, timeoutMessage, other.StreamStatus.EndError)
		return
	}

	if affordable {
		const finalCharge = 15_000
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		assert.Contains(t, recorder.Body.String(), "settled")
		assert.NotContains(t, recorder.Body.String(), string(types.ErrorCodeChannelTimeout))
		assert.EqualValues(t, initialReserve, firstReservation.Load())
		assert.EqualValues(t, finalCharge, secondReservation.Load())
		assert.EqualValues(t, 2, hits[0].Load())
		assert.EqualValues(t, 1, hits[1].Load())
		assert.Zero(t, hits[2].Load())
		require.NoError(t, db.First(&sub, sub.Id).Error)
		assert.EqualValues(t, finalCharge, sub.AmountUsed)
		require.NoError(t, db.First(&token, token.Id).Error)
		assert.Equal(t, balance-finalCharge, token.RemainQuota)
		var logs []model.Log
		require.NoError(t, db.Where("type = ? AND token_id = ?", model.LogTypeConsume, token.Id).Find(&logs).Error)
		require.Len(t, logs, 1)
		assert.Equal(t, finalCharge, logs[0].Quota)
		assert.Equal(t, channels[1].Id, logs[0].ChannelId)
		assert.Equal(t, groups[1], logs[0].Group)
		return
	}

	assert.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
	var response struct {
		Error types.OpenAIError `json:"error"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, string(types.ErrorCodeInsufficientUserQuota), response.Error.Code)
	assert.EqualValues(t, 2, hits[0].Load())
	assert.EqualValues(t, initialReserve, firstReservation.Load())
	assert.Zero(t, hits[1].Load(), "the unaffordable supplier received a request")
	assert.Zero(t, hits[2].Load(), "the gateway continued to a later supplier")
	assert.Equal(t, groups[1], common.GetContextKeyString(c, constant.ContextKeyAutoGroup))

	select {
	case err := <-refunded:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("billing refund did not restore token quota")
	}
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, balance, user.Quota)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, balance, token.RemainQuota)
	assert.Zero(t, token.UsedQuota)
}

func TestChannelTimeoutRetryPolicy(t *testing.T) {
	oldEnabled := common.AutomaticDisableChannelEnabled
	oldStatuses := operation_setting.AutomaticDisableStatusCodesToString()
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled = oldEnabled
		require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString(oldStatuses))
	})
	common.AutomaticDisableChannelEnabled = true
	require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString("504"))
	timeout := types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeChannelTimeout, http.StatusGatewayTimeout)
	assert.False(t, service.ShouldDisableChannel(timeout))

	for _, tc := range []struct {
		name               string
		cancelled, written bool
		action, reason     string
	}{
		{"before output", false, false, "retry", "upstream_timeout"},
		{"after output", false, true, "stop", "response_started"},
		{"client disconnected", true, false, "stop", "client_cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
			if tc.cancelled {
				cancel()
			}
			if tc.written {
				c.Writer.WriteHeaderNow()
			}
			decision := service.DecideRelayRetry(c, timeout, 1)
			assert.Equal(t, tc.action, decision.Action)
			assert.Equal(t, tc.reason, decision.Reason)
		})
	}
}
