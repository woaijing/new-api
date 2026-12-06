package hotpath

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/supplierstats"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	audioModel  = "t24b-hotpath-audio"
	pcmResponse = "\x00\x00"
	chatModel   = "t14-hotpath-chat"
	retryModel  = "t14-hotpath-retry"
	highBalance = 20_000_000
	lowBalance  = 100_000
)

type sqlEvent struct {
	statement string
	failed    bool
	request   bool
}

type sqlRecorder struct {
	requestGoroutine atomic.Uint64
	enabled          atomic.Bool
	mu               sync.Mutex
	events           []sqlEvent
}

// The handler is invoked synchronously. A goroutine ID also classifies SQL
// issued without context and SQL from workers that inherit request context.
func goroutineID() uint64 {
	var stack [64]byte
	n := runtime.Stack(stack[:], false)
	id, err := strconv.ParseUint(strings.Fields(string(stack[:n]))[1], 10, 64)
	if err != nil {
		panic(err)
	}
	return id
}

func (r *sqlRecorder) record(tx *gorm.DB) {
	r.recordAttempt(tx, "")
}

func (r *sqlRecorder) recordAttempt(tx *gorm.DB, operation string) {
	if !r.enabled.Load() {
		return
	}
	statement := tx.Statement.SQL.String()
	if statement == "" && operation != "" && tx.Error != nil {
		statement = operation + " " + tx.Statement.Table
	}
	if statement == "" {
		return
	}
	event := sqlEvent{statement, tx.Error != nil, goroutineID() == r.requestGoroutine.Load()}
	r.mu.Lock()
	r.events = append(r.events, event)
	r.mu.Unlock()
}

func (r *sqlRecorder) take() []sqlEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

type sqlException struct {
	table, operation, reference string
	pattern                     *regexp.Regexp
	count                       int
}

// Counts apply per request. Balance patterns deliberately exclude usage-statistics updates.
// Invalid tokens have no SQL exception after warmup because T15 caches the miss.
var sqlExceptions = map[string]sqlException{
	"wallet":                    {"users", "UPDATE", "待定事项 18 / T08", regexp.MustCompile(`^UPDATE "users" SET "quota"=quota [+-] [^,]+ WHERE `), 1},
	"token":                     {"tokens", "UPDATE", "待定事项 18 / T08", regexp.MustCompile(`^UPDATE "tokens" SET "accessed_time"=[^,]+,"remain_quota"=remain_quota [+-] [^,]+,"used_quota"=used_quota [+-] [^,]+ WHERE `), 1},
	"wallet-reserve-and-settle": {"users", "UPDATE", "待定事项 18 / T08 / T17", regexp.MustCompile(`^UPDATE "users" SET "quota"=quota [+-] [^,]+ WHERE `), 2},
	"token-reserve-and-settle":  {"tokens", "UPDATE", "待定事项 18 / T08 / T17", regexp.MustCompile(`^UPDATE "tokens" SET "accessed_time"=[^,]+,"remain_quota"=remain_quota [+-] [^,]+,"used_quota"=used_quota [+-] [^,]+ WHERE `), 2},

	"unknown-model": {"abilities", "SELECT", "R09 §4.3", regexp.MustCompile(`^SELECT "channel_id" FROM "abilities" WHERE "group" = \$1 AND "model" = \$2 LIMIT \$3$`), 1},
}

func checkRequestSQL(t *testing.T, events []sqlEvent, exceptions []string) (request, background int) {
	t.Helper()
	counts := make(map[string]int)
	for _, event := range events {
		if !event.request {
			background++
			continue
		}
		request++
		matched := false
		for _, name := range exceptions {
			if exception := sqlExceptions[name]; exception.pattern.MatchString(event.statement) {
				counts[name]++
				require.LessOrEqual(t, counts[name], exception.count, "excess SQL (%s): %s", exception.reference, event.statement)
				matched = true
				break
			}
		}
		require.True(t, matched, "unexpected request SQL: %s", event.statement)
	}
	for _, name := range exceptions {
		exception := sqlExceptions[name]
		require.Equal(t, exception.count, counts[name], "%s %s (%s), SQL: %+v", exception.operation, exception.table, exception.reference, events)
	}
	return
}

// The gate cuts this fixture's PostgreSQL connections, leaving the shared
// instance and all other schemas available. New dials fail until recovery.
type postgresGate struct {
	mu          sync.Mutex
	offline     bool
	connections []net.Conn
}

func (g *postgresGate) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.offline {
		return nil, net.ErrClosed
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
	if err == nil {
		g.connections = append(g.connections, conn)
	}
	return conn, err
}

func (g *postgresGate) setOffline(offline bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.offline = offline
	if offline {
		for _, conn := range g.connections {
			_ = conn.Close()
		}
		g.connections = nil
	}
}

