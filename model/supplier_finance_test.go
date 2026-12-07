package model

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSupplierIncome(t *testing.T) {
	for _, tc := range []struct {
		name string
		net  int64
		bps  int
		want int64
	}{
		{"positive fraction", 7, 2000, 5},
		{"negative fraction", -7, 2000, -5},
		{"full share at wallet limit", common.MaxWalletQuota, 0, common.MaxWalletQuota},
		{"zero share", common.MaxWalletQuota, 10000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, supplierIncome(tc.net, tc.bps))
		})
	}
}

func TestSupplierSettlementPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is required")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	logDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	for _, handle := range []*gorm.DB{db, logDB} {
		pool, err := handle.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	}
	var schema, version string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	require.NotEmpty(t, schema)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	if configured := parsed.Query().Get("search_path"); configured != "" {
		require.Equal(t, configured, schema)
	}
	require.NoError(t, db.Raw("SHOW server_version").Scan(&version).Error)
	t.Logf("PostgreSQL %s, schema %s, separate log connection and table", version, schema)

	oldDB, oldLog := DB, LOG_DB
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLog
		common.SetDatabaseTypes(mainType, logType)
	})
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	require.NoError(t, db.AutoMigrate(&Supplier{}, &Channel{}, &Option{}, &Log{}))
	run := time.Now().UnixNano()
	table := fmt.Sprintf("t30_logs_%d", run)
	require.NoError(t, logDB.Exec("CREATE TABLE "+table+" (LIKE logs INCLUDING DEFAULTS INCLUDING IDENTITY INCLUDING INDEXES)").Error)
	t.Cleanup(func() { assert.NoError(t, logDB.Migrator().DropTable(table)) })
	DB, LOG_DB = db, logDB.Table(table)

	groupA, groupB := fmt.Sprintf("t30-a-%d", run), fmt.Sprintf("t30-b-%d", run)
	a := Supplier{UserID: -int(run), GroupName: &groupA, Status: SupplierActive, CommissionBPS: 2000}
	b := Supplier{UserID: -int(run) + 1, GroupName: &groupB, Status: SupplierActive, CommissionBPS: 2500}
	require.NoError(t, db.Create(&a).Error)
	require.NoError(t, db.Create(&b).Error)
	defer func() {
		assert.NoError(t, db.Delete(&Supplier{}, []int{a.ID, b.ID}).Error)
	}()
	t.Run("consume log uses routing snapshot", func(t *testing.T) {
		oldSnapshot, oldEnabled, oldExport := supplierRoutingGroups.Load(), common.LogConsumeEnabled, common.DataExportEnabled
		t.Cleanup(func() {
			supplierRoutingGroups.Store(oldSnapshot)
			common.LogConsumeEnabled, common.DataExportEnabled = oldEnabled, oldExport
			assert.NoError(t, LOG_DB.Session(&gorm.Session{}).Where("model_name = ?", "snapshot-test").Delete(&Log{}).Error)
		})
		common.LogConsumeEnabled, common.DataExportEnabled = false, false
		require.NoError(t, RefreshSupplierRouting())
		writer := newLogWriter(common.LogWriterConfig{
			Enabled: true, Capacity: 8, BatchSize: 8, Interval: time.Minute, Workers: 1, SpoolDir: t.TempDir(),
		}, LOG_DB, DB)
		previousWriter := activeLogWriter.Swap(writer)
		t.Cleanup(func() {
			activeLogWriter.Store(previousWriter)
			stopTestLogWriter(t, writer, 10*time.Second)
		})
		ctx, _ := gin.CreateTestContext(nil)
		common.SetContextKey(ctx, constant.ContextKeyUserSetting, dto.UserSetting{})
		for _, group := range []string{groupA, "house"} {
			RecordConsumeLog(ctx, 11, RecordConsumeLogParams{Group: group, ModelName: "snapshot-test", Quota: 42})
		}
		common.LogConsumeEnabled = true
		RecordConsumeLog(ctx, 11, RecordConsumeLogParams{Group: "house", ModelName: "snapshot-test", Quota: 7})
		stopTestLogWriter(t, writer, 10*time.Second)
		var written []Log
		require.NoError(t, LOG_DB.Session(&gorm.Session{}).Where("model_name = ?", "snapshot-test").Order("id").Find(&written).Error)
		require.Len(t, written, 2)
		assert.Equal(t, groupA, written[0].Group)
		assert.Equal(t, 42, written[0].Quota)
		assert.Equal(t, "house", written[1].Group)
		assert.Equal(t, 7, written[1].Quota)
	})

	models := []any{&SupplierUsageDaily{}, &SupplierSettlement{}, &SupplierWithdrawal{}, &SupplierLedger{},
		&SupplierPayout{}, &SupplierUsageAdjustment{}, &supplierUsageReceipt{}, &supplierSettlementClock{}}
	require.NoError(t, db.AutoMigrate(models...))
	oldZone := operation_setting.GetGeneralSetting().SiteTimezone
	operation_setting.GetGeneralSetting().SiteTimezone = "America/New_York"
	t.Cleanup(func() { operation_setting.GetGeneralSetting().SiteTimezone = oldZone })
	var previousEpochs []supplierCalendarEpoch
	require.NoError(t, db.AutoMigrate(&supplierCalendarEpoch{}))
	require.NoError(t, db.Find(&previousEpochs).Error)
	require.NoError(t, db.Where("first_day >= ?", supplierFirstDate).Delete(&supplierCalendarEpoch{}).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("first_day >= ?", supplierFirstDate).Delete(&supplierCalendarEpoch{}).Error)
		if len(previousEpochs) != 0 {
			assert.NoError(t, db.Create(&previousEpochs).Error)
		}
	})
	var previousClock supplierSettlementClock
	db.First(&previousClock, 1)
	require.NoError(t, db.Where("id = ?", 1).Delete(&supplierSettlementClock{}).Error)
	t.Cleanup(func() {
		assert.NoError(t, db.Where("id = ?", 1).Delete(&supplierSettlementClock{}).Error)
		if previousClock.ID != 0 {
			assert.NoError(t, db.Create(&previousClock).Error)
		}
		for _, m := range models[:6] {
			assert.NoError(t, db.Where("supplier_id IN ?", []int{a.ID, b.ID}).Delete(m).Error)
		}
	})
	var savedLogs []int
	t.Cleanup(func() {
		if len(savedLogs) > 0 {
			assert.NoError(t, db.Where("log_id IN ?", savedLogs).Delete(&supplierUsageReceipt{}).Error)
		}
	})

	channels := []Channel{{Name: groupA, Group: groupA, SupplierID: &a.ID}, {Name: groupA + "-2", Group: groupA, SupplierID: &a.ID},
		{Name: groupB, Group: groupB, SupplierID: &b.ID}, {Name: "house", Group: groupA}}
	require.NoError(t, db.Create(&channels).Error)
	legacyReceipt := supplierUsageReceipt{LogID: -run, Day: "2026-09-30"}
	savedLogs = append(savedLogs, int(legacyReceipt.LogID))
	require.NoError(t, db.Create(&legacyReceipt).Error)
	require.NoError(t, db.Create(&supplierSettlementClock{ID: 1, LastRunDay: "2026-09-29"}).Error)
	require.NoError(t, MigrateSupplierAccounting(db))
	require.NoError(t, MigrateSupplierAccounting(db))
	var migratedClock supplierSettlementClock
	require.NoError(t, db.First(&migratedClock, 1).Error)
	assert.Equal(t, "2026-10-01", migratedClock.CalendarThrough)
	var epochs []supplierCalendarEpoch
	require.NoError(t, db.Find(&epochs).Error)
	require.Len(t, epochs, 1)
	assert.Equal(t, supplierLegacyZone, epochs[0].Zone)
	require.NoError(t, db.Delete(&legacyReceipt).Error)
	savedLogs = savedLogs[:0]
	require.NoError(t, db.Delete(&migratedClock).Error)
	require.NoError(t, db.Delete(&epochs[0]).Error)
	require.NoError(t, db.Delete(&channels[1]).Error)
	require.NoError(t, db.Delete(&channels[3]).Error)
	t.Cleanup(func() {
		for _, channel := range channels {
			assert.NoError(t, db.Delete(&channel).Error)
		}
	})
	loc := SupplierSettlementLocation()
	sunday := time.Date(2026, 10, 4, 23, 59, 0, 0, loc)
	monday := time.Date(2026, 10, 5, 0, 0, 0, 0, loc)
	insert := func(at time.Time, typ, channel, uid, quota int, group string) {
		t.Helper()
		row := Log{CreatedAt: at.Unix(), Type: typ, UserId: uid, ChannelId: channel, Group: group,
			Quota: quota, ModelName: "settlement-test", PromptTokens: 10, CompletionTokens: 3, RequestId: "log-test"}
		require.NoError(t, LOG_DB.WithContext(t.Context()).Create(&row).Error)
		savedLogs = append(savedLogs, row.Id)
	}
	insert(sunday, LogTypeConsume, channels[0].Id, 11, 1000, groupA)
	insert(sunday, LogTypeConsume, channels[0].Id, a.UserID, 900, groupA)
	insert(sunday, LogTypeRefund, channels[0].Id, a.UserID, 200, groupA)
	insert(sunday, LogTypeRefund, channels[0].Id, 11, 200, groupA)
	insert(sunday, LogTypeRefund, channels[0].Id, 11, 100, "")
	insert(sunday, LogTypeConsume, channels[1].Id, 11, 125, groupB)
	insert(sunday, LogTypeConsume, channels[2].Id, 11, 200, groupB)
	insert(sunday, LogTypeConsume, channels[3].Id, 11, 900, groupA)
	insert(sunday, LogTypeError, channels[2].Id, 11, 900, groupB)
	insert(sunday, LogTypeRefund, channels[3].Id, 11, 700, "")
	insert(monday, LogTypeConsume, channels[0].Id, 11, 1000, groupA)

	remaining, err := CountOldLog(t.Context(), monday.Unix())
	require.NoError(t, err)
	assert.Zero(t, remaining)
	deleted, err := DeleteOldLogBatch(t.Context(), monday.Unix(), 100)
	require.NoError(t, err)
	assert.Zero(t, deleted)

	// Exercise nodes contending on an existing clock row.
	require.NoError(t, db.Create(&supplierSettlementClock{ID: 1}).Error)
	assertLocked := func(query string, id int) {
		t.Helper()
		var heldID int
		err := logDB.WithContext(t.Context()).Raw(query, id).Row().Scan(&heldID)
		var pgErr *pgconn.PgError
		if assert.ErrorAs(t, err, &pgErr, "another connection acquired the row lock") {
			assert.Equal(t, "55P03", pgErr.Code)
		}
	}
	const clockProbe = "r30:verify_settlement_lock"
	require.NoError(t, logDB.Callback().Query().Before("gorm:query").Register(clockProbe, func(_ *gorm.DB) {
		assertLocked("SELECT id FROM supplier_settlement_clocks WHERE id = ? FOR UPDATE NOWAIT", 1)
	}))

	// Two nodes request the same run concurrently. Exactly one commits.
	var jobs sync.WaitGroup
	start := make(chan struct{})
	results := make([]bool, 2)
	jobErrs := make([]error, 2)
	for i := range results {
		jobs.Go(func() {
			<-start
			results[i], jobErrs[i] = RunSupplierSettlement(t.Context(), monday)
		})
	}
	close(start)
	jobs.Wait()
	require.NoError(t, jobErrs[0])
	require.NoError(t, jobErrs[1])
	assert.ElementsMatch(t, []bool{true, false}, results)

	var daily []SupplierUsageDaily
	require.NoError(t, db.Where("supplier_id IN ?", []int{a.ID, b.ID}).Order("supplier_id, channel_id").Find(&daily).Error)
	require.Len(t, daily, 3)
	first := daily[0]
	assert.Equal(t, "2026-10-04", first.Day)
	assert.EqualValues(t, 2, first.Requests)
	assert.EqualValues(t, 20, first.PromptTokens)
	assert.EqualValues(t, 6, first.CompletionTokens)
	assert.EqualValues(t, 1000, first.PaidQuota)
	assert.EqualValues(t, 300, first.RefundQuota)
	assert.EqualValues(t, 1, first.OwnRequests)
	assert.EqualValues(t, 900, first.OwnPaidQuota)
	assert.EqualValues(t, 200, first.OwnRefundQuota)
	assert.Equal(t, 2000, first.CommissionBPS)
	assert.EqualValues(t, 560, first.IncomeQuota)
	assert.EqualValues(t, 100, daily[1].IncomeQuota)
	assert.EqualValues(t, 150, daily[2].IncomeQuota)
	t.Run("active supplier protects consumption logs", func(t *testing.T) {
		var previous []Option
		require.NoError(t, db.Where("key = ?", supplierConsumeLogOption).Find(&previous).Error)
		option := Option{Key: supplierConsumeLogOption, Value: "true"}
		require.NoError(t, db.Save(&option).Error)
		oldOptions, oldEnabled := common.OptionMap, common.LogConsumeEnabled
		common.OptionMap = map[string]string{supplierConsumeLogOption: "true"}
		common.LogConsumeEnabled = true
		t.Cleanup(func() {
			common.OptionMap, common.LogConsumeEnabled = oldOptions, oldEnabled
			if len(previous) == 0 {
				assert.NoError(t, db.Delete(&option).Error)
				return
			}
			assert.NoError(t, db.Save(&previous[0]).Error)
		})

		assert.ErrorIs(t, UpdateOption(supplierConsumeLogOption, "false"), ErrSupplierConsumeLogsRequired)
		assert.True(t, common.LogConsumeEnabled)
		require.NoError(t, db.Take(&option, "key = ?", supplierConsumeLogOption).Error)
		assert.Equal(t, "true", option.Value)
	})

	// Simulate a T30 receipt and rollup that credited a deleted site channel by
	// group. The first run under the new ownership rule repairs open rollups.
	require.NoError(t, db.Model(&supplierUsageReceipt{}).Where("log_id = ?", savedLogs[7]).
		Updates(map[string]any{"supplier_id": a.ID, "channel_id": channels[3].Id, "model_name": first.ModelName, "type": LogTypeConsume, "quota": 900}).Error)
	stale := SupplierUsageDaily{SupplierID: a.ID, Day: first.Day, ChannelID: channels[3].Id, ModelName: first.ModelName, IncomeQuota: 720}
	require.NoError(t, db.Create(&stale).Error)
	require.NoError(t, db.Model(&supplierSettlementClock{}).Where("id = 1").Update("ownership_updated", false).Error)
	repaired, err := RunSupplierSettlement(t.Context(), monday)
	require.NoError(t, err)
	assert.True(t, repaired)
	var staleCount int64
	require.NoError(t, db.Model(&SupplierUsageDaily{}).Where("id = ?", stale.ID).Count(&staleCount).Error)
	assert.Zero(t, staleCount)

	require.NoError(t, db.Model(&a).Update("commission_bps", 5000).Error)
	require.NoError(t, RecalculateSupplierDay(t.Context(), first.Day, monday))
	require.NoError(t, db.AutoMigrate(models...))
	var recalculated SupplierUsageDaily
	require.NoError(t, db.First(&recalculated, first.ID).Error)
	assert.Equal(t, first, recalculated)
	require.Error(t, db.Create(&SupplierUsageDaily{
		SupplierID: first.SupplierID, Day: first.Day, ChannelID: first.ChannelID, ModelName: first.ModelName,
	}).Error)

	boundary := monday.AddDate(0, 0, 7)
	_, err = RunSupplierSettlement(t.Context(), boundary.Add(-time.Second))
	require.NoError(t, err)
	before, err := GetSupplierBalance(db, a.ID)
	require.NoError(t, err)
	assert.Equal(t, SupplierBalance{}, before)
	var next SupplierUsageDaily
	require.NoError(t, db.Where("supplier_id = ? AND day = ?", a.ID, monday.Format(time.DateOnly)).Take(&next).Error)
	assert.Equal(t, 5000, next.CommissionBPS)
	assert.EqualValues(t, 500, next.IncomeQuota)

	start = make(chan struct{})
	for i := range results {
		jobs.Go(func() {
			<-start
			results[i], jobErrs[i] = RunSupplierSettlement(t.Context(), boundary)
		})
	}
	close(start)
	jobs.Wait()
	require.NoError(t, jobErrs[0])
	require.NoError(t, jobErrs[1])
	assert.ElementsMatch(t, []bool{true, false}, results)
	var firstStatement SupplierSettlement
	require.NoError(t, db.Where("supplier_id = ? AND week = ?", a.ID, "2026-09-28").Take(&firstStatement).Error)
	assert.EqualValues(t, 660, firstStatement.TotalQuota)
	balance, err := GetSupplierBalance(db, a.ID)
	require.NoError(t, err)
	assert.Equal(t, SupplierBalance{Available: 660}, balance)
	require.ErrorIs(t, RecalculateSupplierDay(t.Context(), first.Day, boundary), ErrSupplierConflict)
	require.NoError(t, logDB.Callback().Query().Remove(clockProbe))

	// Logs replayed after the bill was issued must survive cleanup and are
	// recognized as a delta at the original day's commission in the next bill.
	insert(sunday, LogTypeRefund, channels[0].Id, 11, 50, "")
	deleted, err = DeleteOldLogBatch(t.Context(), monday.Unix(), 100)
	require.NoError(t, err)
	assert.EqualValues(t, 10, deleted)
	_, err = RunSupplierSettlement(t.Context(), boundary.AddDate(0, 0, 1))
	require.NoError(t, err)
	var late SupplierUsageAdjustment
	require.NoError(t, db.Where("supplier_id = ?", a.ID).Take(&late).Error)
	assert.EqualValues(t, -40, late.Quota)
	assert.Equal(t, "2026-10-05", late.Week)
	assert.Nil(t, late.SettlementID)
	require.NoError(t, db.First(&recalculated, first.ID).Error)
	assert.Equal(t, first, recalculated)

	require.NoError(t, db.Model(&a).Update("status", SupplierSuspended).Error)
	_, err = SaveSupplierPayout(db, a.ID, "account A")
	require.NoError(t, err)
	_, err = CreateSupplierWithdrawal(db, a.ID, 661, "too-much")
	require.ErrorIs(t, err, ErrSupplierConflict)
	const withdrawalProbe = "r30:verify_withdrawal_lock"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(withdrawalProbe, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*SupplierPayout); ok {
			assertLocked("SELECT id FROM suppliers WHERE id = ? FOR UPDATE NOWAIT", a.ID)
		}
	}))
	start = make(chan struct{})
	withdrawals := make([]SupplierWithdrawal, 2)
	for i := range withdrawals {
		jobs.Go(func() {
			<-start
			withdrawals[i], jobErrs[i] = CreateSupplierWithdrawal(db, a.ID, 600, fmt.Sprintf("request-%d", i))
		})
	}
	close(start)
	jobs.Wait()
	require.NoError(t, db.Callback().Query().Remove(withdrawalProbe))
	var winner SupplierWithdrawal
	for i, err := range jobErrs {
		if err == nil {
			require.Zero(t, winner.ID)
			winner = withdrawals[i]
		} else {
			assert.ErrorIs(t, err, ErrSupplierConflict)
		}
	}
	require.NotZero(t, winner.ID)
	replay, err := CreateSupplierWithdrawal(db, a.ID, 600, winner.RequestKey)
	require.NoError(t, err)
	assert.Equal(t, winner.ID, replay.ID)
	_, err = CreateSupplierWithdrawal(db, a.ID, 500, winner.RequestKey)
	require.ErrorIs(t, err, ErrSupplierConflict)
	balance, err = GetSupplierBalance(db, a.ID)
	require.NoError(t, err)
	assert.Equal(t, SupplierBalance{Available: 60, Frozen: 600}, balance)
	_, err = CreateSupplierWithdrawal(db, a.ID, 61, "would-spend-frozen")
	require.ErrorIs(t, err, ErrSupplierConflict)
	var originalEntries []SupplierLedger
	require.NoError(t, db.Where("supplier_id = ?", a.ID).Find(&originalEntries).Error)
	require.Len(t, originalEntries, 2)

	_, err = ReviewSupplierWithdrawal(db, winner.ID, 123, false, "", "account mismatch")
	require.NoError(t, err)
	_, err = ReviewSupplierWithdrawal(db, winner.ID, 123, false, "", "account mismatch")
	require.NoError(t, err)
	balance, err = GetSupplierBalance(db, a.ID)
	require.NoError(t, err)
	assert.Equal(t, SupplierBalance{Available: 660}, balance)

	// Close the next statement while another withdrawal holds the supplier row.
	start = make(chan struct{})
	jobs.Go(func() {
		<-start
		withdrawals[0], jobErrs[0] = CreateSupplierWithdrawal(db, a.ID, 100, "pay-this")
	})
	jobs.Go(func() {
		<-start
		_, jobErrs[1] = RunSupplierSettlement(t.Context(), boundary.AddDate(0, 0, 7))
	})
	close(start)
	jobs.Wait()
	require.NoError(t, jobErrs[0])
	require.NoError(t, jobErrs[1])
	replay, err = CreateSupplierWithdrawal(db, a.ID, 100, "pay-this")
	require.NoError(t, err)
	assert.Equal(t, withdrawals[0].ID, replay.ID)
	var statements []SupplierSettlement
	require.NoError(t, db.Where("supplier_id = ?", a.ID).Order("week").Find(&statements).Error)
	require.Len(t, statements, 2)
	assert.Equal(t, firstStatement, statements[0])
	assert.Equal(t, "2026-10-05", statements[1].Week)
	assert.EqualValues(t, 500, statements[1].UsageQuota)
	assert.EqualValues(t, -40, statements[1].AdjustmentQuota)
	assert.EqualValues(t, 460, statements[1].TotalQuota)
	require.NoError(t, db.First(&late, late.ID).Error)
	require.NotNil(t, late.SettlementID)
	assert.Equal(t, statements[1].ID, *late.SettlementID)
	_, err = ReviewSupplierWithdrawal(db, withdrawals[0].ID, 123, true, " ", "confirmed")
	require.ErrorIs(t, err, ErrSupplierTerms)
	paid, err := ReviewSupplierWithdrawal(db, withdrawals[0].ID, 123, true, "t30-transfer", "")
	require.NoError(t, err)
	assert.Equal(t, "paid", paid.Status)
	assert.Equal(t, "account A", paid.PayoutInfo)
	assert.Empty(t, paid.Note)
	_, err = ReviewSupplierWithdrawal(db, withdrawals[0].ID, 123, true, "t30-transfer", "")
	require.NoError(t, err)
	_, err = ReviewSupplierWithdrawal(db, withdrawals[0].ID, 123, false, "", "wrong")
	require.ErrorIs(t, err, ErrSupplierConflict)
	_, err = AdjustSupplierBalance(db, a.ID, 123, 5, "t30-manual", "reconcile")
	require.NoError(t, err)
	_, err = AdjustSupplierBalance(db, a.ID, 123, 5, "t30-manual", "reconcile")
	require.NoError(t, err)

	var entries []SupplierLedger
	require.NoError(t, db.Where("supplier_id = ?", a.ID).Find(&entries).Error)
	require.Len(t, entries, 8)
	for _, original := range originalEntries {
		assert.Contains(t, entries, original, "posted ledger entry %d must remain intact", original.ID)
	}
	var total SupplierBalance
	for _, entry := range entries {
		total.Available += entry.AvailableDelta
		total.Frozen += entry.FrozenDelta
	}
	balance, err = GetSupplierBalance(db, a.ID)
	require.NoError(t, err)
	assert.Equal(t, SupplierBalance{Available: 1025}, balance)
	assert.Equal(t, total, balance)

	// Shared main/log pool must also work if configured for one connection.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	LOG_DB = db
	sharedDay := boundary.AddDate(0, 0, 7)
	sharedLog := Log{CreatedAt: sharedDay.Unix(), Type: LogTypeConsume, UserId: 11, ChannelId: channels[0].Id,
		Group: groupA, Quota: 100, ModelName: "shared-log-test"}
	require.NoError(t, db.Create(&sharedLog).Error)
	savedLogs = append(savedLogs, sharedLog.Id)
	t.Cleanup(func() { assert.NoError(t, db.Delete(&sharedLog).Error) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, RecalculateSupplierDay(ctx, sharedDay.Format(time.DateOnly), sharedDay.AddDate(0, 0, 1)))
	var sharedUsage SupplierUsageDaily
	require.NoError(t, db.Where("supplier_id = ? AND model_name = ?", a.ID, sharedLog.ModelName).Take(&sharedUsage).Error)
	assert.EqualValues(t, 50, sharedUsage.IncomeQuota)
	var stats []SupplierUsageStat
	stats, err = GetSupplierUsageStats(ctx, a.ID, groupA, sharedDay.Unix(), sharedDay.AddDate(0, 0, 1).Unix())
	require.NoError(t, err)
	require.Len(t, stats, 1)
	require.NotNil(t, stats[0].Revenue)
	assert.Equal(t, sharedUsage.IncomeQuota, *stats[0].Revenue)

	// Recalculation has already closed sharedDay in New York. A late log
	// immediately before that cutoff and a new one at it must land once each.
	LOG_DB = logDB.Table(table)
	cutoff := sharedDay.AddDate(0, 0, 1)
	insert(cutoff.Add(-time.Second), LogTypeConsume, channels[0].Id, 11, 100, groupA)
	insert(cutoff, LogTypeConsume, channels[0].Id, 11, 100, groupA)
	operation_setting.GetGeneralSetting().SiteTimezone = "Asia/Shanghai"
	now := cutoff.AddDate(0, 0, 2)
	ran, err := RunSupplierSettlement(t.Context(), now)
	require.NoError(t, err)
	assert.True(t, ran)
	ran, err = RunSupplierSettlement(t.Context(), now)
	require.NoError(t, err)
	assert.False(t, ran)
	var receiptDays []string
	require.NoError(t, db.Model(&supplierUsageReceipt{}).Where("log_id IN ?", savedLogs[len(savedLogs)-2:]).Order("log_id").Pluck("day", &receiptDays).Error)
	assert.Equal(t, []string{sharedDay.Format(time.DateOnly), cutoff.Format(time.DateOnly)}, receiptDays)
	require.NoError(t, db.First(&recalculated, first.ID).Error)
	assert.Equal(t, first, recalculated)

	t.Run("task supplements and failed log acknowledgement", func(t *testing.T) {
		submitted := now.In(SupplierSettlementLocation()).AddDate(0, 0, 1)
		next := submitted.AddDate(0, 0, 1)
		taskOther := NewLogOther()
		taskOther.SetPublic("task_id", "settlement-task")
		taskOther.SetPublic("pre_consumed_quota", 100)
		taskOther.SetPublic("actual_quota", 130)
		rows := []Log{
			{CreatedAt: submitted.Unix(), ModelName: "task", UserId: 11, Quota: 100},
			{CreatedAt: submitted.Unix(), ModelName: "task", UserId: 11, Quota: 30, Other: taskOther.JSONString()},
			{CreatedAt: next.Unix(), ModelName: "task", UserId: 11, Quota: 30, Other: taskOther.JSONString()},
			{CreatedAt: next.Unix(), ModelName: "task", UserId: a.UserID, Quota: 30, Other: taskOther.JSONString()},
		}
		for i := range rows {
			rows[i].Type, rows[i].Group, rows[i].ChannelId = LogTypeConsume, groupA, channels[0].Id
		}
		require.NoError(t, LOG_DB.Session(&gorm.Session{}).Create(&rows).Error)
		for _, row := range rows {
			savedLogs = append(savedLogs, row.Id)
		}

		const ackProbe = "t30b:fail_acknowledgement"
		require.NoError(t, logDB.Callback().Update().Before("gorm:update").Register(ackProbe, func(tx *gorm.DB) {
			_ = tx.AddError(assert.AnError)
		}))
		t.Cleanup(func() { _ = logDB.Callback().Update().Remove(ackProbe) })
		through := next.AddDate(0, 0, 1)
		ran, err := RunSupplierSettlement(t.Context(), through)
		require.ErrorIs(t, err, assert.AnError)
		assert.True(t, ran)
		require.NoError(t, logDB.Callback().Update().Remove(ackProbe))

		var clock supplierSettlementClock
		require.NoError(t, db.First(&clock, 1).Error)
		assert.Equal(t, through.Format(time.DateOnly), clock.LastRunDay)
		var pending int64
		require.NoError(t, LOG_DB.Session(&gorm.Session{}).Model(&Log{}).Where("id IN ? AND NOT supplier_settled", savedLogs[len(savedLogs)-4:]).Count(&pending).Error)
		assert.EqualValues(t, 4, pending)

		var before []SupplierUsageDaily
		query := db.Where("supplier_id = ? AND model_name = ?", a.ID, "task").Order("day")
		require.NoError(t, query.Find(&before).Error)
		require.Len(t, before, 2)
		assert.Equal(t, submitted.Format(time.DateOnly), before[0].Day)
		assert.EqualValues(t, 1, before[0].Requests)
		assert.EqualValues(t, 130, before[0].PaidQuota)
		assert.EqualValues(t, 65, before[0].IncomeQuota)
		assert.Equal(t, next.Format(time.DateOnly), before[1].Day)
		assert.Zero(t, before[1].Requests)
		assert.Zero(t, before[1].OwnRequests)
		assert.EqualValues(t, 30, before[1].PaidQuota)
		assert.EqualValues(t, 30, before[1].OwnPaidQuota)
		assert.EqualValues(t, 15, before[1].IncomeQuota)

		ran, err = RunSupplierSettlement(t.Context(), through.AddDate(0, 0, 1))
		require.NoError(t, err)
		assert.True(t, ran)
		var after []SupplierUsageDaily
		require.NoError(t, query.Find(&after).Error)
		assert.Equal(t, before, after)
		require.NoError(t, LOG_DB.Session(&gorm.Session{}).Model(&Log{}).Where("id IN ? AND NOT supplier_settled", savedLogs[len(savedLogs)-4:]).Count(&pending).Error)
		assert.Zero(t, pending)
	})

}

