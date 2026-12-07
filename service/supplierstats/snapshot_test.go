package supplierstats

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSupplierProfilesAndSnapshots(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is required")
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
	require.NoError(t, db.AutoMigrate(&model.PerfMetric{}, &model.Option{}, &model.SystemTask{}, &model.Supplier{}))
	oldDB, oldOptions := model.DB, common.OptionMap
	model.DB, common.OptionMap = db, make(map[string]string)
	t.Cleanup(func() { model.DB, common.OptionMap = oldDB, oldOptions })

	t.Run("profiles", func(t *testing.T) {
		oldDBForProfiles := model.DB
		db := db.Begin()
		require.NoError(t, db.Error)
		model.DB = db
		t.Cleanup(func() {
			model.DB = oldDBForProfiles
			assert.NoError(t, db.Rollback().Error)
		})
		oldGroups := setting.UserUsableGroups2JSONString()
		t.Cleanup(func() { assert.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups)) })
		require.NoError(t, model.UpdateOption("UserUsableGroups", `{"default":"Default","vip":"VIP"}`))
		key := supplier_setting.ProfilesOption
		require.NoError(t, supplier_setting.LoadProfiles("{}"))
		t.Cleanup(func() {
			assert.NoError(t, supplier_setting.LoadProfiles("{}"))
		})
		assert.Equal(t, supplier_setting.Profile{}, supplier_setting.GetProfile("default"))
		assert.JSONEq(t, "{}", config.GlobalConfig.ExportAllConfigs()[key])

		payload := `{"default":{"icon":"OpenAI.Color","tags":["fast"],"sort":2},"vip":{"display_name":"VIP Supplier","icon":"https://example.com/icon.png","hidden":true}}`
		require.NoError(t, model.UpdateOption(key, payload))
		var stored model.Option
		require.NoError(t, db.First(&stored, "key = ?", key).Error)
		assert.JSONEq(t, payload, stored.Value)
		require.NoError(t, supplier_setting.LoadProfiles("{}"))
		require.NoError(t, model.LoadOptionsFromDatabase())
		assert.Equal(t, "VIP Supplier", supplier_setting.GetProfile("vip").DisplayName)
		assert.True(t, supplier_setting.GetProfile("vip").Hidden)
		assert.Equal(t, "default", supplier_setting.GetProfile("default").DisplayName)

		copies := supplier_setting.GetProfiles()
		copies["default"].Tags[0] = "changed"
		delete(copies, "vip")
		supplier_setting.GetProfile("default").Tags[0] = "also changed"
		assert.Equal(t, []string{"fast"}, supplier_setting.GetProfile("default").Tags)
		assert.Len(t, supplier_setting.GetProfiles(), 2)

		for name, input := range map[string]string{
			"group":        `{"missing-t05-group":{}}`,
			"icon scheme":  `{"default":{"icon":"javascript:alert(1)"}}`,
			"icon URL":     `{"default":{"icon":"https:///image.png"}}`,
			"unknown icon": `{"default":{"icon":"ImaginarySupplierIcon"}}`,
			"icon syntax":  `{"default":{"icon":"no/such/icon"}}`,
			"name":         fmt.Sprintf(`{"default":{"display_name":%q}}`, strings.Repeat("名", 129)),
			"description":  fmt.Sprintf(`{"default":{"description":%q}}`, strings.Repeat("文", 1025)),
			"JSON":         `{"default":`,
		} {
			t.Run(name, func(t *testing.T) {
				require.Error(t, model.UpdateOption(key, input))
				require.NoError(t, db.First(&stored, "key = ?", key).Error)
				assert.JSONEq(t, payload, stored.Value)
				assert.Len(t, supplier_setting.GetProfiles(), 2)
			})
		}

		require.NoError(t, model.UpdateOption("UserUsableGroups", `{"default":"Default"}`))
		require.NoError(t, supplier_setting.LoadProfiles("{}"))
		require.NoError(t, model.LoadOptionsFromDatabase())
		assert.Equal(t, []string{"fast"}, supplier_setting.GetProfile("default").Tags)
		assert.Equal(t, supplier_setting.Profile{}, supplier_setting.GetProfile("vip"))
		assert.Len(t, supplier_setting.GetProfiles(), 1)
		require.NoError(t, db.First(&stored, "key = ?", key).Error)
		assert.JSONEq(t, payload, stored.Value)

		require.NoError(t, model.UpdateOption(key, "{}"))
		assert.Empty(t, supplier_setting.GetProfiles())
		assert.Equal(t, supplier_setting.Profile{}, supplier_setting.GetProfile("default"))
	})

	t.Run("snapshots", func(t *testing.T) {
		redisServer := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
		oldRedis, oldClient := common.RedisEnabled, common.RDB
		common.RedisEnabled, common.RDB = true, client
		t.Cleanup(func() {
			common.RedisEnabled, common.RDB = oldRedis, oldClient
			assert.NoError(t, client.Close())
			current.Store(nil)
		})

		ctx := context.Background()
		now := time.Now()
		bucket := now.Truncate(time.Hour).Unix()
		const streamModel = "t05:stream"
		const nonstreamModel = "t05:nonstream"
		const failedModel = "t05:failed"
		modelNames := []string{streamModel, nonstreamModel, failedModel}
		require.NoError(t, db.Where("model_name IN ?", modelNames).Delete(&model.PerfMetric{}).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Where("model_name IN ?", modelNames).Delete(&model.PerfMetric{}).Error)
		})
		require.NoError(t, db.Create(&model.PerfMetric{
			ModelName: streamModel, Group: "default", BucketTs: bucket - 3600,
			RequestCount: 1, SuccessCount: 1, TotalLatencyMs: 1000,
			TtftSumMs: 300, TtftCount: 1, OutputTokens: 20, GenerationMs: 500,
			PromptTokens: 40, CachedTokens: 10,
		}).Error)
		perfmetrics.Record(perfmetrics.Sample{
			Model: streamModel, Group: "default", LatencyMs: 3000, TtftMs: 100,
			HasTtft: true, Success: true, OutputTokens: 40, GenerationMs: 1500,
			PromptTokens: 20, CachedTokens: 5,
		})
		redisKey := func(name string) string { return fmt.Sprintf("perf:%s:default:%d", name, bucket) }
		require.Eventually(t, func() bool {
			return client.HGet(ctx, redisKey(streamModel), "req").Val() == "1"
		}, time.Second, time.Millisecond)
		assert.Equal(t, "20", client.HGet(ctx, redisKey(streamModel), "prompt").Val())
		assert.Equal(t, "5", client.HGet(ctx, redisKey(streamModel), "cached").Val())
		// Add a second node's sample to the shared view of the current bucket.
		require.NoError(t, client.HSet(ctx, redisKey(streamModel), "req", 2, "lat", 4000, "prompt", 60, "cached", 40).Err())
		require.NoError(t, client.HSet(ctx, redisKey(nonstreamModel), "req", 1, "ok", 1, "lat", 400, "out", 8, "gen_ms", 400).Err())
		require.NoError(t, db.Create(&model.PerfMetric{
			ModelName: failedModel, Group: "default", BucketTs: bucket - 3600,
			RequestCount: 1, SuccessCount: 1, TotalLatencyMs: 800,
		}).Error)
		require.NoError(t, refresh(ctx, now, time.Hour))
		healthy, ok := Get(failedModel, "default")
		require.True(t, ok)
		require.Equal(t, 1.0, healthy.SuccessRate)

		perfmetrics.RecordRelayAttempt(ctx, &relaycommon.RelayInfo{
			OriginModelName: failedModel, UsingGroup: "default",
		}, types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeChannelTimeout, 504),
			now.Add(-800*time.Millisecond), now)
		require.Eventually(t, func() bool {
			return client.HGet(ctx, redisKey(failedModel), "req").Val() == "1"
		}, time.Second, time.Millisecond)

		require.NoError(t, refresh(ctx, now, time.Hour))
		seconds := now.Unix() - bucket + 3600
		cacheHitRate := 0.5
		for _, tc := range []struct {
			model string
			stats Stats
		}{
			{streamModel, Stats{3, 2.0 / 3, 200, 1666, 30, seconds, &cacheHitRate}},
			{nonstreamModel, Stats{1, 1, 0, 400, 20, seconds, nil}},
			{failedModel, Stats{2, 0.5, 0, 800, 0, seconds, nil}},
			{"t05:missing", Stats{}},
		} {
			t.Run(tc.model, func(t *testing.T) {
				got, ok := Get(tc.model, "default")
				assert.Equal(t, tc.stats.RequestCount > 0, ok)
				assert.Equal(t, tc.stats, got)
			})
		}

		before := SnapshotAge()
		timestamp := current.Load().updatedAt
		brokenKey := redisKey("t05:broken")
		require.NoError(t, client.Set(ctx, brokenKey, "wrong-type", 0).Err())
		require.ErrorContains(t, refresh(ctx, now, time.Hour), "WRONGTYPE")
		require.NoError(t, client.Del(ctx, brokenKey).Err())
		assert.Equal(t, timestamp, current.Load().updatedAt)
		assert.Greater(t, SnapshotAge(), before)
		old, ok := Get(streamModel, "default")
		require.True(t, ok)
		require.EqualValues(t, 3, old.RequestCount)

		var sqlQueries atomic.Int64
		const rowProbe = "t05:row_probe"
		const queryProbe = "t05:query_probe"
		entered, release := make(chan struct{}), make(chan struct{})
		require.NoError(t, db.Callback().Row().Before("gorm:row").Register(rowProbe, func(*gorm.DB) {
			sqlQueries.Add(1)
			close(entered)
			<-release
		}))
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(queryProbe, func(*gorm.DB) {
			sqlQueries.Add(1)
		}))
		t.Cleanup(func() { _ = supplier_setting.LoadProfiles("{}") })
		require.NoError(t, supplier_setting.LoadProfiles(`{"default":{"display_name":"Reads from memory"}}`))
		done := make(chan error, 1)
		go func() { done <- refresh(ctx, now, time.Hour) }()
		select {
		case <-entered:
		case err := <-done:
			t.Fatalf("refresh returned before executing SQL: %v", err)
		}
		var readers, enteredReaders sync.WaitGroup
		readDuringPublication := make(chan struct{})
		enteredReaders.Add(8)
		for range 8 {
			readers.Go(func() {
				got, ok := Get(streamModel, "default")
				assert.True(t, ok)
				assert.Equal(t, old, got)
				assert.Equal(t, "Reads from memory", supplier_setting.GetProfile("default").DisplayName)
				enteredReaders.Done()
				<-readDuringPublication
				got, ok = Get(streamModel, "default")
				assert.True(t, ok)
				assert.Equal(t, old, got)
			})
		}
		enteredReaders.Wait()
		close(release)
		close(readDuringPublication)
		readers.Wait()
		require.NoError(t, <-done)
		assert.EqualValues(t, 1, sqlQueries.Load())
		require.NoError(t, db.Callback().Row().Remove(rowProbe))
		require.NoError(t, db.Callback().Query().Remove(queryProbe))

		const enabledOption = supplier_setting.PerfMetricsEnabledOption
		t.Cleanup(func() {
			assert.NoError(t, model.UpdateOption(enabledOption, "true"))
			assert.NoError(t, db.Delete(&model.Option{}, "key = ?", enabledOption).Error)
		})
		require.NoError(t, model.UpdateOption(enabledOption, "false"))
		_, ok = Get(streamModel, "default")
		assert.False(t, ok)
		require.NoError(t, refresh(ctx, now, time.Hour))
		assert.Empty(t, current.Load().stats)
	})
}