func configureDatabase(t *testing.T, dsn string, recorder *sqlRecorder) *postgresGate {
	t.Helper()
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Contains(t, []string{"postgres", "postgresql"}, parsed.Scheme)
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	original, err := model.DB.DB()
	require.NoError(t, err)
	require.NoError(t, original.Close())

	pgxConfig, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	gate := &postgresGate{}
	pgxConfig.DialFunc = gate.dial
	pgxConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	pool := stdlib.OpenDB(*pgxConfig)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, model.InitLogDB())
	var version string
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s", version)
	callbacks := db.Callback()
	require.NoError(t, callbacks.Create().After("*").Register("t14:record_create", func(tx *gorm.DB) { recorder.recordAttempt(tx, "INSERT") }))
	require.NoError(t, callbacks.Query().After("*").Register("t14:record_query", recorder.record))
	require.NoError(t, callbacks.Update().After("*").Register("t14:record_update", func(tx *gorm.DB) { recorder.recordAttempt(tx, "UPDATE") }))
	require.NoError(t, callbacks.Delete().After("*").Register("t14:record_delete", recorder.record))
	require.NoError(t, callbacks.Row().After("*").Register("t14:record_row", recorder.record))
	require.NoError(t, callbacks.Raw().After("*").Register("t14:record_raw", recorder.record))
	return gate
}

type scenario struct {
	name, group, strategy, model string
	stream                       bool
	balance, status, requests    int
	channel, failedChannel       *model.Channel
	ratio                        int
	exceptions                   []string
	language                     string
}

