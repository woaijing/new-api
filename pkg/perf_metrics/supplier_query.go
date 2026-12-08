package perfmetrics

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
)

type SupplierKey struct {
	Model string
	Group string
}

type SupplierSummary struct {
	RequestCount int64
	SuccessRate  float64
	AvgTtftMs    int64
	AvgLatencyMs int64
	AvgTps       float64
	CacheHitRate *float64
}

type liveSupplierBucket struct {
	local counters
	redis counters
}

// QuerySupplierSummaries merges a bucket-aligned window in one SQL query.
// Redis and SQL plus local memory are overlapping views of each bucket.
func QuerySupplierSummaries(ctx context.Context, startTs, endTs int64) (map[SupplierKey]SupplierSummary, error) {
	const maxPairs = 20_000

	live := make(map[bucketKey]liveSupplierBucket)
	var overflow bool
	hotBuckets.Range(func(key, value any) bool {
		k := key.(bucketKey)
		if k.bucketTs >= startTs && k.bucketTs <= endTs && len(k.model) <= 512 && len(k.group) <= 256 {
			if sample := value.(*atomicBucket).snapshot(); sample.requestCount > 0 {
				if len(live) == maxLiveBuckets {
					overflow = true
					return false
				}
				live[k] = liveSupplierBucket{local: sample}
			}
		}
		return ctx.Err() == nil
	})
	if overflow {
		return nil, fmt.Errorf("supplier metrics exceed %d live buckets", maxLiveBuckets)
	}
	redisBuckets, err := readRedisPerfBuckets(ctx, startTs, endTs, "", "", nil)
	if err != nil {
		return nil, err
	}
	for key, value := range redisBuckets {
		bucket, exists := live[key]
		if !exists && len(live) == maxLiveBuckets {
			return nil, fmt.Errorf("supplier metrics exceed %d live buckets", maxLiveBuckets)
		}
		bucket.redis = value
		live[key] = bucket
	}

	totals := make(map[bucketKey]counters)
	rows, err := model.DB.WithContext(ctx).Model(&model.PerfMetric{}).
		Where("bucket_ts >= ? AND bucket_ts <= ?", startTs, endTs).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var row model.PerfMetric
		if err := model.DB.ScanRows(rows, &row); err != nil {
			return nil, err
		}
		key := bucketKey{model: row.ModelName, group: row.Group, bucketTs: row.BucketTs}
		bucket := live[key]
		delete(live, key)
		value := bucket.local
		value.requestCount += row.RequestCount
		value.successCount += row.SuccessCount
		value.totalLatencyMs += row.TotalLatencyMs
		value.ttftSumMs += row.TtftSumMs
		value.ttftCount += row.TtftCount
		value.promptTokens += row.PromptTokens
		value.cachedTokens += row.CachedTokens
		value.outputTokens += row.OutputTokens
		value.generationMs += row.GenerationMs
		if bucket.redis.requestCount > 0 && bucket.redis.requestCount >= value.requestCount {
			value = bucket.redis
		}
		mergeCounters(totals, bucketKey{model: key.model, group: key.group}, value)
		if len(totals) > maxPairs {
			return nil, fmt.Errorf("supplier metrics exceed %d model/group pairs", maxPairs)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for key, bucket := range live {
		value := bucket.local
		if bucket.redis.requestCount >= value.requestCount {
			value = bucket.redis
		}
		mergeCounters(totals, bucketKey{model: key.model, group: key.group}, value)
		if len(totals) > maxPairs {
			return nil, fmt.Errorf("supplier metrics exceed %d model/group pairs", maxPairs)
		}
	}

	result := make(map[SupplierKey]SupplierSummary, len(totals))
	for key, total := range totals {
		if total.requestCount <= 0 {
			continue
		}
		result[SupplierKey{Model: key.model, Group: key.group}] = SupplierSummary{
			RequestCount: total.requestCount,
			SuccessRate:  min(1, max(0, float64(total.successCount)/float64(total.requestCount))),
			AvgTtftMs:    avg(total.ttftSumMs, total.ttftCount),
			AvgLatencyMs: avg(total.totalLatencyMs, total.requestCount),
			AvgTps:       avgTps(total),
			CacheHitRate: sampleRatio(total.cachedTokens, total.promptTokens),
		}
	}
	return result, nil
}

const maxLiveBuckets = 650_000

// readRedisPerfBuckets discovers live bucket keys once and pipelines their hash reads.
func readRedisPerfBuckets(ctx context.Context, start, end int64, modelName, group string, allowedGroups map[string]struct{}) (map[bucketKey]counters, error) {
	if !common.RedisEnabled || common.RDB == nil || start > end || (allowedGroups != nil && len(allowedGroups) == 0) {
		return nil, nil
	}
	const scanCount = 512
	var colonGroups []string
	for name := range setting.GetUserUsableGroupsCopy() {
		if strings.Contains(name, ":") {
			colonGroups = append(colonGroups, name)
		}
	}

	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	pending := make(map[bucketKey]func() map[string]string)
	var cursor uint64
	for {
		keys, next, err := common.RDB.Scan(ctx, cursor, "perf:*", scanCount).Result()
		if err != nil {
			return nil, err
		}
		for _, raw := range keys {
			separator := strings.LastIndexByte(raw, ':')
			if separator <= len("perf:") {
				continue
			}
			ts, err := strconv.ParseInt(raw[separator+1:], 10, 64)
			if err != nil || ts < start || ts > end {
				continue
			}
			pair := raw[len("perf:"):separator]
			split := strings.LastIndexByte(pair, ':')
			if split <= 0 {
				continue
			}
			for _, name := range colonGroups {
				if candidate := len(pair) - len(name) - 1; candidate > 0 && candidate < split && strings.HasSuffix(pair, ":"+name) {
					split = candidate
				}
			}
			key := bucketKey{model: pair[:split], group: pair[split+1:], bucketTs: ts}
			if len(key.model) > 512 || len(key.group) > 256 || (modelName != "" && key.model != modelName) || (group != "" && key.group != group) {
				continue
			}
			if _, allowed := allowedGroups[key.group]; allowedGroups != nil && !allowed {
				continue
			}
			if _, exists := pending[key]; exists {
				continue
			}
			if len(pending) == maxLiveBuckets {
				return nil, fmt.Errorf("supplier metrics exceed %d live buckets", maxLiveBuckets)
			}
			pending[key] = pipe.HGetAll(ctx, raw).Val
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}

	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	buckets := make(map[bucketKey]counters)
	for key, values := range pending {
		if value := redisCounters(values()); value.requestCount > 0 {
			buckets[key] = value
		}
	}
	return buckets, nil
}

// mergeRedisLiveHours reconciles overlapping SQL, local and Redis views before
// aggregating by hour, so smaller configured bucket sizes remain independent.
func mergeRedisLiveHours(ctx context.Context, merged map[bucketKey]counters, start, end int64, modelName, group string, allowedGroups map[string]struct{}) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	buckets, err := readRedisPerfBuckets(ctx, max(start, hourStart(end)-3600), end, modelName, group, allowedGroups)
	if err != nil {
		common.SysError(common.LogText("failed to read live performance metrics from Redis: %s", err.Error()))
		return
	}
	for key, value := range buckets {
		if value.requestCount >= merged[key].requestCount {
			merged[key] = value
		}
	}
}
