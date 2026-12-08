package perfmetrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestClassifyRelayOutcome(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  *types.NewAPIError
		want Outcome
	}{
		{"success", context.Background(), nil, OutcomeSuccess},
		{"upstream bad request", context.Background(), types.InitOpenAIError("unknown", 400), OutcomeIgnored},
		{"upstream credentials returned as 400", context.Background(), types.InitOpenAIError("invalid_api_key", 400), OutcomeFailure},
		{"wrapped credentials keep their cause", context.Background(), types.NewErrorWithStatusCode(types.InitOpenAIError("invalid_api_key", 400), types.ErrorCodeInvalidRequest, 400), OutcomeFailure},
		{"upstream context limit returned as 500", context.Background(), types.InitOpenAIError("context_length_exceeded", 500), OutcomeIgnored},
		{"local rate limit", context.Background(), types.NewErrorWithStatusCode(errors.New("limited"), types.ErrorCodeInvalidRequest, 429), OutcomeIgnored},
		{"upstream rate limit", context.Background(), types.InitOpenAIError("rate_limit_exceeded", 429), OutcomeFailure},
		{"local database admission", context.Background(), types.NewErrorWithStatusCode(errors.New("database busy"), types.ErrorCodeUpdateDataError, 503), OutcomeIgnored},
		{"upstream unavailable", context.Background(), types.InitOpenAIError("service_unavailable", 503), OutcomeFailure},
		{"local quota", context.Background(), types.NewErrorWithStatusCode(errors.New("quota"), types.ErrorCodeInsufficientUserQuota, 403), OutcomeIgnored},
		{"local token top-up", context.Background(), types.NewErrorWithStatusCode(errors.New("token quota is not enough"), types.ErrorCodePreConsumeTokenQuotaFailed, 403), OutcomeIgnored},
		{"local violation fee", context.Background(), types.NewError(errors.New("csam"), types.ErrorCodeViolationFeeGrokCSAM), OutcomeIgnored},
		{"upstream quota", context.Background(), types.InitOpenAIError("insufficient_quota", 429), OutcomeFailure},
		{"upstream gateway quota", context.Background(), types.InitOpenAIError(types.ErrorCodeInsufficientUserQuota, 403), OutcomeFailure},
		{"unavailable channel", context.Background(), types.NewErrorWithStatusCode(errors.New("disabled"), types.ErrorCodeGetChannelFailed, 403), OutcomeFailure},
		{"empty upstream response", context.Background(), types.NewError(errors.New("empty"), types.ErrorCodeEmptyResponse), OutcomeFailure},
		{"network failure", context.Background(), types.NewOpenAIError(errors.New("connection refused"), types.ErrorCodeDoRequestFailed, 500), OutcomeFailure},
		{"connection closed after non-stream response", canceled, nil, OutcomeSuccess},
		{"client cancellation", canceled, types.NewOpenAIError(errors.New("context canceled"), types.ErrorCodeDoRequestFailed, 500), OutcomeIgnored},
		{"channel timeout", context.Background(), types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeChannelTimeout, 504), OutcomeFailure},
		{"upstream deadline", context.Background(), types.NewOpenAIError(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 504), OutcomeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ClassifyRelayOutcome(tc.ctx, &relaycommon.RelayInfo{}, tc.err))
		})
	}
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{PerformanceBusinessRejection: true}, nil))
}

func TestStreamOutcomeClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(*relaycommon.StreamStatus)
		end  relaycommon.StreamEndReason
		want Outcome
	}{
		{"completed", (*relaycommon.StreamStatus).MarkCompleted, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"business rejection", func(s *relaycommon.StreamStatus) { s.MarkFailed("context_length_exceeded", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"service error", func(s *relaycommon.StreamStatus) { s.MarkFailed("server_error", "", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"error after completion", func(s *relaycommon.StreamStatus) { s.MarkCompleted(); s.MarkFailed("", "server_error", 0) }, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"output limit", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("max_output_tokens") }, relaycommon.StreamEndReasonEOF, OutcomeSuccess},
		{"content filter", func(s *relaycommon.StreamStatus) { s.MarkIncomplete("content_filter") }, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client cancel", (*relaycommon.StreamStatus).MarkCancelled, relaycommon.StreamEndReasonEOF, OutcomeIgnored},
		{"client gone", nil, relaycommon.StreamEndReasonClientGone, OutcomeIgnored},
		{"timeout", nil, relaycommon.StreamEndReasonTimeout, OutcomeFailure},
		{"missing terminal", nil, relaycommon.StreamEndReasonEOF, OutcomeFailure},
		{"done marker without terminal", nil, relaycommon.StreamEndReasonDone, OutcomeSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := relaycommon.NewStreamStatus()
			stream.RequireTerminal()
			if tc.mark != nil {
				tc.mark(stream)
			}
			stream.SetEndReason(tc.end, nil)
			assert.Equal(t, tc.want, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: stream}, nil))
		})
	}
}

func TestClientCancellationDuringUpstreamRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stream := relaycommon.NewStreamStatus()
	stream.RequireTerminal()
	stream.SetEndReason(relaycommon.StreamEndReasonScannerErr, errors.New("reader closed"))
	assert.Equal(t, OutcomeIgnored, ClassifyRelayOutcome(ctx, &relaycommon.RelayInfo{StreamStatus: stream}, nil))

	timedOut := relaycommon.NewStreamStatus()
	timedOut.MarkCancelled()
	timedOut.SetEndReason(relaycommon.StreamEndReasonScannerErr, types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeChannelTimeout, 504))
	assert.Equal(t, OutcomeFailure, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: timedOut}, nil))

	deadline := relaycommon.NewStreamStatus()
	deadline.SetEndReason(relaycommon.StreamEndReasonClientGone, context.DeadlineExceeded)
	assert.Equal(t, OutcomeFailure, ClassifyRelayOutcome(context.Background(), &relaycommon.RelayInfo{StreamStatus: deadline}, nil))
}

func TestPerformanceWindowIncludesCurrentHour(t *testing.T) {
	now := time.Date(2026, 9, 14, 12, 37, 0, 0, time.UTC)
	start, end := queryWindow(now, 24)
	assert.Equal(t, time.Date(2026, 9, 13, 13, 0, 0, 0, time.UTC).Unix(), start)
	assert.Equal(t, now.Unix(), end)
}

func TestHourlySuccessSeriesWeightsSmallerBuckets(t *testing.T) {
	points := recentSuccessSeries(map[int64]counters{
		3600: {requestCount: 100, successCount: 100},
		3900: {requestCount: 1},
		7200: {requestCount: 1, successCount: 1},
	})
	assert.Equal(t, []SuccessRatePoint{{Ts: 3600, SuccessRate: 99.01}, {Ts: 7200, SuccessRate: 100}}, points)
}

func TestRecentHistoryRejectsOversizedModelLists(t *testing.T) {
	_, err := QuerySummaryAll(24, nil, make([]string, 51)...)
	require.EqualError(t, err, "Invalid parameters")
}

// Terminal task sampling: success/failure counts, end-to-end latency, and
// token throughput only for successful tasks that report tokens.
func TestRecordTaskResultSamplesTerminalTasks(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })
	now := time.Now().Unix()
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusSuccess,
		Group:      "a",
		SubmitTime: now - 120,
		StartTime:  now - 100,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, &relaycommon.TaskInfo{TotalTokens: 5000})
	RecordTaskResult(&model.Task{
		Status:     model.TaskStatusFailure,
		Group:      "a",
		SubmitTime: now - 60,
		FinishTime: now,
		Properties: model.Properties{OriginModelName: "video-model"},
	}, relaycommon.FailTaskInfo("boom"))
	RecordTaskResult(&model.Task{Status: model.TaskStatusSuccess, FinishTime: now}, nil)

	assert.Equal(t, map[bucketKey]counters{
		{model: "video-model", group: "a"}: {
			requestCount:   2,
			successCount:   1,
			totalLatencyMs: 180000,
			outputTokens:   5000,
			generationMs:   100000,
		},
	}, mergedHotBuckets())
}

// Immediate submit results: only successes are sampled, timed from relay start.
func TestRecordImmediateTaskResultSamplesSuccessOnly(t *testing.T) {
	hotBuckets.Clear()
	t.Cleanup(func() { hotBuckets.Clear() })
	info := &relaycommon.RelayInfo{OriginModelName: "image-model", UsingGroup: "a", StartTime: time.Now().Add(-2 * time.Second)}
	RecordImmediateTaskResult(info, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 4096})
	RecordImmediateTaskResult(info, relaycommon.FailTaskInfo("boom"))
	RecordImmediateTaskResult(info, &relaycommon.TaskInfo{Status: model.TaskStatusInProgress})
	RecordImmediateTaskResult(info, nil)

	merged := mergedHotBuckets()
	require.Len(t, merged, 1)
	got := merged[bucketKey{model: "image-model", group: "a"}]
	assert.GreaterOrEqual(t, got.totalLatencyMs, int64(2000))
	assert.Equal(t, counters{
		requestCount:   1,
		successCount:   1,
		totalLatencyMs: got.totalLatencyMs,
		outputTokens:   4096,
		generationMs:   got.totalLatencyMs,
	}, got)
}

func mergedHotBuckets() map[bucketKey]counters {
	merged := map[bucketKey]counters{}
	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		k.bucketTs = 0
		mergeCounters(merged, k, value.(*atomicBucket).snapshot())
		return true
	})
	return merged
}