func (s scenario) send(t *testing.T, engine *gin.Engine, key string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"model":%q,"stream":%t,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"hello"}]}`, s.model, s.stream)
	path := "/v1/chat/completions"
	if s.model == audioModel {
		path = "/v1/audio/speech"
		body = fmt.Sprintf(`{"model":%q,"input":"hello","voice":"alloy","response_format":"pcm"}`, s.model)
	}
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	if s.language != "" {
		r.Header.Set("Accept-Language", s.language)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, r)
	return w
}

func (s scenario) verifyResponse(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, s.status, w.Code, "%s", w.Body.String())
	if s.status != http.StatusOK {
		assert.Contains(t, w.Body.String(), `"error"`)
		return
	}
	if s.model == audioModel {
		assert.Equal(t, "audio/pcm", w.Header().Get("Content-Type"))
		assert.Equal(t, pcmResponse, w.Body.String())
		return
	}
	assert.Contains(t, w.Body.String(), "t14 reply")
	if s.stream {
		assert.Contains(t, w.Header().Get("Content-Type"), "text/event-stream")
		assert.Contains(t, w.Body.String(), "[DONE]")
	}
}

type redisOutageHook struct {
	down atomic.Bool
}

func (h *redisOutageHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	if h.down.Load() {
		return ctx, common.ErrRedisUnavailable
	}
	return ctx, nil
}

func (*redisOutageHook) AfterProcess(context.Context, redis.Cmder) error { return nil }

func (h *redisOutageHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return h.BeforeProcess(ctx, nil)
}

func (*redisOutageHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestRelayHotPath(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN must target a dedicated PostgreSQL test database or schema")
	}
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter, gin.DefaultErrorWriter = io.Discard, io.Discard
	*common.LogDir = t.TempDir()
	spoolDir := filepath.Join(*common.LogDir, "relay-spool")
	t.Setenv("LOG_WRITER_SPOOL_DIR", spoolDir)
	t.Setenv("LOG_WRITER_BATCH_ENABLED", "true")
	t.Setenv("LOG_WRITER_QUEUE_CAPACITY", "4096")
	t.Setenv("LOG_WRITER_WORKERS", "1")
	t.Setenv("LOG_WRITER_BATCH_SIZE", "250")
	t.Setenv("LOG_WRITER_FLUSH_MS", "60000")
	t.Setenv("SUPPLIER_STATS_REFRESH_SECONDS", "3600")
	t.Setenv("STREAMING_TIMEOUT", "30")
	t.Setenv("TRUSTED_PROXIES", "none")
	common.InitEnv()
	common.IsMasterNode = true
	common.MemoryCacheEnabled, common.RedisEnabled = true, true
	common.BatchUsageUpdateEnabled, common.BatchUpdateEnabled = true, false
	common.BatchUpdateInterval = 3600
	common.LogConsumeEnabled, common.DataExportEnabled = true, true
	common.RetryTimes = 1
	common.SyncFrequency = 60
	constant.ErrorLogEnabled = true
	constant.CountToken = true
	service.InitHttpClient()
	require.NoError(t, i18n.Init())

	redisAddr := os.Getenv("TEST_HOTPATH_REDIS_ADDR")
	if redisAddr == "" {
		redisAddr = miniredis.RunT(t).Addr()
	}
	common.RDB = redis.NewClient(&redis.Options{Addr: redisAddr, DB: 0})
	redisOutage := &redisOutageHook{}
	common.RDB.AddHook(redisOutage)
	t.Cleanup(func() { assert.NoError(t, common.RDB.Close()) })
	require.NoError(t, common.RDB.Ping(t.Context()).Err())

	recorder := &sqlRecorder{}
	gate := configureDatabase(t, dsn, recorder)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"t24b-hotpath-audio":0.002}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"t14-hotpath-chat":1,"t14-hotpath-retry":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"t14-hotpath-chat":1,"t14-hotpath-retry":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"t14-fixed":1,"t14-cheap":2,"t14-fast":3,"t14-disabled":1,"t20-timeouts":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"auto":"Auto","t14-fixed":"Fixed","t14-cheap":"Cheap","t14-fast":"Fast","t14-disabled":"Disabled","t20-timeouts":"Configured timeouts"}`))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t14-disabled","t14-fast","t14-cheap"]`))

	var upstreamCalls sync.Map
	var totalUpstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalUpstreamCalls.Add(1)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		count, _ := upstreamCalls.LoadOrStore(key, &atomic.Int64{})
		count.(*atomic.Int64).Add(1)
		var request struct {
			Model  string
			Stream bool
		}
		if err := common.DecodeJson(r.Body, &request); err != nil {
			http.Error(w, "unexpected upstream request", http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/v1/audio/speech" && request.Model == audioModel {
			w.Header().Set("Content-Type", "audio/pcm")
			_, _ = io.WriteString(w, pcmResponse)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected upstream request", http.StatusBadRequest)
			return
		}
		if key == "t14-failing" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"message":"t14 first supplier failed","type":"upstream_error"}}`)
			return
		}
		if request.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"t14 reply\"},\"finish_reason\":\"stop\"}]}\n\n", request.Model)
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"fixture\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":%q,\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20,\"total_tokens\":30}}\n\ndata: [DONE]\n\n", request.Model)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","created":1,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"t14 reply"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30}}`, request.Model)
	}))
	t.Cleanup(upstream.Close)

	addChannel := func(group, models, key string) *model.Channel {
		channel := &model.Channel{Name: key, Group: group, Models: models, Key: key, Type: constant.ChannelTypeOpenAI,
			Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(upstream.URL), AutoBan: common.GetPointer(0)}
		require.NoError(t, model.DB.Create(channel).Error)
		t.Cleanup(func() {
			assert.NoError(t, channel.DeleteAbilities())
			assert.NoError(t, model.DB.Delete(channel).Error)
		})
		require.NoError(t, channel.AddAbilities(nil))
		return channel
	}
	fixed := addChannel("t14-fixed", chatModel, "t14-fixed")
	audio := addChannel("t14-cheap", audioModel, "t24b-audio")
	cheap := addChannel("t14-cheap", chatModel+","+retryModel, "t14-cheap")
	fast := addChannel("t14-fast", chatModel+","+retryModel, "t14-fast")
	disabled := addChannel("t14-disabled", chatModel, "t14-disabled")
	failing := addChannel("t14-fixed", retryModel, "t14-failing")
	timeouts := addChannel("t20-timeouts", chatModel, "t20-timeouts")
	timeouts.SetSetting(dto.ChannelSettings{ResponseHeaderTimeout: 10, AttemptTimeout: 30})
	require.NoError(t, model.DB.Model(timeouts).Update("setting", timeouts.Setting).Error)
	model.InitChannelCache()

	// Seed a previous bucket so the initial refresh sees established latencies.
	bucket := time.Now().Truncate(5 * time.Minute).Add(-5 * time.Minute).Unix()
	for channel, latency := range map[*model.Channel]int64{cheap: 1000, fast: 100, disabled: 1} {
		row := model.PerfMetric{ModelName: chatModel, Group: channel.Group, BucketTs: bucket,
			RequestCount: 100, SuccessCount: 100, TotalLatencyMs: 100 * latency}
		require.NoError(t, model.DB.Create(&row).Error)
		t.Cleanup(func() { assert.NoError(t, model.DB.Delete(&row).Error) })
	}
	supplier_setting.SetMetricsEnabled(true)
	supplierstats.Start()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		metric, ready := supplierstats.Get(chatModel, fast.Group)
		if ready {
			require.EqualValues(t, 100, metric.AvgLatencyMs)
			break
		}
		require.NoError(t, ctx.Err(), "waiting for first supplier snapshot")
		runtime.Gosched()
	}

	engine := gin.New()
	require.NoError(t, middleware.ConfigureTrustedProxies(engine))
	engine.Use(middleware.PanicRecover(), middleware.RequestId(), middleware.Version(), middleware.I18n())
	middleware.SetUpLogger(engine)
	router.SetRelayRouter(engine)

	settle := []string{"wallet", "token"}
	reserveAndSettle := []string{"wallet-reserve-and-settle", "token-reserve-and-settle"}
	cases := []scenario{
		{name: "fixed", channel: fixed, ratio: 1, exceptions: settle},
		{name: "channel-timeouts", channel: timeouts, group: timeouts.Group, ratio: 1, stream: true, exceptions: settle},
		{name: "stream", channel: fixed, ratio: 1, stream: true, exceptions: settle},
		{name: "price", group: "auto", strategy: "price", channel: cheap, ratio: 2, exceptions: settle},
		{name: "speed", group: "auto", strategy: "speed", channel: fast, ratio: 3, exceptions: settle},
		{name: "retry", group: "auto", model: retryModel, channel: fast, failedChannel: failing, ratio: 3, exceptions: reserveAndSettle},
		{name: "preconsume", channel: fixed, ratio: 1, balance: lowBalance, exceptions: reserveAndSettle},
		{name: "invalid-token", status: http.StatusUnauthorized}, // The warmup installs the negative snapshot.
		{name: "insufficient", balance: 0, status: http.StatusForbidden},
		{name: "unknown-model", model: "t14-model-not-present", status: http.StatusNotFound, exceptions: []string{"unknown-model"}},
		{name: "fixed-2000", channel: fixed, ratio: 1, requests: 2000, exceptions: settle},
	}
	backgroundCounts := make(map[string]int)
	for _, s := range cases {
		t.Run(s.name, func(t *testing.T) {
			if s.group == "" {
				s.group = fixed.Group
			}
			if s.model == "" {
				s.model = chatModel
			}
			if s.status == 0 {
				s.status = http.StatusOK
			}
			if s.requests == 0 {
				s.requests = 200
			}
			if s.balance == 0 && s.name != "insufficient" {
				s.balance = highBalance
			}
			user, token := createIdentity(t, s)
			key := token.Key
			if s.name == "invalid-token" {
				key = strings.Repeat("x", 48)
			}
			if s.name == "retry" {
				require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t14-fixed","t14-fast"]`))
				t.Cleanup(func() {
					assert.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t14-disabled","t14-fast","t14-cheap"]`))
				})
			}
			model.StartLogWriter()
			require.NoError(t, model.InitBatchUpdater())
			warm := s.send(t, engine, key)
			model.StopLogWriter()
			require.NoError(t, model.ShutdownBatchUpdater())
			model.SaveQuotaDataCache()
			s.verifyResponse(t, warm)
			walletBefore, tokenBefore := readBalances(t, user, token)
			model.StartLogWriter()
			writerRunning := true
			t.Cleanup(func() {
				if writerRunning {
					model.StopLogWriter()
				}
			})
			require.NoError(t, model.InitBatchUpdater())
			batchRunning := true
			t.Cleanup(func() {
				if batchRunning {
					assert.NoError(t, model.ShutdownBatchUpdater())
				}
			})
			beforeLogID := lastLogID(t, user.Id)
			beforeTotal := totalUpstreamCalls.Load()
			var userBefore model.User
			var channelBefore model.Channel
			require.NoError(t, model.DB.First(&userBefore, user.Id).Error)
			if s.channel != nil {
				require.NoError(t, model.DB.First(&channelBefore, s.channel.Id).Error)
			}
			callsBefore, failedCallsBefore := upstreamCallCount(&upstreamCalls, s.channel), upstreamCallCount(&upstreamCalls, s.failedChannel)

			recorder.enabled.Store(true)
			defer recorder.enabled.Store(false)
			var requestSQL, backgroundSQL int
			for range s.requests {
				recorder.requestGoroutine.Store(goroutineID())
				w := s.send(t, engine, key)
				recorder.requestGoroutine.Store(0)
				request, background := checkRequestSQL(t, recorder.take(), s.exceptions)
				requestSQL += request
				backgroundSQL += background
				s.verifyResponse(t, w)
			}
			model.StopLogWriter()
			writerRunning = false
			require.NoError(t, model.ShutdownBatchUpdater())
			batchRunning = false
			model.SaveQuotaDataCache()
			_, background := checkRequestSQL(t, recorder.take(), nil)
			backgroundSQL += background
			recorder.enabled.Store(false)

			t.Logf("requests=%d request SQL=%d background SQL=%d", s.requests, requestSQL, backgroundSQL)
			backgroundCounts[s.name] = backgroundSQL
			quota := s.requests * 30 * s.ratio
			walletAfter, tokenAfter := readBalances(t, user, token)
			assert.Equal(t, quota, walletBefore-walletAfter)
			assert.Equal(t, quota, tokenBefore-tokenAfter)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id = ? AND id > ?", user.Id, beforeLogID).Find(&logs).Error)
			if s.status != http.StatusOK {
				assert.Empty(t, logs)
				assert.Equal(t, beforeTotal, totalUpstreamCalls.Load())
				return
			}
			assert.EqualValues(t, s.requests, upstreamCallCount(&upstreamCalls, s.channel)-callsBefore)
			expectedErrors := 0
			if s.failedChannel != nil {
				// One original attempt and one same-group retry precede the cross-group retry.
				expectedErrors = 2 * s.requests
				assert.EqualValues(t, expectedErrors, upstreamCallCount(&upstreamCalls, s.failedChannel)-failedCallsBefore)
			}
			assert.EqualValues(t, s.requests+expectedErrors, totalUpstreamCalls.Load()-beforeTotal)
			counts := map[int]int{}
			for _, entry := range logs {
				counts[entry.Type]++
				if entry.Type == model.LogTypeError && s.failedChannel != nil {
					assert.Equal(t, s.failedChannel.Id, entry.ChannelId)
					continue
				}
				assert.Equal(t, s.channel.Id, entry.ChannelId)
				assert.Equal(t, s.channel.Group, entry.Group)
				assert.Equal(t, s.stream, entry.IsStream)
				assert.Equal(t, 30*s.ratio, entry.Quota)
				var other struct {
					GroupRatio float64 `json:"group_ratio"`
				}
				require.NoError(t, common.UnmarshalJsonStr(entry.Other, &other))
				assert.EqualValues(t, s.ratio, other.GroupRatio)
			}
			assert.Equal(t, s.requests, counts[model.LogTypeConsume])
			assert.Equal(t, expectedErrors, counts[model.LogTypeError])
			var userAfter model.User
			var channelAfter model.Channel
			require.NoError(t, model.DB.First(&userAfter, user.Id).Error)
			require.NoError(t, model.DB.First(&channelAfter, s.channel.Id).Error)
			assert.Equal(t, s.requests, userAfter.RequestCount-userBefore.RequestCount)
			assert.Equal(t, quota, userAfter.UsedQuota-userBefore.UsedQuota)
			assert.EqualValues(t, quota, channelAfter.UsedQuota-channelBefore.UsedQuota)
			assert.Equal(t, s.requests+expectedErrors, len(logs))
		})
	}
	small, ranSmall := backgroundCounts["fixed"]
	large, ranLarge := backgroundCounts["fixed-2000"]
	if ranSmall && ranLarge {
		require.Positive(t, small)
		require.Positive(t, large)
		// With one user and channel, statistics flush a fixed number of
		// statements. Log inserts grow from one batch to eight batches.
		assert.Less(t, large, 4*small, "background SQL must grow by less than 4x when requests grow 10x")
		t.Logf("background SQL scale: %d / %d = %.3fx", large, small, float64(large)/float64(small))
	}
	t.Run("database-outage", func(t *testing.T) {
		testDatabaseOutage(t, engine, fixed, recorder, gate, spoolDir, &upstreamCalls, chatModel, 200, 30)
	})
	t.Run("fixed-audio-database-outage", func(t *testing.T) {
		testDatabaseOutage(t, engine, audio, recorder, gate, spoolDir, &upstreamCalls, audioModel, 1, 2000)
	})
	t.Run("redis-outage", func(t *testing.T) {
		testRedisOutage(t, engine, fixed, fast, failing, recorder, redisOutage, &upstreamCalls)
	})
}

