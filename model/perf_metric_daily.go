package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// PerfMetricDaily stores completed site-local dates. The reserved empty model
// and group row marks completion even when a date has no traffic.
type PerfMetricDaily struct {
	Date         string `gorm:"size:10;primaryKey;index:idx_perf_daily_model_date,priority:2;index:idx_perf_daily_group_date,priority:2"`
	ModelName    string `gorm:"size:128;primaryKey;index:idx_perf_daily_model_date,priority:1"`
	Group        string `gorm:"size:64;primaryKey;index:idx_perf_daily_group_date,priority:1"`
	Timezone     string `gorm:"size:64;not null"`
	SuccessCount int64
	FailureCount int64
	SampleCount  int64
}

func (PerfMetricDaily) TableName() string { return "perf_metric_daily" }

func CompletedPerfMetricDates(ctx context.Context, timezone, first, end string) ([]string, error) {
	var dates []string
	err := DB.WithContext(ctx).Model(&PerfMetricDaily{}).
		Where("model_name = ? AND timezone = ? AND date >= ? AND date < ?", "", timezone, first, end).
		Pluck("date", &dates).Error
	return dates, err
}

// RollupPerfMetricDate aggregates one date and marks it complete atomically.
// A contending node can retry without re-aggregating a committed date.
func RollupPerfMetricDate(ctx context.Context, start time.Time) (bool, error) {
	date := start.Format(time.DateOnly)
	timezone := start.Location().String()
	completed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			// Namespace plus YYYYMMDD. The transaction releases the lock.
			const namespace = 0x504d4431
			var locked bool
			if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?, ?)", namespace, start.Year()*10000+int(start.Month())*100+start.Day()).Scan(&locked).Error; err != nil || !locked {
				return err
			}
		}

		var count int64
		if err := tx.Model(&PerfMetricDaily{}).
			Where("date = ? AND model_name = ? AND timezone = ?", date, "", timezone).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			completed = true
			return nil
		}

		var rows []PerfMetricDaily
		group := tx.Statement.Quote("group")
		if err := tx.Model(&PerfMetric{}).
			Select("model_name, "+group+", SUM(success_count) AS success_count, SUM(request_count) AS sample_count").
			Where("bucket_ts >= ? AND bucket_ts < ?", start.Unix(), start.AddDate(0, 0, 1).Unix()).
			Group("model_name, " + group).Scan(&rows).Error; err != nil {
			return err
		}
		for i := range rows {
			row := &rows[i]
			row.Date = date
			row.Timezone = timezone
			// Hourly counters are independently drained atomics. Guard against
			// an inconsistent historical bucket producing a negative failure count.
			row.SuccessCount = min(row.SampleCount, row.SuccessCount)
			row.FailureCount = row.SampleCount - row.SuccessCount
		}
		rows = append(rows, PerfMetricDaily{Date: date, Timezone: timezone})
		if err := tx.Where("date = ? AND timezone <> ?", date, timezone).Delete(&PerfMetricDaily{}).Error; err != nil {
			return err
		}
		if err := tx.CreateInBatches(rows, 2000).Error; err != nil {
			return err
		}
		completed = true
		return nil
	})
	return completed && err == nil, err
}