// TEST_PERF_MYSQL_DSN / TEST_PERF_POSTGRES_DSN optionally run the aggregation
// against isolated real MySQL/PostgreSQL databases.
func TestPerformanceAggregationAndFlush(t *testing.T) {
	for _, dialect := range []struct{ name, env string }{
		{"sqlite", ""}, {"mysql", "TEST_PERF_MYSQL_DSN"}, {"postgres", "TEST_PERF_POSTGRES_DSN"},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			dsn := ""
			if dialect.env != "" {
				dsn = os.Getenv(dialect.env)
				if dsn == "" {
					t.Skip("isolated test database DSN is not configured")
				}
			}
			t.Setenv("SQL_DSN", dsn)
			oldDB, oldPath, oldMaster := model.DB, common.SQLitePath, common.IsMasterNode
			oldType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			common.SQLitePath, common.IsMasterNode = filepath.Join(t.TempDir(), "perf.db"), false
			hotBuckets.Clear()
			t.Cleanup(func() {
				model.DB, common.SQLitePath, common.IsMasterNode = oldDB, oldPath, oldMaster
				common.SetDatabaseTypes(oldType, oldLogType)
				hotBuckets.Clear()
			})
			require.NoError(t, model.InitDB())
			db := model.DB
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			require.NoError(t, db.Migrator().DropTable(&model.PerfMetric{}))
			require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
			versionQuery := "SELECT version()"
			if dialect.name == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)

			now := time.Now()
			start, _ := queryWindow(now, 24)
			hour := now.Unix() - now.Unix()%3600 - 3600
			// Historical counters remain usable without reclassification or migration.
			for _, row := range []model.PerfMetric{
				{ModelName: "test-model", Group: "a", BucketTs: hour, RequestCount: 100, SuccessCount: 100, TotalLatencyMs: 100000, TtftCount: 100, TtftSumMs: 10000, OutputTokens: 200, GenerationMs: 40000},
				{ModelName: "test-model", Group: "inactive", BucketTs: hour, RequestCount: 100},
				{ModelName: "test-model", Group: "a", BucketTs: start - 3600, RequestCount: 100},
			} {
				require.NoError(t, model.UpsertPerfMetric(&row))
			}
			groups := []string{"a", "b"}

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "b", StartTime: now}, types.InitOpenAIError("unknown", 400))
			businessRejected, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			require.NotNil(t, businessRejected.Summary)
			assert.Equal(t, 100.0, businessRejected.Summary.SuccessRate)

			failure := &atomicBucket{}
			failure.add(Sample{LatencyMs: 2000})
			hotBuckets.Store(bucketKey{model: "test-model", group: "b", bucketTs: hour}, failure)
			before, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			require.NotNil(t, before.Summary)
			assert.Equal(t, Summary{SuccessRate: 99.01, AvgLatencyMs: 1009, AvgTps: 5}, *before.Summary)
			assert.Equal(t, start, before.WindowStart)
			require.Len(t, before.Series, 1)
			assert.Equal(t, hour, before.Series[0].Ts)
			assert.InDelta(t, 99.01, before.Series[0].SuccessRate, 0.01)
			require.Len(t, before.Groups, 2)

			summary, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, before.Summary, summary.Summary)
			require.Len(t, summary.Models, 1)
			assert.Equal(t, 99.01, summary.Models[0].SuccessRate)
			assert.Equal(t, 99.01, summary.Models[0].RecentSuccessSeries[0].SuccessRate)
			encoded, err := common.Marshal(summary)
			require.NoError(t, err)
			assert.Contains(t, string(encoded), `"request_count":101`)
			assert.Contains(t, string(encoded), `"success_count":100`)

			flushCompletedBuckets()
			flushCompletedBuckets()
			after, err := Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			assert.Equal(t, before.Series, after.Series)

			RecordRelayResult(context.Background(), &relaycommon.RelayInfo{OriginModelName: "test-model", UsingGroup: "a", StartTime: now}, types.InitOpenAIError("context_length_exceeded", 400))
			after, err = Query(QueryParams{Model: "test-model", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, before.Summary, after.Summary)
			onlyA, err := Query(QueryParams{Model: "test-model", Group: "a", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Equal(t, 100.0, onlyA.Summary.SuccessRate)
			empty, err := Query(QueryParams{Model: "missing", Hours: 24, AllowedGroups: groups})
			require.NoError(t, err)
			assert.Nil(t, empty.Summary)
			assert.Empty(t, empty.Series)

			require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{ModelName: "second-model", Group: "a", BucketTs: hour, RequestCount: 1}))
			combined, err := QuerySummaryAll(24, groups)
			require.NoError(t, err)
			assert.Equal(t, 98.04, combined.Summary.SuccessRate)
			assert.Equal(t, 99.01, combined.Models[0].SuccessRate)

			if dialect.name == "postgres" {
				t.Run("hourly availability merges samples and omits empty hours", func(t *testing.T) {
					const group = "t56-hourly"
					ts := hour - 3*3600
					require.NoError(t, db.Create(&[]model.PerfMetric{
						{ModelName: "t56-a", Group: group, BucketTs: ts, RequestCount: 20, SuccessCount: 20},
						{ModelName: "t56-a", Group: group, BucketTs: ts + 300, RequestCount: 5},
						{ModelName: "t56-b", Group: group, BucketTs: ts + 600, RequestCount: 75, SuccessCount: 30},
						{ModelName: "t56-b", Group: group, BucketTs: ts + 2*3600, RequestCount: 1},
					}).Error)
					detail, err := Query(QueryParams{Model: "t56-a", Hours: 24, AllowedGroups: []string{group}})
					require.NoError(t, err)
					require.Len(t, detail.Groups, 1)
					require.Len(t, detail.Groups[0].Series, 1)
					assert.Equal(t, BucketPoint{Ts: ts, RequestCount: 25, SuccessCount: 20, SuccessRate: 80}, detail.Groups[0].Series[0])

					hours, err := QuerySupplierHours(context.Background())
					require.NoError(t, err)
					overall := hours.Availability(group)
					assert.Equal(t, []HourlyPoint{
						{Ts: ts, RequestCount: 100, SuccessCount: 50, SuccessRate: 50},
						{Ts: ts + 7200, RequestCount: 1},
					}, overall.Series)
					assert.EqualValues(t, 101, overall.RequestCount)
					require.NotNil(t, overall.SuccessRate)
					assert.InDelta(t, 5000.0/101, *overall.SuccessRate, 0.000001)
					assert.Equal(t, overall.RequestCount, hours.ModelAvailability(group, "t56-a").RequestCount+
						hours.ModelAvailability(group, "t56-b").RequestCount)

					summary, err := QuerySummaryAll(24, []string{group}, "t56-a")
					require.NoError(t, err)
					assert.Equal(t, hours.ModelAvailability(group, "t56-a").Series, summary.Availability24h["t56-a"].Series)
				})

				t.Run("live hours reconcile Redis before aggregation", func(t *testing.T) {
					ctx := context.Background()
					server := miniredis.RunT(t)
					client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
					oldRedis, oldEnabled := common.RDB, common.RedisEnabled
					common.RDB, common.RedisEnabled = client, true
					t.Cleanup(func() {
						common.RDB, common.RedisEnabled = oldRedis, oldEnabled
						require.NoError(t, client.Close())
					})

					const name = "t59:model"
					const group = "t59-primary"
					const remote = "t59-remote"
					const hidden = "t59-hidden"
					current := hour + 3600
					require.NoError(t, db.Create(&[]model.PerfMetric{
						{ModelName: name, Group: group, BucketTs: hour, RequestCount: 30, SuccessCount: 27},
						{ModelName: name, Group: group, BucketTs: hour + 300, RequestCount: 5, SuccessCount: 3},
						{ModelName: name, Group: group, BucketTs: hour + 600, RequestCount: 12, SuccessCount: 7},
					}).Error)
					for _, sample := range []struct {
						group                   string
						ts, requests, successes int64
					}{
						{group, hour, 30, 24},      // equal count selects Redis without adding SQL
						{group, hour + 300, 20, 5}, // partial SQL and local flush
						{group, hour + 600, 2, 1},  // larger SQL wins
						{group, current, 25, 10},   // overlaps local samples
						{remote, current, 23, 2},   // samples only on other nodes
						{hidden, current, 100, 100},
					} {
						key := redisBucketKey(bucketKey{model: name, group: sample.group, bucketTs: sample.ts})
						require.NoError(t, client.HSet(ctx, key, "req", sample.requests, "ok", sample.successes).Err())
					}
					for _, ts := range []int64{hour + 300, current} {
						bucket := &atomicBucket{}
						bucket.addCounters(counters{requestCount: 3, successCount: 1})
						key := bucketKey{model: name, group: group, bucketTs: ts}
						hotBuckets.Store(key, bucket)
						t.Cleanup(func() { hotBuckets.Delete(key) })
					}

					for _, mode := range []string{"redis", "disabled", "read failure"} {
						t.Run(mode, func(t *testing.T) {
							common.RedisEnabled = mode != "disabled"
							if mode == "read failure" {
								// A single failed hash read discards all results in the pipeline.
								key := redisBucketKey(bucketKey{model: name, group: group, bucketTs: current})
								require.NoError(t, client.Set(ctx, key, "wrong type", 0).Err())
							}
							// Give each scenario a cold supplier-hours read.
							supplierHoursCache.mu.Lock()
							clear(supplierHoursCache.entries)
							supplierHoursCache.mu.Unlock()

							previousPoint := HourlyPoint{Ts: hour, RequestCount: 50, SuccessCount: 38, SuccessRate: 76}
							currentPoint := HourlyPoint{Ts: current, RequestCount: 3, SuccessCount: 1, SuccessRate: 33.33333333333333}
							primaryCurrent := currentPoint
							if mode == "redis" {
								previousPoint = HourlyPoint{Ts: hour, RequestCount: 62, SuccessCount: 36, SuccessRate: 58.06451612903226}
								primaryCurrent = HourlyPoint{Ts: current, RequestCount: 25, SuccessCount: 10, SuccessRate: 40}
								currentPoint = HourlyPoint{Ts: current, RequestCount: 48, SuccessCount: 12, SuccessRate: 25}
							}

							hours, err := QuerySupplierHours(ctx)
							require.NoError(t, err)
							assert.Equal(t, []HourlyPoint{previousPoint, primaryCurrent}, hours.Availability(group).Series)
							assert.Equal(t, []HourlyPoint{previousPoint, primaryCurrent}, hours.ModelAvailability(group, name).Series)

							allowed := []string{group, remote}
							summary, err := QuerySummaryAll(24, allowed, name)
							require.NoError(t, err)
							assert.Equal(t, []HourlyPoint{previousPoint, currentPoint}, summary.Availability24h[name].Series)
							if mode == "redis" {
								assert.Equal(t, []SuccessRatePoint{{Ts: hour, SuccessRate: 58.06}, {Ts: current, SuccessRate: 25}}, summary.RecentSuccessSeries[name])
							}

							detail, err := Query(QueryParams{Model: name, Hours: 24, AllowedGroups: allowed})
							require.NoError(t, err)
							assert.Equal(t, []BucketPoint{
								{Ts: hour, RequestCount: previousPoint.RequestCount, SuccessCount: previousPoint.SuccessCount, SuccessRate: previousPoint.SuccessRate},
								{Ts: current, RequestCount: currentPoint.RequestCount, SuccessCount: currentPoint.SuccessCount, SuccessRate: currentPoint.SuccessRate},
							}, detail.Series)
							if mode == "redis" {
								require.Len(t, detail.Groups, 2)
								assert.Equal(t, remote, detail.Groups[1].Group)
								assert.Equal(t, []BucketPoint{{Ts: current, RequestCount: 23, SuccessCount: 2, SuccessRate: 8.695652173913043}}, detail.Groups[1].Series)
							} else {
								require.Len(t, detail.Groups, 1)
							}
							assert.EqualValues(t, primaryCurrent.RequestCount, detail.Groups[0].Series[1].RequestCount)
						})
					}
				})
			}

			t.Run("recent models are summarized over their status sample hours", func(t *testing.T) {
				for i := range 26 {
					require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{
						ModelName: "history-model", Group: "a", BucketTs: hour - int64(i+1)*6*3600,
						RequestCount: 1, SuccessCount: 1,
					}))
				}
				for _, row := range []model.PerfMetric{
					{ModelName: "history-model", Group: "a", BucketTs: hour + 60, RequestCount: 100, SuccessCount: 100},
					{ModelName: "history-model", Group: "inactive", BucketTs: hour + 120, RequestCount: 100},
					{ModelName: "history-model", Group: "a", BucketTs: hour + 2*3600, RequestCount: 1},
					{ModelName: "history-idle", Group: "a", BucketTs: hour - 3*24*3600, RequestCount: 1},
					{ModelName: "history-hidden", Group: "inactive", BucketTs: hour - 3*24*3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				require.NoError(t, db.Create(&model.PerfMetric{ModelName: "history-model", Group: "a", BucketTs: hour - 3600}).Error)
				hotFailure := &atomicBucket{}
				hotFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-model", group: "b", bucketTs: hour + 120}, hotFailure)
				hotSuccess := &atomicBucket{}
				hotSuccess.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot", group: "a", bucketTs: hour}, hotSuccess)
				hiddenFailure := &atomicBucket{}
				hiddenFailure.add(Sample{})
				hotBuckets.Store(bucketKey{model: "history-hidden", group: "inactive", bucketTs: hour}, hiddenFailure)

				window, err := QuerySummaryAll(24, groups)
				require.NoError(t, err)
				history, err := QuerySummaryAll(24, groups, "history-model", "history-idle", "history-hidden", "history-hot", "missing")
				require.NoError(t, err)
				assert.Equal(t, window.WindowStart, history.WindowStart)
				summaries := lo.KeyBy(history.Models, func(m ModelSummary) string { return m.ModelName })
				assert.Equal(t, int64(124), summaries["history-model"].RequestCount)
				assert.Equal(t, 99.19, summaries["history-model"].SuccessRate)
				assert.Equal(t, int64(1), summaries["history-idle"].RequestCount)
				assert.Equal(t, 0.0, summaries["history-idle"].SuccessRate)
				assert.NotContains(t, summaries, "history-hidden")
				points := history.RecentSuccessSeries["history-model"]
				require.Len(t, points, 24)
				expected := make([]SuccessRatePoint, 0, 24)
				for i := 23; i > 0; i-- {
					expected = append(expected, SuccessRatePoint{Ts: hour - int64(i)*6*3600, SuccessRate: 100})
				}
				expected = append(expected, SuccessRatePoint{Ts: hour, SuccessRate: 99.01})
				assert.Equal(t, expected, points)
				assert.Equal(t, []SuccessRatePoint{{Ts: hour - 3*24*3600, SuccessRate: 0}}, history.RecentSuccessSeries["history-idle"])
				assert.Equal(t, []SuccessRatePoint{{Ts: hour, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot"])
				assert.Empty(t, history.RecentSuccessSeries["history-hidden"])
				assert.Empty(t, history.RecentSuccessSeries["missing"])

				denied, err := QuerySummaryAll(24, []string{}, "history-model", "history-hidden")
				require.NoError(t, err)
				assert.Empty(t, denied.RecentSuccessSeries)
				flushCompletedBuckets()
				persisted, err := QuerySummaryAll(24, groups, "history-model", "history-hot")
				require.NoError(t, err)
				assert.Equal(t, points, persisted.RecentSuccessSeries["history-model"])
				assert.Equal(t, history.RecentSuccessSeries["history-hot"], persisted.RecentSuccessSeries["history-hot"])
			})

			t.Run("recent history stops at the 7 day boundary even with fewer than 24 samples", func(t *testing.T) {
				historyStart, _ := queryWindow(now, 7*24)
				for _, row := range []model.PerfMetric{
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart, RequestCount: 1, SuccessCount: 1},
					{ModelName: "history-boundary", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
					{ModelName: "history-expired", Group: "a", BucketTs: historyStart - 3600, RequestCount: 1},
				} {
					require.NoError(t, model.UpsertPerfMetric(&row))
				}
				hotExpired := &atomicBucket{}
				hotExpired.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-expired", group: "a", bucketTs: historyStart - 3600}, hotExpired)
				hotBoundary := &atomicBucket{}
				hotBoundary.add(Sample{Success: true})
				hotBuckets.Store(bucketKey{model: "history-hot-boundary", group: "a", bucketTs: historyStart}, hotBoundary)

				history, err := QuerySummaryAll(24, groups, "history-boundary", "history-expired", "history-hot-expired", "history-hot-boundary")
				require.NoError(t, err)
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-boundary"])
				assert.Equal(t, []SuccessRatePoint{{Ts: historyStart, SuccessRate: 100}}, history.RecentSuccessSeries["history-hot-boundary"])
				assert.Empty(t, history.RecentSuccessSeries["history-expired"])
				assert.Empty(t, history.RecentSuccessSeries["history-hot-expired"])
			})
		})
	}
}

