package model

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	chproto "github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/QuantumNous/new-api/common"
	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	sqlitecodes "modernc.org/sqlite/lib"
)

const logWriteTimeout = 3 * time.Second

var activeLogWriter atomic.Pointer[logWriter]

type queuedLog struct {
	Log Log    `json:"log"`
	Key string `json:"key"`

	// Persist only IP addresses already authorized by the user's settings.
	candidateIP string
}

type overflowLog struct {
	entry queuedLog
	next  *overflowLog
}

type LogWriterStats struct {
	Enqueued uint64 `json:"enqueued"`
	Written  uint64 `json:"written"`
	Retries  uint64 `json:"retries"`
	Spooled  uint64 `json:"spooled"`
	Isolated uint64 `json:"isolated"`
	Queued   int64  `json:"queued"`
}

type logWriter struct {
	config common.LogWriterConfig
	db     *gorm.DB
	users  *gorm.DB

	queues    []chan queuedLog
	overflow  atomic.Pointer[overflowLog]
	spoolWake chan struct{}
	stop      chan struct{}
	done      chan struct{}
	accepting atomic.Bool
	producers atomic.Int64
	stopOnce  sync.Once

	writeCtx   context.Context
	cancel     context.CancelFunc
	spoolUntil atomic.Int64

	enqueued atomic.Uint64
	written  atomic.Uint64
	retries  atomic.Uint64
	spooled  atomic.Uint64
	isolated atomic.Uint64
	queued   atomic.Int64
	lost     atomic.Int64
}

func StartLogWriter() {
	config := common.GetLogWriterConfig()
	if config.Enabled && common.IsMasterNode && LOG_DB.Dialector.Name() == "clickhouse" {
		// MergeTree deduplication is disabled by default for non-replicated tables.
		ctx, cancel := context.WithTimeout(context.Background(), logWriteTimeout)
		err := LOG_DB.WithContext(ctx).Exec("ALTER TABLE logs MODIFY SETTING non_replicated_deduplication_window = 10000").Error
		cancel()
		if err != nil {
			common.SysError(fmt.Sprintf("configure ClickHouse relay log deduplication: %v", err))
		}
	}
	activeLogWriter.Store(newLogWriter(config, LOG_DB, DB))
}