func testRedisOutage(t *testing.T, engine *gin.Engine, fixed, fast, failing *model.Channel, recorder *sqlRecorder, outage *redisOutageHook, calls *sync.Map) {
	t.Helper()
	t.Run("stale-wallet", func(t *testing.T) {
		user, token := createIdentity(t, scenario{name: "stale-wallet", group: fixed.Group, balance: highBalance})
		settings := operation_setting.GetQuotaSetting()
		trustQuotaUSD := settings.TrustQuotaUSD
		settings.TrustQuotaUSD = 1
		t.Cleanup(func() { settings.TrustQuotaUSD = trustQuotaUSD })

		// This request has already loaded balances above the trust threshold.
		// Another request spends the wallet before Redis fails and billing starts.
		require.NoError(t, model.DB.Model(&user).Update("quota", 0).Error)
		outage.down.Store(true)
		defer outage.down.Store(false)
		requestCtx := common.WithRedisBudget(t.Context())
		common.MarkRedisRequestDegraded(requestCtx)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestCtx)
		c.Set("token_quota", token.RemainQuota)
		info := &relaycommon.RelayInfo{
			UserId: user.Id, UserQuota: highBalance, TokenId: token.Id, TokenKey: token.Key,
			UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
		}

		apiErr := service.PreConsumeBilling(c, 30, info)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
		assert.Equal(t, relaytypes.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
		walletAfter, tokenAfter := readBalances(t, user, token)
		assert.Zero(t, walletAfter)
		assert.Equal(t, token.RemainQuota, tokenAfter)
	})

	cases := []struct {
		scenario
		unlimited bool
	}{
		{scenario: scenario{name: "redis-fault-retry", group: "auto", model: retryModel, status: http.StatusOK, balance: highBalance, ratio: 3}},
		{scenario: scenario{name: "redis-fault", group: fixed.Group, model: chatModel, status: http.StatusOK, balance: highBalance, ratio: 1}, unlimited: true},
	}
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t14-fixed","t14-fast"]`))
	t.Cleanup(func() {
		assert.NoError(t, setting.UpdateAutoGroupsByJsonString(`["t14-disabled","t14-fast","t14-cheap"]`))
	})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, token := createIdentity(t, tc.scenario)
			if tc.unlimited {
				require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"unlimited_quota": true, "remain_quota": 0}).Error)
				require.NoError(t, common.RDB.Del(t.Context(), "token:"+common.GenerateHMAC(token.Key)).Err())
				_, err := model.GetTokenByKey(token.Key, true)
				require.NoError(t, err)
			}
			model.StartLogWriter()
			t.Cleanup(model.StopLogWriter)
			require.NoError(t, model.InitBatchUpdater())
			t.Cleanup(func() { assert.NoError(t, model.ShutdownBatchUpdater()) })
			tc.verifyResponse(t, tc.send(t, engine, token.Key))
			walletBefore, tokenBefore := readBalances(t, user, token)
			fastBefore, failingBefore := upstreamCallCount(calls, fast), upstreamCallCount(calls, failing)
			outage.down.Store(true)
			defer outage.down.Store(false)

			recorder.enabled.Store(true)
			defer recorder.enabled.Store(false)
			recorder.requestGoroutine.Store(goroutineID())
			response := tc.send(t, engine, token.Key)
			recorder.requestGoroutine.Store(0)
			tc.verifyResponse(t, response)
			events := recorder.take()
			var reserves, balances int
			for _, event := range events {
				if !event.request {
					continue
				}
				require.False(t, event.failed, "%s", event.statement)
				require.True(t, sqlExceptions["wallet"].pattern.MatchString(event.statement) ||
					sqlExceptions["token"].pattern.MatchString(event.statement), "unexpected request SQL: %s", event.statement)
				balances++
				if strings.Contains(event.statement, "quota >=") || strings.Contains(event.statement, "unlimited_quota =") {
					reserves++
				}
			}
			wantReserves := 2
			if tc.model == retryModel {
				wantReserves = 4
				assert.EqualValues(t, 1, upstreamCallCount(calls, fast)-fastBefore)
				assert.EqualValues(t, 2, upstreamCallCount(calls, failing)-failingBefore)
			}
			assert.Equal(t, wantReserves, reserves)
			assert.Equal(t, wantReserves+2, balances)
			t.Logf("auth SELECT=0 admitted reserves=%d balance SQL=%d", reserves, balances)
			walletAfter, tokenAfter := readBalances(t, user, token)
			assert.Equal(t, 30*tc.ratio, walletBefore-walletAfter)
			assert.Equal(t, 30*tc.ratio, tokenBefore-tokenAfter)

			if tc.unlimited {
				checkRedisOutageAdmission(t, tc.scenario, engine, token, fixed, calls)
			}
		})
	}
}