func TestPostgresDailyUptimeAndCacheHitRate(t *testing.T) {
	dsn := os.Getenv("TEST_PERF_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_PERF_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	oldDB := model.DB
	oldType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB = db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, oldLogType)
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetDatabaseTypes(oldType, oldLogType)
		hotBuckets.Clear()
		require.NoError(t, sqlDB.Close())
	})
	ctx := context.Background()
	var version string
	require.NoError(t, db.Raw("SELECT version()").Scan(&version).Error)
	t.Log(version)
	require.NoError(t, db.AutoMigrate(&model.PerfMetric{}, &model.PerfMetricDaily{}))
	upgrade := db.Begin()
	require.NoError(t, upgrade.Error)
	require.NoError(t, upgrade.Migrator().DropColumn(&model.PerfMetric{}, "CachedTokens"))
	require.NoError(t, upgrade.Migrator().DropColumn(&model.PerfMetric{}, "PromptTokens"))
	require.NoError(t, upgrade.Exec("INSERT INTO perf_metrics (model_name, \"group\", bucket_ts, request_count) VALUES (?, ?, ?, ?)", "t38-legacy", "a", -38, 21).Error)
	for range 2 {
		require.NoError(t, upgrade.AutoMigrate(&model.PerfMetric{}, &model.PerfMetricDaily{}))
	}
	var legacy model.PerfMetric
	require.NoError(t, upgrade.Where("model_name = ?", "t38-legacy").Take(&legacy).Error)
	assert.EqualValues(t, 21, legacy.RequestCount)
	assert.Zero(t, legacy.PromptTokens)
	assert.Zero(t, legacy.CachedTokens)
	assert.True(t, upgrade.Migrator().HasIndex(&model.PerfMetric{}, "idx_perf_model_group_bucket"))
	require.NoError(t, upgrade.Rollback().Error)

	t.Run("three protocol usage fixtures reach supplier query", func(t *testing.T) {
		hotBuckets.Clear()
		hour := bucketStart(time.Now().Unix())
		for _, tc := range []struct {
			group string
			usage *dto.BillingUsage
			want  float64
		}{
			{"openai", dto.NewOpenAIChatBillingUsage(&dto.Usage{PromptTokens: 100, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 25}}), 0.25},
			{"claude", dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{InputTokens: 40, CacheReadInputTokens: 40, CacheCreationInputTokens: 20}), 0.4},
			{"gemini", dto.NewGeminiChatBillingUsage(&dto.GeminiUsageMetadata{PromptTokenCount: 100, CachedContentTokenCount: 60}), 0.6},
		} {
			usage, ok := tc.usage.CanonicalUsage()
			require.True(t, ok)
			info := &relaycommon.RelayInfo{OriginModelName: "t38-cache", UsingGroup: tc.group, StartTime: time.Now()}
			info.SetPerformanceInputUsage(usage, usage.UsageSemantic == dto.BillingUsageSemanticAnthropic)
			RecordRelayResult(ctx, info, nil)
		}
		Record(Sample{Model: "t38-cache", Group: "missing", Success: true})
		// Move the live buckets to a completed hour to exercise the actual flush.
		completed := make(map[bucketKey]*atomicBucket)
		hotBuckets.Range(func(key, val any) bool {
			k := key.(bucketKey)
			k.bucketTs = hour - 3600
			completed[k] = val.(*atomicBucket)
			return true
		})
		hotBuckets.Clear()
		for key, bucket := range completed {
			hotBuckets.Store(key, bucket)
		}
		flushCompletedBuckets()
		summaries, err := QuerySupplierSummaries(ctx, hour-3600, hour)
		require.NoError(t, err)
		for group, want := range map[string]float64{"openai": 0.25, "claude": 0.4, "gemini": 0.6} {
			summary := summaries[SupplierKey{Model: "t38-cache", Group: group}]
			require.NotNil(t, summary.CacheHitRate, "group %s", group)
			assert.Equal(t, want, *summary.CacheHitRate)
		}
		assert.Nil(t, summaries[SupplierKey{Model: "t38-cache", Group: "missing"}].CacheHitRate)
	})

	today := siteDay(time.Now())
	yesterday := today.AddDate(0, 0, -1)
	date := yesterday.Format(time.DateOnly)
	first := today.AddDate(0, 0, -30).Format(time.DateOnly)
	require.NoError(t, db.Where("date >= ? AND date < ?", first, today.Format(time.DateOnly)).Delete(&model.PerfMetricDaily{}).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("date >= ? AND date < ?", first, today.Format(time.DateOnly)).Delete(&model.PerfMetricDaily{}).Error)
		assert.NoError(t, db.Where("model_name LIKE ?", "t38-%").Delete(&model.PerfMetric{}).Error)
	})
	assert.Equal(t, 16, yesterday.UTC().Hour())
	hotBuckets.Clear()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	info := &relaycommon.RelayInfo{OriginModelName: "t38-uptime", UsingGroup: "t38-supplier", StartTime: time.Now()}
	RecordRelayResult(canceled, info, types.NewError(context.Canceled, types.ErrorCodeDoRequestFailed))
	RecordRelayResult(ctx, info, types.NewErrorWithStatusCode(errors.New("rate limited"), types.ErrorCodeInvalidRequest, 429))
	RecordRelayResult(ctx, info, types.NewError(errors.New("quota"), types.ErrorCodeInsufficientUserQuota))
	RecordRelayResult(ctx, info, types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeChannelTimeout, 504))
	recorded := mergedHotBuckets()[bucketKey{model: info.OriginModelName, group: "t38-supplier"}]
	assert.EqualValues(t, 1, recorded.requestCount)
	assert.Zero(t, recorded.successCount)
	for _, entry := range []struct {
		bucket         time.Time
		count, success int64
	}{
		{yesterday.Add(-2 * 24 * time.Hour), 5, 0},
		{yesterday.Add(-time.Hour), 200, 200},
		{yesterday, 19, 19},
		{today.Add(-time.Hour), recorded.requestCount, recorded.successCount},
		{today, 200, 0},
	} {
		require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{
			ModelName: info.OriginModelName, Group: "t38-supplier", BucketTs: entry.bucket.Unix(), RequestCount: entry.count, SuccessCount: entry.success,
		}))
	}

	lock := db.Begin()
	require.NoError(t, lock.Error)
	t.Cleanup(func() { _ = lock.Rollback() })
	lockDate := yesterday.Year()*10000 + int(yesterday.Month())*100 + yesterday.Day()
	require.NoError(t, lock.Exec("SELECT pg_advisory_xact_lock(?, ?)", 0x504d4431, lockDate).Error)
	type attempt struct {
		done bool
		err  error
	}
	outcomes := make(chan attempt, 2)
	for range 2 {
		go func() {
			done, err := model.RollupPerfMetricDate(ctx, yesterday)
			outcomes <- attempt{done, err}
		}()
	}
	for range 2 {
		outcome := <-outcomes
		require.NoError(t, outcome.err)
		assert.False(t, outcome.done)
	}
	require.NoError(t, lock.Rollback().Error)
	done, err := model.RollupPerfMetricDate(ctx, yesterday)
	require.NoError(t, err)
	assert.True(t, done)
	// New hourly writes cannot change an already completed day's totals.
	require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{ModelName: info.OriginModelName, Group: "t38-supplier", BucketTs: yesterday.Unix(), RequestCount: 10}))
	done, err = rollupCompletedDays(ctx, today.Add(time.Hour), today, true, 3600, 5*time.Minute)
	require.NoError(t, err)
	assert.True(t, done)
	dates, err := model.CompletedPerfMetricDates(ctx, today.Location().String(), first, today.Format(time.DateOnly))
	require.NoError(t, err)
	assert.Len(t, dates, 30)
	var daily model.PerfMetricDaily
	require.NoError(t, db.Where("date = ? AND model_name = ?", date, info.OriginModelName).Take(&daily).Error)
	assert.EqualValues(t, 19, daily.SuccessCount)
	assert.EqualValues(t, 1, daily.FailureCount)
	assert.EqualValues(t, 20, daily.SampleCount)
	result, err := QueryUptime(ctx, info.OriginModelName, 1, []string{"t38-supplier", "missing"})
	require.NoError(t, err)
	require.NotNil(t, result.Overall[0].UptimeRate)
	assert.Equal(t, 0.95, *result.Overall[0].UptimeRate)
	assert.True(t, result.Groups["missing"][0].Insufficient)
	assert.Nil(t, result.Groups["missing"][0].UptimeRate)
	rate, err := SupplierUptime7Days(ctx, "t38-supplier")
	require.NoError(t, err)
	require.NotNil(t, rate)
	assert.Equal(t, 219.0/225, *rate)
	assert.Equal(t, map[string]float64{"t38-supplier": 219.0 / 225}, result.GroupUptime7Days)

	// The cached rows serve different chart windows even with no usable SQL context.
	warm, err := QueryUptime(canceled, info.OriginModelName, 7, []string{"t38-supplier", "missing"})
	require.NoError(t, err)
	assert.Equal(t, result.GroupUptime7Days, warm.GroupUptime7Days)
	assert.EqualValues(t, 5, warm.Groups["t38-supplier"][4].SampleCount)
	assert.True(t, warm.Groups["t38-supplier"][4].Insufficient)
	assert.Nil(t, warm.Groups["t38-supplier"][4].UptimeRate)
	assert.NotEqual(t, 219.0/220, warm.GroupUptime7Days["t38-supplier"])
	t.Logf("weekly availability %d/%d = %.6f, excluding low-sample dates = %.6f", 219, 225, *rate, 219.0/220)

	oldDate := today.AddDate(0, 0, -401)
	require.NoError(t, db.Create(&model.PerfMetricDaily{Date: oldDate.Format(time.DateOnly), Timezone: today.Location().String(), ModelName: "t38-expired", Group: "a"}).Error)
	require.NoError(t, model.UpsertPerfMetric(&model.PerfMetric{ModelName: "t38-expired", Group: "a", BucketTs: oldDate.Unix(), RequestCount: 1}))
	cleanupExpiredDailyMetrics(today)
	cleanupExpiredMetrics(35)
	for _, table := range []any{&model.PerfMetric{}, &model.PerfMetricDaily{}} {
		var rows int64
		require.NoError(t, db.Model(table).Where("model_name = ?", "t38-expired").Count(&rows).Error)
		assert.Zero(t, rows)
	}
	assert.EqualValues(t, 35, perf_metrics_setting.GetSetting().RetentionDays)

	explain := db.Begin()
	require.NoError(t, explain.Error)
	defer explain.Rollback()
	start := today.AddDate(0, 0, -2).Unix()
	require.NoError(t, explain.Exec(`INSERT INTO perf_metrics (model_name, "group", bucket_ts, request_count, success_count)
		SELECT 't38-explain-' || pair, 'a', ? + hour * 3600, 20, 19
		FROM generate_series(1, 1000) AS pair CROSS JOIN generate_series(0, 23) AS hour`, start).Error)
	require.NoError(t, explain.Exec("ANALYZE perf_metrics").Error)
	var plan []string
	require.NoError(t, explain.Raw(`EXPLAIN (ANALYZE, BUFFERS)
		SELECT model_name, "group", SUM(success_count), SUM(request_count) FROM perf_metrics
		WHERE bucket_ts >= ? AND bucket_ts < ? GROUP BY model_name, "group"`, start, start+86400).Scan(&plan).Error)
	t.Logf("rollup EXPLAIN:\n%s", strings.Join(plan, "\n"))
}
