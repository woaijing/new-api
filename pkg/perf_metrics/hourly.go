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
package perfmetrics

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"golang.org/x/sync/singleflight"
)

type HourlyPoint struct {
	Ts           int64   `json:"ts"`
	RequestCount int64   `json:"request_count"`
	SuccessCount int64   `json:"success_count"`
	SuccessRate  float64 `json:"success_rate"`
}

type HourlyAvailability struct {
	WindowStart  int64         `json:"window_start"`
	WindowEnd    int64         `json:"window_end"`
	MinSamples   int64         `json:"min_samples"`
	RequestCount int64         `json:"request_count"`
	SuccessRate  *float64      `json:"success_rate"`
	Series       []HourlyPoint `json:"series"`
}

func hourStart(ts int64) int64 {
	return ts - ts%3600
}

func uptimeMinSamples() int64 {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return max(1, perf_metrics_setting.GetSetting().UptimeMinSamples)
}

func hourlyAvailability(start, end int64, buckets map[int64]counters) HourlyAvailability {
	result := HourlyAvailability{WindowStart: start, WindowEnd: end, MinSamples: uptimeMinSamples(), Series: make([]HourlyPoint, 0)}
	var successes int64
	for ts := start; ts <= end; ts += 3600 {
		value := buckets[ts]
		if value.requestCount <= 0 {
			continue
		}
		result.RequestCount += value.requestCount
		successes += value.successCount
		result.Series = append(result.Series, HourlyPoint{
			Ts: ts, RequestCount: value.requestCount, SuccessCount: value.successCount, SuccessRate: successRate(value),
		})
	}
	if rate := uptimeRate(successes, result.RequestCount, result.MinSamples); rate != nil {
		percent := *rate * 100
		result.SuccessRate = &percent
	}
	return result
}

type SupplierHours struct {
	start, end int64
	overall    map[string]map[int64]counters
	byModel    map[SupplierKey]map[int64]counters
}

func (hours SupplierHours) Availability(group string) HourlyAvailability {
	return hourlyAvailability(hours.start, hours.end, hours.overall[group])
}

func (hours SupplierHours) ModelAvailability(group, name string) HourlyAvailability {
	return hourlyAvailability(hours.start, hours.end, hours.byModel[SupplierKey{Model: name, Group: group}])
}

var supplierHoursCache metricReadCache[SupplierHours]
var modelHoursCache metricReadCache[QueryResult]
var summaryHoursCache metricReadCache[SummaryAllResult]

// QuerySupplierHours caches raw counts and keeps visibility checks at the
// response boundary. Supplier totals include all observed models.
func QuerySupplierHours(ctx context.Context) (SupplierHours, error) {
	now := time.Now()
	return supplierHoursCache.load(metricCacheKey(now), func() (SupplierHours, error) {
		start, end := queryWindow(now, 24)
		ctx := context.WithoutCancel(ctx)
		rows, err := model.GetPerfMetricSupplierHours(ctx, start, end, hourStart(end)-3600)
		if err != nil {
			return SupplierHours{}, err
		}
		merged := make(map[bucketKey]counters)
		for _, row := range rows {
			key := bucketKey{model: row.ModelName, group: row.Group, bucketTs: row.BucketTs}
			merged[key] = counters{requestCount: row.RequestCount, successCount: row.SuccessCount}
		}
		hotBuckets.Range(func(key, value any) bool {
			k := key.(bucketKey)
			if k.bucketTs >= start && k.bucketTs <= end {
				mergeCounters(merged, k, value.(*atomicBucket).snapshot())
			}
			return true
		})
		mergeRedisLiveHours(ctx, merged, start, end, "", "", nil)

		byModel := make(map[SupplierKey]map[int64]counters)
		for key, value := range merged {
			pair := SupplierKey{Model: key.model, Group: key.group}
			if byModel[pair] == nil {
				byModel[pair] = make(map[int64]counters)
			}
			ts := hourStart(key.bucketTs)
			total := byModel[pair][ts]
			total.requestCount += value.requestCount
			total.successCount += value.successCount
			byModel[pair][ts] = total
		}

		overall := make(map[string]map[int64]counters)
		for key, buckets := range byModel {
			for ts, value := range buckets {
				mergeModelBucket(overall, key.Group, ts, value)
			}
		}
		return SupplierHours{start: start, end: end, overall: overall, byModel: byModel}, nil
	})
}

func CachedQuery(params QueryParams) (QueryResult, error) {
	key := metricCacheKey(time.Now(), params.Model, params.Group, params.Hours, sortedMetricNames(params.AllowedGroups), uptimeMinSamples())
	return modelHoursCache.load(key, func() (QueryResult, error) { return Query(params) })
}

func CachedQuerySummaryAll(hours int, groups []string, recentModels ...string) (SummaryAllResult, error) {
	key := metricCacheKey(time.Now(), hours, sortedMetricNames(groups), sortedMetricNames(recentModels), uptimeMinSamples())
	return summaryHoursCache.load(key, func() (SummaryAllResult, error) { return QuerySummaryAll(hours, groups, recentModels...) })
}

func sortedMetricNames(names []string) []string {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

func metricCacheKey(now time.Time, parts ...any) string {
	// JSON preserves the difference between nil (unrestricted) and [] (deny all).
	encoded, _ := common.Marshal(parts)
	return fmt.Sprintf("%p/%d/%s", model.DB, hourStart(now.Unix()), encoded)
}

type metricReadCache[T any] struct {
	mu      sync.Mutex
	refresh singleflight.Group
	entries map[string]metricReadSnapshot[T]
}

type metricReadSnapshot[T any] struct {
	value   T
	expires time.Time
}

func (cache *metricReadCache[T]) get(key string) (T, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry := cache.entries[key]
	return entry.value, time.Now().Before(entry.expires)
}

func (cache *metricReadCache[T]) load(key string, read func() (T, error)) (T, error) {
	if value, ok := cache.get(key); ok {
		return value, nil
	}
	value, err, _ := cache.refresh.Do(key, func() (any, error) {
		if value, ok := cache.get(key); ok {
			return value, nil
		}
		started := time.Now()
		value, err := read()
		if err != nil {
			return nil, err
		}
		cache.mu.Lock()
		if len(cache.entries) >= 128 || cache.entries == nil {
			cache.entries = make(map[string]metricReadSnapshot[T])
		}
		cache.entries[key] = metricReadSnapshot[T]{value: value, expires: started.Add(15 * time.Second)}
		cache.mu.Unlock()
		return value, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return value.(T), nil
}
