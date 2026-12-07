package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SupplierUsageDaily struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	SupplierID       int    `json:"supplier_id" gorm:"not null;uniqueIndex:idx_supplier_daily_dimensions"`
	Day              string `json:"day" gorm:"size:10;not null;index;uniqueIndex:idx_supplier_daily_dimensions"`
	ChannelID        int    `json:"channel_id" gorm:"not null;uniqueIndex:idx_supplier_daily_dimensions"`
	ModelName        string `json:"model_name" gorm:"size:255;not null;uniqueIndex:idx_supplier_daily_dimensions"`
	Requests         int64  `json:"requests"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	PaidQuota        int64  `json:"paid_quota"`
	RefundQuota      int64  `json:"refund_quota"`
	OwnRequests      int64  `json:"own_requests"`
	OwnPaidQuota     int64  `json:"own_paid_quota"`
	OwnRefundQuota   int64  `json:"own_refund_quota"`
	CommissionBPS    int    `json:"commission_bps"`
	IncomeQuota      int64  `json:"income_quota"`
}

func (SupplierUsageDaily) TableName() string { return "supplier_usage_daily" }

// Receipts preserve credited attribution and permit safe log cleanup even when
// the logs and ledger live on different databases.
type supplierUsageReceipt struct {
	LogID            int64  `gorm:"primaryKey;autoIncrement:false"`
	Day              string `gorm:"size:10;not null;index"`
	SupplierID       int
	ChannelID        int
	ModelName        string `gorm:"size:255"`
	Type             int
	Quota            int64
	PromptTokens     int64
	CompletionTokens int64
	Own              bool
	TaskSupplement   bool `gorm:"not null;default:false"`
}

type SupplierUsageAdjustment struct {
	ID            int64  `json:"id" gorm:"primaryKey"`
	SupplierID    int    `json:"supplier_id" gorm:"index;not null"`
	SourceDay     string `json:"source_day" gorm:"size:10;index;not null"`
	ChannelID     int    `json:"channel_id"`
	ModelName     string `json:"model_name" gorm:"type:text"`
	CommissionBPS int    `json:"commission_bps"`
	Quota         int64  `json:"quota"`
	Week          string `json:"week" gorm:"size:10;index;not null"`
	SettlementID  *int64 `json:"settlement_id" gorm:"index"`
}

type supplierSettlementClock struct {
	ID               int    `gorm:"primaryKey;autoIncrement:false"`
	LastRunDay       string `gorm:"size:10"`
	SealedBefore     string `gorm:"size:10"`
	CalendarThrough  string `gorm:"size:10"`
	OwnershipUpdated bool
}

var ErrSupplierLogBackend = errors.New("supplier settlement requires a row-addressable SQL log database")

func supplierWeek(day time.Time) time.Time {
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
}

func lockSupplierSettlementClock(tx *gorm.DB) (supplierSettlementClock, error) {
	clock := supplierSettlementClock{ID: 1}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&clock).Error; err != nil {
		return clock, err
	}
	err := lockForUpdate(tx).First(&clock, 1).Error
	return clock, err
}

func supplierUsageOwners(tx *gorm.DB) (map[string]Supplier, error) {
	var suppliers []Supplier
	if err := tx.Where("group_name IS NOT NULL AND status IN ?", []string{SupplierActive, SupplierSuspended}).Find(&suppliers).Error; err != nil {
		return nil, err
	}
	owners := make(map[string]Supplier, len(suppliers))
	for _, supplier := range suppliers {
		owners[*supplier.GroupName] = supplier
	}
	return owners, nil
}

type supplierUsageDimensions struct {
	supplierID int
	channelID  int
	model      string
}

func supplierIncome(net int64, bps int) int64 {
	share := int64(10000 - bps)
	return net/10000*share + net%10000*share/10000
}

func addSupplierAmount(total, amount int64) (int64, error) {
	if amount > 2*common.MaxWalletQuota || amount < -2*common.MaxWalletQuota {
		return 0, ErrSupplierTerms
	}
	result := total + amount
	if result < -common.MaxWalletQuota || result > common.MaxWalletQuota {
		return 0, ErrSupplierTerms
	}
	return result, nil
}

// Task settlement has always recorded both quotas and the task ID in Other.
func isTaskSupplement(row Log) bool {
	if row.Type != LogTypeConsume || row.Other == "" {
		return false
	}
	var task struct {
		ID       string `json:"task_id"`
		Reserved *int   `json:"pre_consumed_quota"`
		Actual   *int   `json:"actual_quota"`
	}
	return common.UnmarshalJsonStr(row.Other, &task) == nil && task.ID != "" &&
		task.Reserved != nil && task.Actual != nil && *task.Actual > *task.Reserved
}

func supplierBillingLogs(logs *gorm.DB, typ int, start, end int64, pendingOnly bool) *gorm.DB {
	query := logs.Session(&gorm.Session{}).Model(&Log{}).Where("type = ? AND created_at >= ? AND created_at < ?", typ, start, end)
	if pendingOnly {
		query = query.Where("supplier_settled = ?", false)
	}
	return query
}

func ingestSupplierDay(tx, logs *gorm.DB, day time.Time, calendar supplierCalendar, owners map[string]Supplier, clock supplierSettlementClock, acknowledged *[]int) error {
	date := day.Format(time.DateOnly)
	week := supplierWeek(day).Format(time.DateOnly)
	closed := clock.SealedBefore != "" && week < clock.SealedBefore
	changed := false
	byID := make(map[int]Supplier, len(owners))
	for _, owner := range owners {
		byID[owner.ID] = owner
	}
	rebuild := !closed && !clock.OwnershipUpdated
	if rebuild {
		if err := tx.Where("day = ?", date).Delete(&supplierUsageReceipt{}).Error; err != nil {
			return err
		}
	}

	const batchSize = 1000
	start, end := calendar.start(day), calendar.start(day.AddDate(0, 0, 1))
	for _, typ := range []int{LogTypeConsume, LogTypeRefund} {
		var after Log
		for {
			var rows []Log
			query := supplierBillingLogs(logs, typ, start, end, acknowledged != nil && !rebuild).
				Select("id", "created_at", "type", "user_id", "channel_id", "model_name", "quota", "prompt_tokens", "completion_tokens", "group", "other", "supplier_settled")
			if after.Id != 0 {
				query = query.Where("(created_at, id) > (?, ?)", after.CreatedAt, after.Id)
			}
			if err := query.Order("created_at, id").Limit(batchSize).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			ids := make([]int, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.Id)
				if acknowledged != nil && !row.SupplierSettled {
					*acknowledged = append(*acknowledged, row.Id)
				}
			}
			var recorded []int
			if err := tx.Model(&supplierUsageReceipt{}).Where("log_id IN ?", ids).Pluck("log_id", &recorded).Error; err != nil {
				return err
			}
			existing := make(map[int]bool, len(recorded))
			for _, id := range recorded {
				existing[id] = true
			}
			var channelIDs []int
			for _, row := range rows {
				if !existing[row.Id] && row.ChannelId > 0 {
					channelIDs = append(channelIDs, row.ChannelId)
				}
			}
			channelOwners, err := supplierChannelOwners(tx, channelIDs)
			if err != nil {
				return err
			}
			receipts := make([]supplierUsageReceipt, 0, len(rows)-len(recorded))
			var existingSupplements []int
			for _, row := range rows {
				supplement := isTaskSupplement(row)
				if existing[row.Id] {
					if supplement && !closed {
						existingSupplements = append(existingSupplements, row.Id)
					}
					continue
				}
				owner := owners[row.Group]
				if id, known := channelOwners[row.ChannelId]; known {
					owner = byID[id]
				}
				receipt := supplierUsageReceipt{LogID: int64(row.Id), Day: date}
				if owner.ID != 0 && (owner.ReviewedAt == nil || row.CreatedAt >= owner.ReviewedAt.Unix()) {
					if row.Quota < 0 || row.Quota > common.MaxWalletQuota || row.PromptTokens < 0 || row.CompletionTokens < 0 {
						return fmt.Errorf("invalid supplier billing log %d", row.Id)
					}
					receipt.SupplierID, receipt.ChannelID, receipt.ModelName = owner.ID, row.ChannelId, row.ModelName
					receipt.Quota, receipt.Type, receipt.Own = int64(row.Quota), row.Type, row.UserId == owner.UserID
					receipt.TaskSupplement = supplement
					receipt.PromptTokens, receipt.CompletionTokens = int64(row.PromptTokens), int64(row.CompletionTokens)
					changed = true
				}
				receipts = append(receipts, receipt)
			}
			if len(receipts) > 0 {
				if err := tx.Create(&receipts).Error; err != nil {
					return err
				}
			}
			if len(existingSupplements) > 0 {
				result := tx.Model(&supplierUsageReceipt{}).
					Where("log_id IN ? AND supplier_id > 0 AND NOT task_supplement", existingSupplements).
					UpdateColumn("task_supplement", true)
				if result.Error != nil {
					return result.Error
				}
				changed = changed || result.RowsAffected > 0
			}
			if len(rows) < batchSize {
				break
			}
			after = rows[len(rows)-1]
		}
	}
	if !changed && acknowledged != nil && !rebuild {
		return nil
	}

	var rowsBefore []SupplierUsageDaily
	if err := tx.Where("day = ?", date).Find(&rowsBefore).Error; err != nil {
		return err
	}
	commission := make(map[supplierUsageDimensions]int, len(rowsBefore))
	booked := make(map[supplierUsageDimensions]int64, len(rowsBefore))
	var priorAdjustments []SupplierUsageAdjustment
	if closed {
		if err := tx.Where("source_day = ?", date).Order("id").Find(&priorAdjustments).Error; err != nil {
			return err
		}
	}
	for _, adjustment := range priorAdjustments {
		key := supplierUsageDimensions{adjustment.SupplierID, adjustment.ChannelID, adjustment.ModelName}
		commission[key] = adjustment.CommissionBPS
		booked[key] += adjustment.Quota
	}
	for _, row := range rowsBefore {
		key := supplierUsageDimensions{row.SupplierID, row.ChannelID, row.ModelName}
		commission[key] = row.CommissionBPS
		booked[key] += row.IncomeQuota
	}
	var totals []SupplierUsageDaily
	err := tx.Model(&supplierUsageReceipt{}).Where("day = ? AND supplier_id > 0", date).
		Select(`supplier_id, channel_id, model_name,
			SUM(CASE WHEN type = 2 AND NOT task_supplement THEN 1 ELSE 0 END) AS requests,
			SUM(CASE WHEN type = 2 AND NOT task_supplement THEN prompt_tokens ELSE 0 END) AS prompt_tokens,
			SUM(CASE WHEN type = 2 AND NOT task_supplement THEN completion_tokens ELSE 0 END) AS completion_tokens,
			SUM(CASE WHEN type = 2 AND NOT own THEN quota ELSE 0 END) AS paid_quota,
			SUM(CASE WHEN type = 6 AND NOT own THEN quota ELSE 0 END) AS refund_quota,
			SUM(CASE WHEN type = 2 AND own AND NOT task_supplement THEN 1 ELSE 0 END) AS own_requests,
			SUM(CASE WHEN type = 2 AND own THEN quota ELSE 0 END) AS own_paid_quota,
			SUM(CASE WHEN type = 6 AND own THEN quota ELSE 0 END) AS own_refund_quota`).
		Group("supplier_id, channel_id, model_name").Scan(&totals).Error
	if err != nil {
		return err
	}
	var adjustments []SupplierUsageAdjustment
	for i := range totals {
		row := &totals[i]
		key := supplierUsageDimensions{row.SupplierID, row.ChannelID, row.ModelName}
		bps, saved := commission[key]
		if !saved {
			bps = byID[row.SupplierID].CommissionBPS
		}
		row.Day, row.CommissionBPS = date, bps
		if row.CommissionBPS < 0 || row.CommissionBPS > 10000 || row.PaidQuota > common.MaxWalletQuota || row.RefundQuota > common.MaxWalletQuota {
			return ErrSupplierTerms
		}
		row.IncomeQuota = supplierIncome(row.PaidQuota-row.RefundQuota, row.CommissionBPS)
		if closed {
			delta := row.IncomeQuota - booked[key]
			if delta != 0 {
				adjustments = append(adjustments, SupplierUsageAdjustment{
					SupplierID: row.SupplierID, ChannelID: row.ChannelID, ModelName: row.ModelName,
					SourceDay: date, Week: clock.SealedBefore, CommissionBPS: row.CommissionBPS, Quota: delta,
				})
			}
		}
	}
	if closed {
		if len(adjustments) == 0 {
			return nil
		}
		return tx.CreateInBatches(&adjustments, 500).Error
	}
	if rebuild {
		present := make(map[supplierUsageDimensions]bool, len(totals))
		for _, row := range totals {
			present[supplierUsageDimensions{row.SupplierID, row.ChannelID, row.ModelName}] = true
		}
		var stale []int64
		for _, row := range rowsBefore {
			if !present[supplierUsageDimensions{row.SupplierID, row.ChannelID, row.ModelName}] {
				stale = append(stale, row.ID)
			}
		}
		if len(stale) != 0 {
			if err := tx.Delete(&SupplierUsageDaily{}, stale).Error; err != nil {
				return err
			}
		}
	}
	if len(totals) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "supplier_id"}, {Name: "day"}, {Name: "channel_id"}, {Name: "model_name"}},
		DoUpdates: clause.AssignmentColumns([]string{"requests", "prompt_tokens", "completion_tokens", "paid_quota",
			"refund_quota", "own_requests", "own_paid_quota", "own_refund_quota", "commission_bps", "income_quota"}),
	}).CreateInBatches(&totals, 500).Error
}

func RecalculateSupplierDay(ctx context.Context, date string, now time.Time) error {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil || day.Format(time.DateOnly) != date {
		return ErrSupplierTerms
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return ErrSupplierLogBackend
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		clock, err := lockSupplierSettlementClock(tx)
		if err != nil {
			return err
		}
		if supplierWeek(day).Format(time.DateOnly) < clock.SealedBefore {
			return ErrSupplierConflict
		}
		owners, err := supplierUsageOwners(tx)
		if err != nil || len(owners) == 0 {
			return err
		}
		calendar, pending, err := loadSupplierCalendar(tx, clock, SupplierSettlementLocation())
		if err != nil {
			return err
		}
		next := day.AddDate(0, 0, 1)
		if calendar.start(next) > now.Unix() {
			return ErrSupplierTerms
		}
		if err := ingestSupplierDay(tx, supplierSettlementLogs(tx), day, calendar, owners, clock, nil); err != nil {
			return err
		}
		nextDate := next.Format(time.DateOnly)
		for _, epoch := range pending {
			if epoch.FirstDay < nextDate {
				if err := tx.Create(&epoch).Error; err != nil {
					return err
				}
			}
		}
		clock.CalendarThrough = max(clock.CalendarThrough, nextDate)
		return tx.Save(&clock).Error
	})
}

func supplierSettlementLogs(tx *gorm.DB) *gorm.DB {
	if LOG_DB == DB {
		return tx.Session(&gorm.Session{NewDB: true})
	}
	return LOG_DB.WithContext(tx.Statement.Context)
}

func RunSupplierSettlement(ctx context.Context, now time.Time) (bool, error) {
	loc := SupplierSettlementLocation()
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	ran := false
	var acknowledged []int
	var transactionOptions []*sql.TxOptions
	// The rollup reads before acquiring supplier row locks. Read committed
	// makes later ledger reads see withdrawals that committed under those locks.
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		transactionOptions = append(transactionOptions, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		clock, err := lockSupplierSettlementClock(tx)
		if err != nil {
			return err
		}
		owners, err := supplierUsageOwners(tx)
		if err != nil || len(owners) == 0 {
			return err
		}
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			return ErrSupplierLogBackend
		}
		calendar, pending, err := loadSupplierCalendar(tx, clock, loc)
		if err != nil {
			return err
		}
		for calendar.start(today) > now.Unix() {
			today = today.AddDate(0, 0, -1)
		}
		for calendar.start(today.AddDate(0, 0, 1)) <= now.Unix() {
			today = today.AddDate(0, 0, 1)
		}
		date := today.Format(time.DateOnly)
		if clock.LastRunDay >= date && clock.OwnershipUpdated {
			return nil
		}
		logs := supplierSettlementLogs(tx)
		// Start at the previous cutoff for new days. Before that cutoff,
		// only pending logs are eligible, except for the one-time ownership repair.
		end := calendar.start(today)
		start := int64(-1 << 63)
		if clock.LastRunDay != "" && clock.OwnershipUpdated {
			lastDay, err := time.Parse(time.DateOnly, clock.LastRunDay)
			if err != nil {
				return err
			}
			start = calendar.start(lastDay)
		}
		if err := ingestSupplierRange(tx, logs, calendar, owners, clock, start, end, &acknowledged); err != nil {
			return err
		}
		if start != -1<<63 {
			if err := ingestSupplierRange(tx, logs, calendar, owners, clock, -1<<63, start, &acknowledged); err != nil {
				return err
			}
		}

		// A previewed timezone change takes effect only once its first date ends.
		for _, epoch := range pending {
			if epoch.FirstDay < date {
				if err := tx.Create(&epoch).Error; err != nil {
					return err
				}
			}
		}
		// The week immediately preceding the current week is still frozen.
		seal := supplierWeek(today).AddDate(0, 0, -7).Format(time.DateOnly)
		if seal > clock.SealedBefore {
			if err := issueSupplierSettlements(tx, clock.SealedBefore, seal); err != nil {
				return err
			}
			clock.SealedBefore = seal
		}
		clock.LastRunDay = max(clock.LastRunDay, date)
		clock.OwnershipUpdated = true
		ran = true
		if LOG_DB == DB {
			if err := acknowledgeSupplierLogs(logs, acknowledged); err != nil {
				return err
			}
		}
		return tx.Save(&clock).Error
	}, transactionOptions...)
	if err != nil {
		return false, err
	}
	// Separate log databases can acknowledge only after the ledger commits.
	// If the update fails, pending logs are retried against durable receipts.
	if LOG_DB != DB && len(acknowledged) > 0 {
		err = acknowledgeSupplierLogs(LOG_DB.WithContext(ctx), acknowledged)
	}
	return ran, err
}

func acknowledgeSupplierLogs(logs *gorm.DB, ids []int) error {
	for batch := range slices.Chunk(ids, 1000) {
		if err := logs.Model(&Log{}).Where("id IN ? AND NOT supplier_settled", batch).
			UpdateColumn("supplier_settled", true).Error; err != nil {
			return err
		}
	}
	return nil
}

// Jump between dates with work, using an index probe per billing log type.
func ingestSupplierRange(tx, logs *gorm.DB, calendar supplierCalendar, owners map[string]Supplier, clock supplierSettlementClock, start, end int64, acknowledged *[]int) error {
	for start < end {
		first := end
		for _, typ := range []int{LogTypeConsume, LogTypeRefund} {
			var row Log
			result := supplierBillingLogs(logs, typ, start, end, clock.OwnershipUpdated).
				Select("created_at").Order("created_at").Limit(1).Find(&row)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 0 {
				first = min(first, row.CreatedAt)
			}
		}
		if first == end {
			break
		}
		instant := time.Unix(first, 0).UTC()
		day := time.Date(instant.Year(), instant.Month(), instant.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
		for calendar.start(day.AddDate(0, 0, 1)) <= first {
			day = day.AddDate(0, 0, 1)
		}
		if err := ingestSupplierDay(tx, logs, day, calendar, owners, clock, acknowledged); err != nil {
			return err
		}
		start = calendar.start(day.AddDate(0, 0, 1))
	}
	return nil
}

func issueSupplierSettlements(tx *gorm.DB, from, until string) error {
	var daily []SupplierUsageDaily
	if err := tx.Where("day >= ? AND day < ?", from, until).Order("day, id").Find(&daily).Error; err != nil {
		return err
	}
	var adjustments []SupplierUsageAdjustment
	if err := tx.Where("week < ? AND settlement_id IS NULL", until).Order("week, id").Find(&adjustments).Error; err != nil {
		return err
	}
	type settlementKey struct {
		supplierID int
		week       string
	}
	statements := make(map[settlementKey]SupplierSettlement)
	adjustmentRows := make(map[settlementKey][]SupplierUsageAdjustment)
	for _, row := range daily {
		day, err := time.Parse(time.DateOnly, row.Day)
		if err != nil {
			return err
		}
		key := settlementKey{row.SupplierID, supplierWeek(day).Format(time.DateOnly)}
		statement := statements[key]
		statement.UsageQuota, err = addSupplierAmount(statement.UsageQuota, row.IncomeQuota)
		if err != nil {
			return err
		}
		statements[key] = statement
	}
	for _, row := range adjustments {
		key := settlementKey{row.SupplierID, row.Week}
		statement := statements[key]
		var err error
		statement.AdjustmentQuota, err = addSupplierAmount(statement.AdjustmentQuota, row.Quota)
		if err != nil {
			return err
		}
		statements[key] = statement
		adjustmentRows[key] = append(adjustmentRows[key], row)
	}
	keys := make([]settlementKey, 0, len(statements))
	for key := range statements {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b settlementKey) int {
		if a.supplierID != b.supplierID {
			if a.supplierID < b.supplierID {
				return -1
			}
			return 1
		}
		return strings.Compare(a.week, b.week)
	})
	for _, key := range keys {
		if err := lockSupplierFinance(tx, key.supplierID); err != nil {
			return err
		}
		statement := statements[key]
		statement.SupplierID, statement.Week = key.supplierID, key.week
		var err error
		statement.TotalQuota, err = addSupplierAmount(statement.UsageQuota, statement.AdjustmentQuota)
		if err != nil {
			return err
		}
		if err := tx.Create(&statement).Error; err != nil {
			return err
		}
		balance, err := supplierBalance(tx, key.supplierID)
		if err != nil {
			return err
		}
		if _, err := addSupplierAmount(balance.Available, statement.TotalQuota); err != nil {
			return err
		}
		entries := []SupplierLedger{{SupplierID: key.supplierID, SettlementID: statement.ID,
			Operation: fmt.Sprintf("settlement:%d", statement.ID), Kind: "settlement", AvailableDelta: statement.UsageQuota}}
		for _, row := range adjustmentRows[key] {
			entries = append(entries, SupplierLedger{SupplierID: key.supplierID, SettlementID: statement.ID,
				Operation: fmt.Sprintf("late-usage:%d", row.ID), Kind: "late_usage_adjustment", AvailableDelta: row.Quota, Reason: row.SourceDay})
		}
		if err := tx.CreateInBatches(&entries, 500).Error; err != nil {
			return err
		}
		if len(adjustmentRows[key]) != 0 {
			if err := tx.Model(&SupplierUsageAdjustment{}).Where("supplier_id = ? AND week = ? AND settlement_id IS NULL", key.supplierID, key.week).
				Update("settlement_id", statement.ID).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