func checkRedisOutageAdmission(t *testing.T, s scenario, engine *gin.Engine, token model.Token, fixed *model.Channel, calls *sync.Map) {
	t.Helper()
	limit := max(1, common.GetEnvOrDefault("REDIS_BALANCE_DB_CONCURRENCY", 16))
	rate := max(1, common.GetEnvOrDefault("REDIS_BALANCE_DB_RATE", 100))
	release := make(chan struct{})
	blocked := make(chan struct{}, limit)
	const callback = "t15:hold_token_reservation"
	requestGoroutine := goroutineID()
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" && goroutineID() != requestGoroutine {
			blocked <- struct{}{}
			<-release
		}
	}))
	defer func() { assert.NoError(t, model.DB.Callback().Update().Remove(callback)) }()
	ctx, cancel := context.WithTimeout(common.WithRedisBudget(t.Context()), 5*time.Second)
	common.MarkRedisRequestDegraded(ctx)
	var pending sync.WaitGroup
	defer func() {
		cancel()
		close(release)
		pending.Wait()
	}()
	// Occupy every balance slot at the model boundary. Retry setup if the
	// preceding scenarios spent part of the rate allowance. The HTTP request
	// starts only after the callbacks confirm that all slots are held.
	setupErrors := make(chan error, limit)
	for range limit {
		pending.Go(func() {
			ticker := time.NewTicker(max(time.Nanosecond, time.Second/time.Duration(rate)))
			defer ticker.Stop()
			for {
				reserved, err := model.TryReserveTokenQuotaContext(ctx, token.Id, token.Key, 1, true)
				if !errors.Is(err, model.ErrRelayDatabaseBusy) {
					if err != nil {
						setupErrors <- err
					} else if !reserved {
						setupErrors <- fmt.Errorf("unlimited token reservation rejected")
					}
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	for range limit {
		select {
		case <-blocked:
		case err := <-setupErrors:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("balance reservations did not occupy every admission slot")
		}
	}
	upstreamBefore := upstreamCallCount(calls, fixed)
	s.language = "zh-CN"
	response := s.send(t, engine, token.Key)
	require.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
	assert.Equal(t, "1", response.Header().Get("Retry-After"))
	assert.Contains(t, response.Body.String(), i18n.Translate("zh-CN", i18n.MsgRelayDatabaseBusy, nil))
	assert.Equal(t, upstreamBefore, upstreamCallCount(calls, fixed))
}

func createIdentity(t *testing.T, s scenario) (model.User, model.Token) {
	t.Helper()
	user := model.User{Username: "t14-" + s.name, AffCode: "t14-" + s.name, Group: "t14-fixed", Quota: s.balance, Status: common.UserStatusEnabled,
		Setting: `{"disabled_suppliers":{"t14-hotpath-chat":["t14-disabled"]}}`}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Name: user.Username, Key: fmt.Sprintf("t14%045d", user.Id), Status: common.TokenStatusEnabled,
		ExpiredTime: -1, RemainQuota: s.balance, Group: s.group, RouteStrategy: s.strategy, CrossGroupRetry: true}
	if s.name == "insufficient" {
		token.RemainQuota = highBalance
	}
	t.Cleanup(func() {
		assert.NoError(t, model.LOG_DB.Where("user_id = ?", user.Id).Delete(&model.Log{}).Error)
		assert.NoError(t, model.DB.Where("user_id = ?", user.Id).Delete(&model.QuotaData{}).Error)
		assert.NoError(t, model.DB.Unscoped().Where("user_id = ?", user.Id).Delete(&model.Token{}).Error)
		assert.NoError(t, model.DB.Unscoped().Delete(&user).Error)
	})
	require.NoError(t, model.DB.Create(&token).Error)
	_, err := model.GetUserCache(user.Id)
	require.NoError(t, err)
	_, err = model.GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	active, err := model.HasActiveUserSubscriptionCached(user.Id)
	require.NoError(t, err)
	require.False(t, active)
	return user, token
}

func readBalances(t *testing.T, user model.User, token model.Token) (int, int) {
	t.Helper()
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	return user.Quota, token.RemainQuota
}

func lastLogID(t *testing.T, userID int) int {
	t.Helper()
	var id int
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id = ?", userID).Select("COALESCE(MAX(id), 0)").Scan(&id).Error)
	return id
}

func upstreamCallCount(calls *sync.Map, channel *model.Channel) int64 {
	if channel != nil {
		if count, ok := calls.Load(channel.Key); ok {
			return count.(*atomic.Int64).Load()
		}
	}
	return 0
}

func testDatabaseOutage(t *testing.T, engine *gin.Engine, fixed *model.Channel, recorder *sqlRecorder, gate *postgresGate, spoolDir string, calls *sync.Map, modelName string, requests, charge int) {
	trusted := scenario{name: "outage-trusted", group: fixed.Group, model: modelName, balance: highBalance, status: http.StatusOK}
	untrusted := scenario{name: "outage-preconsume", group: fixed.Group, model: modelName, balance: lowBalance, status: http.StatusOK}
	require.False(t, common.BatchUpdateEnabled, "the outage must exercise synchronous balance updates")
	trustedUser, trustedToken := createIdentity(t, trusted)
	untrustedUser, untrustedToken := createIdentity(t, untrusted)

	var dashboardAfterWarmup int
	var channelAfterWarmup model.Channel
	model.StartLogWriter()
	require.NoError(t, model.InitBatchUpdater())
	warmTrusted := trusted.send(t, engine, trustedToken.Key)
	warmUntrusted := untrusted.send(t, engine, untrustedToken.Key)
	model.StopLogWriter()
	require.NoError(t, model.ShutdownBatchUpdater())
	model.SaveQuotaDataCache()
	trusted.verifyResponse(t, warmTrusted)
	untrusted.verifyResponse(t, warmUntrusted)
	trustedWallet, trustedQuota := readBalances(t, trustedUser, trustedToken)
	untrustedWallet, untrustedQuota := readBalances(t, untrustedUser, untrustedToken)
	require.NoError(t, model.DB.First(&channelAfterWarmup, fixed.Id).Error)
	require.NoError(t, model.DB.Model(&model.QuotaData{}).Where("user_id = ?", trustedUser.Id).
		Select("COALESCE(SUM(count), 0)").Scan(&dashboardAfterWarmup).Error)
	beforeLog := lastLogID(t, trustedUser.Id)
	beforeCalls := upstreamCallCount(calls, fixed)

	model.StartLogWriter()
	require.NoError(t, model.InitBatchUpdater())
	gate.setOffline(true)
	writerRunning, batchRunning := true, true
	defer func() {
		recorder.enabled.Store(false)
		gate.setOffline(false)
		if writerRunning {
			model.StopLogWriter()
		}
		if batchRunning {
			assert.NoError(t, model.ShutdownBatchUpdater())
		}
	}()

	untrusted.status = http.StatusForbidden
	recorder.enabled.Store(true)
	background := 0
	for _, test := range []struct {
		scenario scenario
		key      string
		attempts []sqlEvent
	}{
		{trusted, trustedToken.Key, []sqlEvent{
			{statement: "UPDATE users", failed: true, request: true},
			{statement: "UPDATE tokens", failed: true, request: true},
		}},
		{untrusted, untrustedToken.Key, []sqlEvent{{statement: "UPDATE tokens", failed: true, request: true}}},
	} {
		for range requests {
			recorder.requestGoroutine.Store(goroutineID())
			w := test.scenario.send(t, engine, test.key)
			recorder.requestGoroutine.Store(0)
			var attempts []sqlEvent
			for _, event := range recorder.take() {
				if event.request {
					attempts = append(attempts, event)
				} else {
					background++
				}
			}
			require.Equal(t, test.attempts, attempts)
			test.scenario.verifyResponse(t, w)
		}
		t.Logf("%s requests=%d status=%d request SQL built=0 failed attempts=%d", test.scenario.name, requests, test.scenario.status, requests*len(test.attempts))
	}
	assert.EqualValues(t, requests, upstreamCallCount(calls, fixed)-beforeCalls)
	require.EqualValues(t, requests, model.GetLogWriterStats().Enqueued)

	// Force both production workers to drain with the connection still down.
	// The log writer's shutdown cancellation bounds retry before spooling.
	model.StopLogWriter()
	writerRunning = false
	require.NoError(t, model.ShutdownBatchUpdater())
	batchRunning = false
	model.SaveQuotaDataCache()
	_, drained := checkRequestSQL(t, recorder.take(), nil)
	t.Logf("outage background SQL or failed attempts=%d (includes log-writer retries)", background+drained)
	recorder.enabled.Store(false)

	logFiles, err := filepath.Glob(filepath.Join(spoolDir, "relay-*.jsonl"))
	require.NoError(t, err)
	require.Len(t, logFiles, 1)
	quotaFiles, err := filepath.Glob(filepath.Join(*common.LogDir, "quota-batch-*.json"))
	require.NoError(t, err)
	require.Len(t, quotaFiles, requests*2+1)
	savedBatches := make(map[string][]byte, len(quotaFiles))
	for _, path := range quotaFiles {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		savedBatches[path] = data
	}

	replayed := make(chan int64, 1)
	require.NoError(t, model.LOG_DB.Callback().Create().After("*").Register("t14:replayed_logs", func(tx *gorm.DB) {
		if tx.Statement.Table == "logs" && tx.Error == nil {
			select {
			case replayed <- tx.RowsAffected:
			default:
			}
		}
	}))
	t.Cleanup(func() { assert.NoError(t, model.LOG_DB.Callback().Create().Remove("t14:replayed_logs")) })
	gate.setOffline(false)
	model.StartLogWriter()
	writerRunning = true
	require.NoError(t, model.InitBatchUpdater())
	batchRunning = true
	select {
	case rows := <-replayed:
		require.EqualValues(t, requests, rows)
	case <-time.After(10 * time.Second):
		t.Fatal("relay log replay did not complete")
	}
	model.StopLogWriter()
	writerRunning = false
	require.NoError(t, model.ShutdownBatchUpdater())
	batchRunning = false
	assert.NoFileExists(t, logFiles[0])
	for _, path := range quotaFiles {
		assert.NoFileExists(t, path)
		require.NoError(t, os.WriteFile(path, savedBatches[path], 0600))
	}
	require.NoError(t, model.InitBatchUpdater())
	batchRunning = true
	require.NoError(t, model.ShutdownBatchUpdater())
	batchRunning = false
	for _, path := range quotaFiles {
		assert.NoFileExists(t, path)
	}

	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND id > ?", trustedUser.Id, beforeLog).Find(&logs).Error)
	require.Len(t, logs, requests)
	for _, entry := range logs {
		assert.Equal(t, model.LogTypeConsume, entry.Type)
		assert.Equal(t, fixed.Id, entry.ChannelId)
		assert.Equal(t, fixed.Group, entry.Group)
		assert.Equal(t, modelName, entry.ModelName)
		assert.Equal(t, charge, entry.Quota)
	}
	assert.Equal(t, 1, countUserLogs(t, untrustedUser.Id), "only the successful warmup may log a charge")
	trustedWalletAfter, trustedQuotaAfter := readBalances(t, trustedUser, trustedToken)
	untrustedWalletAfter, untrustedQuotaAfter := readBalances(t, untrustedUser, untrustedToken)
	assert.Equal(t, trustedWallet-requests*charge, trustedWalletAfter)
	assert.Equal(t, trustedQuota-requests*charge, trustedQuotaAfter)
	assert.Equal(t, untrustedWallet, untrustedWalletAfter)
	assert.Equal(t, untrustedQuota, untrustedQuotaAfter)

	var userAfter model.User
	var channelAfter model.Channel
	require.NoError(t, model.DB.First(&userAfter, trustedUser.Id).Error)
	require.NoError(t, model.DB.First(&channelAfter, fixed.Id).Error)
	assert.Equal(t, requests+1, userAfter.RequestCount)
	assert.Equal(t, (requests+1)*charge, userAfter.UsedQuota)
	assert.EqualValues(t, requests*charge, channelAfter.UsedQuota-channelAfterWarmup.UsedQuota)

	var dashboardAfterRecovery int
	require.NoError(t, model.DB.Model(&model.QuotaData{}).Where("user_id = ?", trustedUser.Id).
		Select("COALESCE(SUM(count), 0)").Scan(&dashboardAfterRecovery).Error)
	assert.Equal(t, dashboardAfterWarmup, dashboardAfterRecovery, "dashboard flush currently drops aggregates when PostgreSQL is unavailable")
	t.Logf("replayed consume logs=%d, user/channel usage delta=%d, wallet/token SQL balance delta=%d, dashboard count delta=0", requests, requests*charge, -requests*charge)
}

func countUserLogs(t *testing.T, userID int) int {
	t.Helper()
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id = ?", userID).Count(&count).Error)
	return int(count)
}
