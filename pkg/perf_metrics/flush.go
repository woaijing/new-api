package perfmetrics

import (
	"context"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
)

func flushLoop() {
	var completedDay time.Time
	for {
		common.OptionMapRWMutex.RLock()
		interval := time.Duration(perf_metrics_setting.GetFlushIntervalMinutes()) * time.Minute
		settings := perf_metrics_setting.GetSetting()
		bucketSeconds := perf_metrics_setting.GetBucketSeconds()
		common.OptionMapRWMutex.RUnlock()
		if settings.Enabled {
			flushed := flushCompletedBuckets()
			now := time.Now()
			today := siteDay(now)
			if flushed && !sameSiteDay(completedDay, today) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				backfill := completedDay.IsZero() || completedDay.Location().String() != today.Location().String() ||
					!sameSiteDay(completedDay.AddDate(0, 0, 1), today)
				done, err := rollupCompletedDays(ctx, now, today, backfill, bucketSeconds, interval)
				cancel()
				if err != nil {
					common.SysError("failed to roll up daily performance metrics: " + err.Error())
				} else if done && cleanupExpiredDailyMetrics(today) {
					completedDay = today
				}
			}
			cleanupExpiredMetrics(settings.RetentionDays)
		}
		time.Sleep(interval)
	}
}

func cleanupExpiredDailyMetrics(today time.Time) bool {
	cutoff := today.AddDate(0, 0, -400).Format(time.DateOnly)
	if err := model.DB.Where("date < ?", cutoff).Delete(&model.PerfMetricDaily{}).Error; err != nil {
		common.SysError("failed to clean up daily performance metrics: " + err.Error())
		return false
	}
	return true
}

func flushCompletedBuckets() bool {
	flushed := true
	currentBucket := bucketStart(time.Now().Unix())
	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		if k.bucketTs >= currentBucket {
			return true
		}

		bucket := value.(*atomicBucket)
		drained := bucket.drain()
		if drained.requestCount == 0 {
			deleteOldEmptyBucket(k, key)
			return true
		}

		err := model.UpsertPerfMetric(&model.PerfMetric{
			ModelName:      k.model,
			Group:          k.group,
			BucketTs:       k.bucketTs,
			RequestCount:   drained.requestCount,
			SuccessCount:   drained.successCount,
			TotalLatencyMs: drained.totalLatencyMs,
			TtftSumMs:      drained.ttftSumMs,
			TtftCount:      drained.ttftCount,
			OutputTokens:   drained.outputTokens,
			PromptTokens:   drained.promptTokens,
			CachedTokens:   drained.cachedTokens,
			GenerationMs:   drained.generationMs,
		})
		if err != nil {
			flushed = false
			bucket.addCounters(drained)
			common.SysError(common.LogText("failed to flush perf metric bucket model=%s group=%s bucket=%d: %s", k.model, k.group, k.bucketTs, err.Error()))
			return true
		}

		deleteOldEmptyBucket(k, key)
		return true
	})
	return flushed
}

func deleteOldEmptyBucket(k bucketKey, rawKey any) {
	if k.bucketTs < bucketStart(time.Now().Add(-24*time.Hour).Unix()) {
		hotBuckets.Delete(rawKey)
	}
}

func cleanupExpiredMetrics(retentionDays int) {
	if retentionDays <= 0 {
		return
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	if err := model.DeletePerfMetricsBefore(cutoff); err != nil {
		common.SysError(common.LogText("failed to cleanup expired perf metrics: %s", err.Error()))
	}
}

func redisCounters(values map[string]string) counters {
	return counters{
		requestCount:   parseRedisInt(values["req"]),
		successCount:   parseRedisInt(values["ok"]),
		totalLatencyMs: parseRedisInt(values["lat"]),
		ttftSumMs:      parseRedisInt(values["ttft"]),
		ttftCount:      parseRedisInt(values["ttft_n"]),
		outputTokens:   parseRedisInt(values["out"]),
		promptTokens:   parseRedisInt(values["prompt"]),
		cachedTokens:   parseRedisInt(values["cached"]),
		generationMs:   parseRedisInt(values["gen_ms"]),
	}
}

func parseRedisInt(value string) int64 {
	if value == "" {
		return 0
	}
	parsed, _ := strconv.ParseInt(value, 10, 64)
	return parsed
}
