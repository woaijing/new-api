package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrSupplierConsumeLogsRequired = errors.New("suppliers require consumption logs")

const supplierConsumeLogOption = "LogConsumeEnabled"

func lockSupplierConsumeLogOption(tx *gorm.DB) (Option, error) {
	option := Option{Key: supplierConsumeLogOption, Value: "true"}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
		return option, err
	}
	err := lockForUpdate(tx).Where(&Option{Key: supplierConsumeLogOption}).Take(&option).Error
	return option, err
}

func requireSupplierConsumeLogs(tx *gorm.DB) error {
	option, err := lockSupplierConsumeLogOption(tx)
	if err == nil && option.Value != "true" {
		return ErrSupplierConsumeLogsRequired
	}
	return err
}

func suppliersNeedUsageLogs(tx *gorm.DB) (bool, error) {
	var supplier Supplier
	err := tx.Select("id").Where("group_name IS NOT NULL AND status IN ?", []string{SupplierActive, SupplierSuspended}).Take(&supplier).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// supplierLogCleanup checks receipts before deleting billing logs. Log IDs are
// selected on LOG_DB and verified on DB so no cross-database join is required.
func supplierLogCleanup(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return 0, ErrSupplierLogBackend
	}
	logs := LOG_DB.WithContext(ctx)
	var clock supplierSettlementClock
	err := DB.WithContext(ctx).First(&clock, 1).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	calendar, _, err := loadSupplierCalendar(DB.WithContext(ctx), clock, SupplierSettlementLocation())
	if err != nil {
		return 0, err
	}
	lastDay, _ := time.Parse(time.DateOnly, clock.LastRunDay)
	sealedDay, _ := time.Parse(time.DateOnly, clock.SealedBefore)
	var count int64
	var rows []Log
	var deletable []int
	stop := errors.New("log cleanup batch is full")
	err = logs.Model(&Log{}).Select("id", "type", "created_at").Where("created_at < ?", targetTimestamp).
		FindInBatches(&rows, 1000, func(_ *gorm.DB, _ int) error {
			var billing []int
			eligible := make(map[int]bool, len(rows))
			for _, row := range rows {
				if clock.LastRunDay == "" || row.CreatedAt >= calendar.start(lastDay) {
					continue
				}
				if row.Type != LogTypeConsume && row.Type != LogTypeRefund {
					eligible[row.Id] = true
				} else if clock.SealedBefore != "" && row.CreatedAt < calendar.start(sealedDay) {
					billing = append(billing, row.Id)
				}
			}
			if len(billing) != 0 {
				var ids []int
				if err := DB.WithContext(ctx).Model(&supplierUsageReceipt{}).Where("log_id IN ?", billing).Pluck("log_id", &ids).Error; err != nil {
					return err
				}
				for _, id := range ids {
					eligible[id] = true
				}
			}
			for _, row := range rows {
				if eligible[row.Id] {
					count++
					if limit > 0 {
						deletable = append(deletable, row.Id)
						if len(deletable) == limit {
							return stop
						}
					}
				}
			}
			return nil
		}).Error
	if err != nil && !errors.Is(err, stop) {
		return 0, err
	}
	if limit == 0 || len(deletable) == 0 {
		return count, nil
	}
	result := logs.Delete(&Log{}, deletable)
	return result.RowsAffected, result.Error
}
