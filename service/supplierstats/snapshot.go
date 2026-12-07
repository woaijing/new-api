package supplierstats

import (
	"context"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/QuantumNous/new-api/setting/supplier_setting"
)

type Stats struct {
	RequestCount int64
	SuccessRate  float64
	AvgTtftMs    int64
	AvgLatencyMs int64
	AvgTps       float64
	WindowSec    int64
	CacheHitRate *float64 // read-only; owned by the published snapshot
}

type snapshot struct {
	updatedAt  time.Time
	generation uint64
	windowSec  int64
	stats      map[perfmetrics.SupplierKey]perfmetrics.SupplierSummary
}

var current atomic.Pointer[snapshot]
var startOnce sync.Once

func Get(model, group string) (Stats, bool) {
	saved := current.Load()
	generation, enabled := supplier_setting.MetricsState()
	if saved == nil || !enabled || saved.generation != generation {
		return Stats{}, false
	}
	value, ok := saved.stats[perfmetrics.SupplierKey{Model: model, Group: group}]
	if !ok {
		return Stats{}, false
	}
	return Stats{
		RequestCount: value.RequestCount,
		SuccessRate:  value.SuccessRate,
		AvgTtftMs:    value.AvgTtftMs,
		AvgLatencyMs: value.AvgLatencyMs,
		AvgTps:       value.AvgTps,
		WindowSec:    saved.windowSec,
		CacheHitRate: value.CacheHitRate,
	}, true
}

// SnapshotAge returns the largest duration before the first successful refresh.
func SnapshotAge() time.Duration {
	if saved := current.Load(); saved != nil && !saved.updatedAt.IsZero() {
		return time.Since(saved.updatedAt)
	}
	return 1<<63 - 1
}

func Start() {
	startOnce.Do(func() {
		interval := envDuration("SUPPLIER_STATS_REFRESH_SECONDS", time.Second, 30, 3600)
		window := envDuration("SUPPLIER_STATS_WINDOW_MINUTES", time.Minute, 60, 1440)
		go func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				err := refresh(ctx, time.Now(), window)
				cancel()
				if err != nil {
					common.SysError(common.LogText("failed to refresh supplier statistics: %s", err.Error()))
				}
				<-ticker.C
			}
		}()
	})
}

func envDuration(name string, unit time.Duration, fallback, limit int) time.Duration {
	value, err := strconv.Atoi(os.Getenv(name))
	if err != nil || value < 1 || value > limit {
		value = fallback
	}
	return time.Duration(value) * unit
}

func refresh(ctx context.Context, now time.Time, window time.Duration) error {
	// Option synchronization writes these fields under the same lock.
	common.OptionMapRWMutex.RLock()
	generation, enabled := supplier_setting.MetricsState()
	bucketSeconds := perf_metrics_setting.GetBucketSeconds()
	common.OptionMapRWMutex.RUnlock()
	if !enabled {
		if saved := current.Load(); saved != nil && len(saved.stats) != 0 {
			current.Store(&snapshot{updatedAt: saved.updatedAt})
		}
		return nil
	}

	end := now.Unix()
	start := now.Add(-window).Unix()
	start -= start % bucketSeconds
	stats, err := perfmetrics.QuerySupplierSummaries(ctx, start, end)
	if err != nil {
		return err
	}
	current.Store(&snapshot{updatedAt: time.Now(), generation: generation, windowSec: end - start, stats: stats})
	return nil
}
