package model

import (
	"cmp"
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	BatchUpdateTypeUserQuota = iota
	BatchUpdateTypeTokenQuota
	BatchUpdateTypeUsedQuota
	BatchUpdateTypeChannelUsedQuota
	BatchUpdateTypeRequestCount
	BatchUpdateTypeCount
)

const (
	batchUsers = iota
	batchTokens
	batchChannels
	batchKinds
)

const (
	batchShardCount   = 64
	batchChunkSize    = 100
	batchFailureLimit = 5
	batchTimeout      = 10 * time.Second
	batchFilePrefix   = "quota-batch-"
)

type batchDelta struct {
	ID       int
	Quota    int
	Used     int
	Requests int
	Failures int
}

type batchWork struct {
	Receipt string
	Kind    int
	Deltas  []batchDelta
}

type batchShard struct {
	sync.Mutex
	pending [batchKinds]map[int]batchDelta
}

type batchAccumulator struct {
	shards [batchShardCount]batchShard
	// Only the flush worker owns unresolved transactions and receipt cleanup.
	uncertain []batchWork
	cleanup   []string
}

type quotaBatchReceipt struct {
	ID string `gorm:"primaryKey;size:36"`
}

var quotaBatch batchAccumulator
var batchWorkerCancel context.CancelFunc
var batchWorkerDone chan struct{}

func addNewRecord(kind, id, value int) {
	delta := batchDelta{ID: id}
	switch kind {
	case BatchUpdateTypeUserQuota:
		delta.Quota = value
		kind = batchUsers
	case BatchUpdateTypeUsedQuota:
		delta.Used = value
		kind = batchUsers
	case BatchUpdateTypeRequestCount:
		delta.Requests = value
		kind = batchUsers
	case BatchUpdateTypeTokenQuota:
		delta.Quota = value
		kind = batchTokens
	case BatchUpdateTypeChannelUsedQuota:
		delta.Used = value
		kind = batchChannels
	default:
		return
	}
	quotaBatch.add(kind, delta)
}

func (a *batchAccumulator) add(kind int, delta batchDelta) {
	shard := &a.shards[uint(delta.ID)%batchShardCount]
	shard.Lock()
	defer shard.Unlock()
	if shard.pending[kind] == nil {
		shard.pending[kind] = make(map[int]batchDelta)
	}
	old := shard.pending[kind][delta.ID]
	old.ID = delta.ID
	old.Quota = sumBatchDelta(old.Quota, delta.Quota)
	old.Used = sumBatchDelta(old.Used, delta.Used)
	old.Requests = sumBatchDelta(old.Requests, delta.Requests)
	old.Failures = max(old.Failures, delta.Failures)
	shard.pending[kind][delta.ID] = old
}

func sumBatchDelta(old, delta int) int {
	if delta > 0 && old > math.MaxInt-delta {
		common.SysError(common.LogText("batch update overflow: saturated at maximum"))
		return math.MaxInt
	}
	if delta < 0 && old < math.MinInt-delta {
		common.SysError(common.LogText("batch update overflow: saturated at minimum"))
		return math.MinInt
	}
	return old + delta
}

func (a *batchAccumulator) drain() []batchWork {
	var deltas [batchKinds][]batchDelta
	for i := range a.shards {
		shard := &a.shards[i]
		shard.Lock()
		pending := shard.pending
		shard.pending = [batchKinds]map[int]batchDelta{}
		shard.Unlock()
		for kind, entries := range pending {
			for _, delta := range entries {
				if delta.Quota != 0 || delta.Used != 0 || delta.Requests != 0 {
					deltas[kind] = append(deltas[kind], delta)
				}
			}
		}
	}
	var work []batchWork
	for kind, entries := range deltas {
		slices.SortFunc(entries, func(a, b batchDelta) int {
			return cmp.Compare(a.ID, b.ID)
		})
		for chunk := range slices.Chunk(entries, batchChunkSize) {
			work = append(work, batchWork{Receipt: uuid.NewString(), Kind: kind, Deltas: chunk})
		}
	}
	return work
}