func StopLogWriter() {
	if writer := activeLogWriter.Load(); writer != nil {
		defer activeLogWriter.CompareAndSwap(writer, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := writer.shutdown(ctx); err != nil {
			common.SysError(err.Error())
		}
	}
}

func GetLogWriterStats() LogWriterStats {
	if w := activeLogWriter.Load(); w != nil {
		return LogWriterStats{
			Enqueued: w.enqueued.Load(),
			Written:  w.written.Load(),
			Retries:  w.retries.Load(),
			Spooled:  w.spooled.Load(),
			Isolated: w.isolated.Load(),
			Queued:   w.queued.Load(),
		}
	}
	return LogWriterStats{}
}

func newLogWriter(config common.LogWriterConfig, db, users *gorm.DB) *logWriter {
	writeCtx, cancel := context.WithCancel(context.Background())
	w := &logWriter{
		config: config, db: db, users: users, writeCtx: writeCtx, cancel: cancel,
		stop: make(chan struct{}), done: make(chan struct{}), spoolWake: make(chan struct{}, 1),
	}
	w.accepting.Store(config.Enabled)
	var workers sync.WaitGroup
	if config.Enabled {
		w.queues = make([]chan queuedLog, config.Workers)
		for i := range w.queues {
			capacity := (config.Capacity + config.Workers - 1 - i) / config.Workers
			queue := make(chan queuedLog, capacity)
			w.queues[i] = queue
			workers.Go(func() { w.writeLoop(queue) })
		}
		workers.Go(w.spillOverflow)
	}
	workers.Go(w.replayLoop)
	go func() {
		workers.Wait()
		close(w.done)
	}()
	return w
}

func (w *logWriter) enqueue(entry queuedLog) {
	w.producers.Add(1)
	defer w.producers.Add(-1)
	if !w.accepting.Load() {
		w.lost.Add(1)
		return
	}
	id := uuid.New()
	entry.Key = id.String()
	entry.Log.truncateRelayFields(w.db.Dialector.Name())
	w.enqueued.Add(1)
	w.queued.Add(1)
	queue := w.queues[int(id[0])%len(w.queues)]
	select {
	case queue <- entry:
	default:
		// A separate disk worker keeps filesystem latency off the request path.
		node := &overflowLog{entry: entry}
		for {
			node.next = w.overflow.Load()
			if w.overflow.CompareAndSwap(node.next, node) {
				break
			}
		}
		select {
		case w.spoolWake <- struct{}{}:
		default:
		}
	}
}

func (w *logWriter) shutdown(ctx context.Context) error {
	w.stopOnce.Do(func() {
		deadline, ok := ctx.Deadline()
		if !ok {
			deadline = time.Now().Add(10 * time.Second)
		}
		w.spoolUntil.Store(deadline.UnixNano())
		w.accepting.Store(false)
		go func() {
			// Reserve the second half of the budget for the disk fallback.
			timer := time.AfterFunc(time.Until(deadline)/2, w.cancel)
			defer timer.Stop()
			for w.producers.Load() != 0 {
				time.Sleep(time.Millisecond)
			}
			close(w.stop)
			<-w.done
			w.cancel()
		}()
	})
	select {
	case <-w.done:
		if lost := w.lost.Load(); lost != 0 {
			return fmt.Errorf("relay log shutdown left %d logs unwritten", lost)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("relay log shutdown with %d queued: %w", w.queued.Load(), ctx.Err())
	}
}

func (w *logWriter) writeLoop(queue <-chan queuedLog) {
	ticker := time.NewTicker(w.config.Interval)
	defer ticker.Stop()
	batch := make([]queuedLog, 0, w.config.BatchSize)
	draining := false
	for {
		if draining {
			select {
			case entry := <-queue:
				batch = append(batch, entry)
			default:
				w.flushBatch(batch)
				return
			}
		} else {
			select {
			case entry := <-queue:
				batch = append(batch, entry)
			case <-ticker.C:
				w.flushBatch(batch)
				clear(batch)
				batch = batch[:0]
			case <-w.stop:
				draining = true
			}
		}
		if len(batch) == w.config.BatchSize {
			w.flushBatch(batch)
			clear(batch)
			batch = batch[:0]
		}
	}
}

func (w *logWriter) flushBatch(batch []queuedLog) {
	if len(batch) == 0 {
		return
	}
	w.resolveLogIPs(w.writeCtx, batch)
	for delay := 50 * time.Millisecond; w.writeCtx.Err() == nil; delay = min(delay*2, 2*time.Second) {
		if err := w.insertOrIsolate(batch); err == nil {
			w.queued.Add(-int64(len(batch)))
			return
		} else if delay == 50*time.Millisecond {
			common.SysError(fmt.Sprintf("insert relay log batch: %v", err))
		}
		w.retries.Add(1)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-w.writeCtx.Done():
			timer.Stop()
		}
	}
	w.persist(batch)
}

func (w *logWriter) resolveLogIPs(ctx context.Context, batch []queuedLog) {
	var settings []struct {
		Id      int
		Setting sql.NullString
	}
	var userIDs []int
	seen := make(map[int]bool)
	for _, entry := range batch {
		if _, exists := seen[entry.Log.UserId]; entry.candidateIP != "" && !exists {
			userIDs = append(userIDs, entry.Log.UserId)
			seen[entry.Log.UserId] = false
		}
	}
	if len(userIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, logWriteTimeout)
	defer cancel()
	if w.users != nil && w.users.WithContext(ctx).Model(&User{}).Select("id", "setting").Where("id IN ?", userIDs).Find(&settings).Error == nil {
		for _, record := range settings {
			user := UserBase{Setting: record.Setting.String}
			seen[record.Id] = user.GetSetting().RecordIpLog
		}
		for i := range batch {
			if batch[i].candidateIP != "" && seen[batch[i].Log.UserId] {
				batch[i].Log.Ip = batch[i].candidateIP
				if w.db.Dialector.Name() == "mysql" {
					batch[i].Log.Ip = truncateLogString(batch[i].Log.Ip, 191)
				}
			}
		}
	}
}

func (w *logWriter) insert(batch []queuedLog) error {
	ctx, cancel := context.WithTimeout(w.writeCtx, logWriteTimeout)
	defer cancel()
	logs := make([]Log, len(batch))
	for i := range batch {
		logs[i] = batch[i].Log
		logs[i].WriteId = &batch[i].Key
	}

	db := w.db.WithContext(ctx).Session(&gorm.Session{CreateBatchSize: len(batch)})
	if db.Dialector.Name() == "clickhouse" {
		// Keep batch membership and ordering stable across retry and replay.
		hash := sha256.New()
		for _, entry := range batch {
			_, _ = io.WriteString(hash, entry.Key)
		}
		ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
			"insert_deduplicate":         1,
			"insert_deduplication_token": fmt.Sprintf("%x", hash.Sum(nil)),
		}))
		db = db.WithContext(ctx).Omit("WriteId")
	} else {
		db = db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "write_id"}},
			DoNothing: true,
		})
	}
	result := db.Create(&logs)
	if result.Error == nil {
		rows := result.RowsAffected
		if db.Dialector.Name() == "clickhouse" {
			// The ClickHouse GORM callback does not set RowsAffected.
			rows = int64(len(logs))
		}
		w.written.Add(uint64(rows))
	}
	return result.Error
}

// Split only on data or constraint errors. An unavailable or misconfigured
// database must keep its batches eligible for retry.
func isRelayLogRowError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1048, 1062, 1264, 1292, 1366, 1406, 1451, 1452, 3819:
			// Null, duplicate, out of range, invalid value, length, FK or check.
			return true
		}
	}
	var sqliteErr *sqlitedriver.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case sqlitecodes.SQLITE_CONSTRAINT, sqlitecodes.SQLITE_MISMATCH, sqlitecodes.SQLITE_TOOBIG:
			return true
		}
	}
	var chErr *clickhouse.Exception
	if errors.As(err, &chErr) {
		switch chproto.Error(chErr.Code) {
		case chproto.ErrViolatedConstraint, chproto.ErrSizeOfFixedStringDoesntMatch,
			chproto.ErrValueIsOutOfRangeOfDataType, chproto.ErrCannotInsertNullInOrdinaryColumn:
			return true
		}
	}
	return false
}