func TestSupplierSettlementPendingIndexPostgreSQL(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is required")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { assert.NoError(t, tx.Rollback().Error) })
	require.NoError(t, tx.Exec(`CREATE TEMP TABLE supplier_pending_test (
		id bigint PRIMARY KEY, supplier_settled boolean NOT NULL DEFAULT false,
		created_at bigint NOT NULL, type integer NOT NULL, quota integer NOT NULL)`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO supplier_pending_test
		SELECT i, i <= 299900, i, 2, 100 FROM generate_series(1, 300000) i`).Error)
	require.NoError(t, tx.Exec(`CREATE INDEX supplier_pending_test_idx
		ON supplier_pending_test (supplier_settled, type, created_at, id)`).Error)
	require.NoError(t, tx.Exec("ANALYZE supplier_pending_test").Error)
	table := tx.Table("supplier_pending_test")
	for _, tc := range []struct {
		name       string
		start, end int64
		columns    string
		order      string
		limit      int
		want       string
	}{
		{"late probe", 0, 299951, "created_at", "created_at", 1, `rows=1(\.00)? loops=1`},
		{"daily batch", 299951, 300001, "id, created_at, quota", "created_at, id", 1000, `rows=50(\.00)? loops=1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := supplierBillingLogs(table, LogTypeConsume, tc.start, tc.end, true).
				Select(tc.columns).Order(tc.order).Limit(tc.limit).
				Session(&gorm.Session{DryRun: true}).Find(&[]Log{})
			var lines []string
			require.NoError(t, tx.Raw("EXPLAIN (ANALYZE, BUFFERS) "+query.Statement.SQL.String(),
				query.Statement.Vars...).Scan(&lines).Error)
			plan := strings.Join(lines, "\n")
			t.Log(plan)
			assert.Regexp(t, "Index (Only )?Scan using supplier_pending_test_idx", plan)
			assert.Regexp(t, tc.want, plan)
		})
	}
}