// apply commits the receipt and increment together. An unknown commit result must
// be retried with the original receipt and payload.
func (w batchWork) apply(db *gorm.DB) (updateFailed, commitUnknown bool, err error) {
	if len(w.Deltas) == 0 || len(w.Deltas) > batchChunkSize || w.Kind < 0 || w.Kind >= batchKinds {
		return false, false, errors.New("invalid quota batch")
	}
	var claimFailed bool
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&quotaBatchReceipt{ID: w.Receipt}).Error; err != nil {
			claimFailed = true
			return err
		}
		if err := w.update(tx); err != nil {
			updateFailed = true
			return err
		}
		commitUnknown = true
		return nil
	})
	if claimFailed {
		// Check after rollback so a duplicate-key error cannot leave the
		// transaction unusable on PostgreSQL. This also avoids dialect-specific
		// affected-row counts for an upsert that did nothing.
		var receipt quotaBatchReceipt
		if lookup := db.First(&receipt, "id = ?", w.Receipt); lookup.Error == nil {
			return false, false, nil
		}
	}
	return updateFailed, commitUnknown && err != nil, err
}

func (w batchWork) update(tx *gorm.DB) error {
	var target any
	var columns []string
	switch w.Kind {
	case batchUsers:
		target = &User{}
		columns = []string{"used_quota", "request_count"}
		if slices.ContainsFunc(w.Deltas, func(d batchDelta) bool { return d.Quota != 0 }) {
			columns = append(columns, "quota")
		}
	case batchTokens:
		target = &Token{}
		columns = []string{"remain_quota", "used_quota"}
	case batchChannels:
		target = &Channel{}
		columns = []string{"used_quota"}
	}
	ids := make([]int, 0, len(w.Deltas))
	for _, delta := range w.Deltas {
		ids = append(ids, delta.ID)
	}
	updates := make(map[string]any, len(columns)+1)
	for _, column := range columns {
		var expression strings.Builder
		expression.WriteString(column)
		operator := " + "
		if w.Kind == batchTokens && column == "used_quota" {
			operator = " - "
		}
		expression.WriteString(operator + "CASE id")
		args := make([]any, 0, 2*len(w.Deltas))
		for _, delta := range w.Deltas {
			value := delta.Used
			switch {
			case column == "request_count":
				value = delta.Requests
			case w.Kind == batchTokens || column == "quota":
				value = delta.Quota
			}
			expression.WriteString(" WHEN ? THEN CAST(? AS DECIMAL(20,0))")
			args = append(args, delta.ID, value)
		}
		expression.WriteString(" ELSE 0 END")
		updates[column] = gorm.Expr(expression.String(), args...)
	}
	if w.Kind == batchTokens {
		updates["accessed_time"] = common.GetTimestamp()
	}
	return tx.Model(target).Where("id IN ?", ids).Updates(updates).Error
}

func (a *batchAccumulator) flush(db *gorm.DB) {
	for i, work := range a.uncertain {
		if _, _, err := work.apply(db); err != nil {
			common.SysError(common.LogText("quota batch receipt %s remains unresolved: %v", work.Receipt, err))
		} else {
			a.cleanup = append(a.cleanup, work.Receipt)
			a.uncertain[i] = batchWork{}
		}
	}
	a.uncertain = slices.DeleteFunc(a.uncertain, func(w batchWork) bool { return len(w.Deltas) == 0 })

	for _, work := range a.drain() {
		a.flushWork(db, work)
	}
	a.removeReceipts(db)
}

func (a *batchAccumulator) flushWork(db *gorm.DB, work batchWork) {
	updateFailed, unknown, err := work.apply(db)
	if err == nil {
		a.cleanup = append(a.cleanup, work.Receipt)
		return
	}
	if unknown {
		a.uncertain = append(a.uncertain, work)
		common.SysError(common.LogText("quota batch commit %s unresolved: %v", work.Receipt, err))
		return
	}
	if updateFailed && db.Statement.Context.Err() == nil && len(work.Deltas) > 1 {
		middle := len(work.Deltas) / 2
		a.flushWork(db, batchWork{Receipt: uuid.NewString(), Kind: work.Kind, Deltas: work.Deltas[:middle]})
		a.flushWork(db, batchWork{Receipt: uuid.NewString(), Kind: work.Kind, Deltas: work.Deltas[middle:]})
		return
	}
	alert := false
	for _, delta := range work.Deltas {
		delta.Failures = min(delta.Failures+1, batchFailureLimit)
		alert = alert || delta.Failures == batchFailureLimit
		a.add(work.Kind, delta)
	}
	message := common.LogText("quota batch type %d retained %d rows for retry: %v", work.Kind, len(work.Deltas), err)
	if alert {
		common.SysError(message)
	} else {
		common.SysLog(message)
	}
}