func (w *logWriter) insertOrIsolate(batch []queuedLog) error {
	err := w.insert(batch)
	if err == nil {
		return nil
	}
	if !isRelayLogRowError(err) {
		return sanitizeDBError(err)
	}
	if len(batch) > 1 {
		mid := len(batch) / 2
		return errors.Join(w.insertOrIsolate(batch[:mid]), w.insertOrIsolate(batch[mid:]))
	}
	if err := w.spoolBatch(batch, filepath.Join(w.config.SpoolDir, "isolated"), batch[0].Key+".jsonl"); err != nil {
		return fmt.Errorf("isolate relay log %s: %w", batch[0].Key, err)
	}
	return nil
}

func (w *logWriter) spillOverflow() {
	batch := make([]queuedLog, 0, w.config.BatchSize)
	for {
		select {
		case <-w.spoolWake:
		case <-w.stop:
		}
		for node := w.overflow.Swap(nil); node != nil; node = node.next {
			batch = append(batch, node.entry)
			if len(batch) == w.config.BatchSize {
				w.resolveLogIPs(w.writeCtx, batch)
				w.persist(batch)
				clear(batch)
				batch = batch[:0]
			}
		}
		if len(batch) > 0 {
			w.resolveLogIPs(w.writeCtx, batch)
			w.persist(batch)
			clear(batch)
			batch = batch[:0]
		}
		select {
		case <-w.stop:
			if w.overflow.Load() == nil {
				return
			}
		default:
		}
	}
}

func (w *logWriter) persist(batch []queuedLog) {
	for delay := 50 * time.Millisecond; ; delay = min(delay*2, time.Second) {
		if err := w.spoolBatch(batch, w.config.SpoolDir, ""); err == nil {
			w.spooled.Add(uint64(len(batch)))
			w.queued.Add(-int64(len(batch)))
			return
		} else if delay == 50*time.Millisecond {
			common.SysError(fmt.Sprintf("persist relay log batch: %v", err))
		}
		deadline := w.spoolUntil.Load()
		if deadline != 0 && time.Now().Add(delay).UnixNano() >= deadline {
			w.lost.Add(int64(len(batch)))
			return
		}
		time.Sleep(delay)
	}
}

// Publish an immutable file only after the final JSON line is written and synced.
func (w *logWriter) spoolBatch(batch []queuedLog, dir, isolationName string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "relay-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	buf := bufio.NewWriter(file)
	for _, entry := range batch {
		data, err := common.Marshal(entry)
		if err != nil {
			return err
		}
		if _, err := buf.Write(data); err != nil {
			return err
		}
		if err := buf.WriteByte('\n'); err != nil {
			return err
		}
	}
	if err := buf.Flush(); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if isolationName != "" {
		// Publish once per write ID, including after an interrupted replay.
		err := os.Link(file.Name(), filepath.Join(dir, isolationName))
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		if err == nil {
			w.isolated.Add(1)
		}
		return err
	}
	return os.Rename(file.Name(), strings.TrimSuffix(file.Name(), ".tmp")+".jsonl")
}

func (w *logWriter) replayLoop() {
	// Replay runs separately so a database outage never stalls disk spilling.
	for delay := time.Duration(0); ; {
		timer := time.NewTimer(delay)
		select {
		case <-w.stop:
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := w.replay(); err != nil {
			if delay <= w.config.Interval {
				common.SysError(fmt.Sprintf("replay relay log spool: %v", err))
			}
			w.retries.Add(1)
			delay = min(max(w.config.Interval, delay*2), 2*time.Second)
		} else {
			delay = w.config.Interval
		}
	}
}

func (w *logWriter) replay() error {
	files, err := os.ReadDir(w.config.SpoolDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var firstErr error
	for _, entry := range files {
		select {
		case <-w.stop:
			return firstErr
		default:
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "relay-") || !strings.HasSuffix(name, ".jsonl") || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(w.config.SpoolDir, name)
		batch, err := readLogSpool(path)
		if err == nil {
			err = w.insertOrIsolate(batch)
		}
		if err == nil {
			err = os.Remove(path)
		}
		if firstErr == nil && err != nil && !errors.Is(err, os.ErrNotExist) {
			firstErr = fmt.Errorf("%s: %w", name, err)
		}
	}
	return firstErr
}

func readLogSpool(path string) ([]queuedLog, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	var batch []queuedLog
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 && len(batch) > 0 {
			return batch, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read relay log spool %s: %w", path, err)
		}
		var entry queuedLog
		if err := common.Unmarshal(line, &entry); err != nil {
			return nil, fmt.Errorf("decode relay log spool %s: %w", path, err)
		}
		if _, err := uuid.Parse(entry.Key); err != nil {
			return nil, fmt.Errorf("invalid relay log spool key in %s: %w", path, err)
		}
		batch = append(batch, entry)
	}
}