func (a *batchAccumulator) removeReceipts(db *gorm.DB) {
	// An abandoned receipt is harmless. Keep cleanup bounded during outages.
	for ids := range slices.Chunk(a.cleanup, batchChunkSize) {
		if err := db.Where("id IN ?", ids).Delete(&quotaBatchReceipt{}).Error; err != nil {
			common.SysError(common.LogText("quota batch receipt cleanup failed: %v", err))
			break
		}
	}
	a.cleanup = nil
}

func batchUpdate() {
	ctx, cancel := context.WithTimeout(context.Background(), batchTimeout)
	defer cancel()
	quotaBatch.flush(DB.WithContext(ctx))
}

func batchSpoolDir() string {
	if dir := *common.LogDir; dir != "" {
		return dir
	}
	return "."
}

func InitBatchUpdater() error {
	ctx, cancel := context.WithTimeout(context.Background(), batchTimeout)
	defer cancel()
	if err := DB.WithContext(ctx).AutoMigrate(&quotaBatchReceipt{}); err != nil {
		return err
	}
	if err := replayQuotaBatches(DB.WithContext(ctx), batchSpoolDir()); err != nil {
		common.SysError(common.LogText("quota batch startup replay pending: %v", err))
	}
	batchWorkerDone = make(chan struct{})
	workerContext, stop := context.WithCancel(context.Background())
	batchWorkerCancel = stop
	go func() {
		defer close(batchWorkerDone)
		ticker := time.NewTicker(time.Duration(max(1, common.BatchUpdateInterval)) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-workerContext.Done():
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(workerContext, batchTimeout)
				db := DB.WithContext(ctx)
				quotaBatch.flush(db)
				if err := replayQuotaBatches(db, batchSpoolDir()); err != nil {
					common.SysError(common.LogText("quota batch file replay pending: %v", err))
				}
				cancel()
			}
		}
	}()
	return nil
}

func ShutdownBatchUpdater() error {
	batchWorkerCancel()
	<-batchWorkerDone
	ctx, cancel := context.WithTimeout(context.Background(), batchTimeout)
	defer cancel()
	return quotaBatch.shutdown(DB.WithContext(ctx), batchSpoolDir())
}

func (a *batchAccumulator) shutdown(db *gorm.DB, dir string) error {
	a.flush(db)
	work := append(a.uncertain, a.drain()...)
	if len(work) == 0 {
		return nil
	}
	data, err := common.Marshal(work)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".quota-batch-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	path := filepath.Join(dir, batchFilePrefix+uuid.NewString()+".json")
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncBatchDirectory(dir)
}

func syncBatchDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func replayQuotaBatches(db *gorm.DB, dir string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var firstErr error
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasPrefix(file.Name(), batchFilePrefix) || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		if err := db.Statement.Context.Err(); err != nil {
			return errors.Join(firstErr, err)
		}
		if err := replayBatchFile(db, filepath.Join(dir, file.Name())); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func replayBatchFile(db *gorm.DB, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var work []batchWork
	if err := common.Unmarshal(data, &work); err != nil {
		return err
	}
	var applyErr error
	for _, item := range work {
		if _, _, err := item.apply(db); err != nil && applyErr == nil {
			applyErr = err
		}
	}
	if applyErr != nil {
		return applyErr
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := syncBatchDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	// Keep replay receipts: another process may already have read the same
	// file, or an operator may restore it from backup.
	return nil
}

func RecordExist(err error) (bool, error) {
	if err == nil {
		return true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return false, err
}

func shouldUpdateRedis(fromDB bool, err error) bool {
	return common.RedisEnabled && fromDB && err == nil
}
