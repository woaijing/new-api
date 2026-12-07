package model

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRelayLogWriterPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	mode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(mode) })
	recorder := &migrationSQLRecorder{}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: recorder})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	var version, schema string
	require.NoError(t, db.Raw("SELECT version()").Scan(&version).Error)
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	t.Logf("database version: %s, schema: %s", version, schema)

	// Roll back the migration fixture so no pre-existing logs table is changed.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.AutoMigrate(&Log{}))
	require.NoError(t, tx.Migrator().DropColumn(&Log{}, "write_id"))
	require.NoError(t, tx.Migrator().DropColumn(&Log{}, "supplier_settled"))
	require.NoError(t, tx.Exec("INSERT INTO logs (request_id, quota) VALUES (?, ?)", "existing", 175).Error)
	require.NoError(t, tx.AutoMigrate(&Log{}))
	var original Log
	require.NoError(t, tx.Where("request_id = ?", "existing").First(&original).Error)
	assert.Equal(t, 175, original.Quota)
	assert.Nil(t, original.WriteId)
	assert.False(t, original.SupplierSettled)
	recorder.reset()
	require.NoError(t, tx.AutoMigrate(&Log{}))
	assert.Empty(t, recorder.schemaMutations())
	require.True(t, tx.Migrator().HasIndex(&Log{}, "idx_logs_supplier_pending"))
	require.True(t, tx.Migrator().HasIndex(&Log{}, "idx_logs_request_id"))
	require.True(t, tx.Migrator().HasIndex(&Log{}, "idx_logs_write_id"))
	require.NoError(t, tx.Rollback().Error)

	// Use the independent log handle and a dedicated table in the supplied schema.
	db = db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	db = db.Table("t07_writer_logs").Session(&gorm.Session{})
	require.NoError(t, db.AutoMigrate(&Log{}))
	t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable("t07_writer_logs")) })
	// PostgreSQL index names are schema-wide. If logs already exists,
	// AutoMigrate's IF NOT EXISTS can skip the index on our test table.
	if !db.Migrator().HasIndex(&Log{}, "idx_logs_write_id") {
		require.NoError(t, db.Exec("CREATE UNIQUE INDEX t07_writer_logs_write_id ON t07_writer_logs (write_id)").Error)
	}
	require.NoError(t, db.Exec("ALTER TABLE t07_writer_logs ADD CHECK (request_id <> 'rejected')").Error)

	t.Run("request and 10000 rows", func(t *testing.T) {
		var inserts atomic.Int64
		type callerSQLKey struct{}
		var inCaller atomic.Bool
		record := func(tx *gorm.DB) {
			if tx.Statement.Context.Value(callerSQLKey{}) == true {
				inCaller.Store(true)
			}
		}
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("t07:caller_query", record))
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("t07:batch_count", func(tx *gorm.DB) {
			record(tx)
			inserts.Add(1)
		}))
		t.Cleanup(func() {
			_ = db.Callback().Query().Remove("t07:caller_query")
			_ = db.Callback().Create().Remove("t07:batch_count")
		})

		config := common.LogWriterConfig{Enabled: true, Capacity: 10000, BatchSize: 250, Interval: time.Minute, Workers: 1, SpoolDir: t.TempDir()}
		writer := newLogWriter(config, db, db)
		previousWriter := activeLogWriter.Swap(writer)
		oldDB, oldLogDB := DB, LOG_DB
		requestDB := db.WithContext(context.WithValue(context.Background(), callerSQLKey{}, true))
		DB, LOG_DB = requestDB, requestDB
		previousExport := common.DataExportEnabled
		previousConsume := common.LogConsumeEnabled
		common.DataExportEnabled = false
		common.LogConsumeEnabled = true
		t.Cleanup(func() {
			activeLogWriter.Store(previousWriter)
			DB, LOG_DB = oldDB, oldLogDB
			common.DataExportEnabled = previousExport
			common.LogConsumeEnabled = previousConsume
		})
		t.Cleanup(func() { stopTestLogWriter(t, writer, 10*time.Second) })
		var producers sync.WaitGroup
		for i := range 8 {
			producers.Go(func() {
				for j := i; j < 10000; j += 8 {
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest("POST", "/", nil)
					c.Set(common.RequestIdKey, fmt.Sprintf("req-%05d", j))
					c.Set(common.UpstreamRequestIdKey, "upstream")
					c.Set("username", "alice")
					common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{RecordIpLog: j%2 == 0})
					RecordConsumeLog(c, 42, RecordConsumeLogParams{
						ModelName: "queued", Quota: j + 1, PromptTokens: 3, CompletionTokens: 2,
						ChannelId: 4, TokenId: 7, TokenName: "token", IsStream: true, Group: "default", UseTimeSeconds: 13,
					})
				}
			})
		}
		producers.Wait()
		stopTestLogWriter(t, writer, 10*time.Second)
		require.False(t, inCaller.Load())
		require.EqualValues(t, 40, inserts.Load())
		require.EqualValues(t, 10000, writer.written.Load())
		var rows []Log
		require.NoError(t, db.Order("request_id").Find(&rows).Error)
		require.Len(t, rows, 10000)
		for i := range rows {
			row := &rows[i]
			require.NotNil(t, row.WriteId)
			ip := ""
			if i%2 == 0 {
				ip = "192.0.2.1"
			}
			require.Equal(t, Log{
				Id: row.Id, UserId: 42, CreatedAt: row.CreatedAt, Type: LogTypeConsume,
				Username: "alice", ModelName: "queued", Quota: i + 1, PromptTokens: 3, CompletionTokens: 2,
				ChannelId: 4, TokenId: 7, TokenName: "token", IsStream: true, Group: "default", UseTime: 13,
				Ip: ip, RequestId: fmt.Sprintf("req-%05d", i), UpstreamRequestId: "upstream",
				WriteId: row.WriteId,
			}, *row)
			require.Positive(t, row.CreatedAt)
		}
		require.NoError(t, db.Where("model_name = ?", "queued").Delete(&Log{}).Error)
	})

	t.Run("partial batch flushes before shutdown", func(t *testing.T) {
		config := common.LogWriterConfig{Enabled: true, Capacity: 2, BatchSize: 2, Interval: 10 * time.Millisecond, Workers: 1, SpoolDir: t.TempDir()}
		writer := newLogWriter(config, db, nil)
		t.Cleanup(func() { stopTestLogWriter(t, writer, 2*time.Second) })

		writer.enqueue(queuedLog{Log: Log{RequestId: "timer-flush", Quota: 17}})
		require.Eventually(t, func() bool { return writer.written.Load() == 1 }, 2*time.Second, 10*time.Millisecond,
			"a partial batch should be visible without shutdown or another request")
		var row Log
		require.NoError(t, db.Where("request_id = ?", "timer-flush").First(&row).Error)
		assert.Equal(t, 17, row.Quota)
	})

	t.Run("ip setting resolved in background", func(t *testing.T) {
		users := db.Session(&gorm.Session{NewDB: true}).Table("t07_writer_users")
		require.NoError(t, users.Exec("CREATE TABLE t07_writer_users (id integer PRIMARY KEY, setting text, deleted_at timestamp)").Error)
		t.Cleanup(func() { assert.NoError(t, users.Migrator().DropTable("t07_writer_users")) })
		require.NoError(t, users.Exec("INSERT INTO t07_writer_users (id, setting) VALUES (?, ?), (?, ?)",
			41, `{"record_ip_log":true}`, 42, `{"record_ip_log":false}`).Error)

		config := common.LogWriterConfig{Enabled: true, Capacity: 2, BatchSize: 2, Interval: time.Minute, Workers: 1, SpoolDir: t.TempDir()}
		writer := newLogWriter(config, db, users)
		previousWriter := activeLogWriter.Swap(writer)
		t.Cleanup(func() { activeLogWriter.Store(previousWriter) })
		t.Cleanup(func() { stopTestLogWriter(t, writer, 2*time.Second) })
		for _, userID := range []int{41, 42} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/", nil)
			c.Set(common.RequestIdKey, fmt.Sprintf("ip-setting-%d", userID))
			RecordErrorLog(c, userID, 0, "test", "", "upstream failed", 0, 0, false, "", nil)
		}
		stopTestLogWriter(t, writer, 2*time.Second)

		var rows []Log
		require.NoError(t, db.Where("request_id LIKE ?", "ip-setting-%").Order("user_id").Find(&rows).Error)
		require.Len(t, rows, 2)
		assert.Equal(t, "192.0.2.1", rows[0].Ip)
		assert.Empty(t, rows[1].Ip)
	})

	t.Run("outage overflow shutdown and replay", func(t *testing.T) {
		var outage atomic.Bool
		outage.Store(true)
		attempted := make(chan struct{}, 1)
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("t07:outage", func(tx *gorm.DB) {
			if outage.Load() {
				_ = tx.AddError(errors.New("injected database outage"))
				select {
				case attempted <- struct{}{}:
				default:
				}
			}
		}))
		t.Cleanup(func() { _ = db.Callback().Create().Remove("t07:outage") })

		config := common.LogWriterConfig{Enabled: true, Capacity: 2, BatchSize: 2, Interval: 10 * time.Millisecond, Workers: 1, SpoolDir: t.TempDir()}
		writer := newLogWriter(config, db, nil)
		t.Cleanup(func() { stopTestLogWriter(t, writer, 2*time.Second) })
		const count = 30
		submit := func(i int) {
			writer.enqueue(queuedLog{Log: Log{RequestId: fmt.Sprintf("outage-%02d", i), Quota: i + 1}})
		}
		submit(0)
		submit(1)
		select {
		case <-attempted:
		case <-time.After(5 * time.Second):
			t.Fatal("writer did not attempt the first batch")
		}
		submitted := make(chan struct{})
		go func() {
			defer close(submitted)
			for i := 2; i < count; i++ {
				submit(i)
			}
		}()
		select {
		case <-submitted:
		case <-time.After(5 * time.Second):
			t.Fatal("enqueue waited for the unavailable database")
		}
		require.Eventually(t, func() bool { return writer.spooled.Load() >= count-4 }, 5*time.Second, 5*time.Millisecond)

		outage.Store(false)
		require.Eventually(t, func() bool { return writer.written.Load() == count }, 5*time.Second, 5*time.Millisecond)
		outage.Store(true)
		submit(count)
		submit(count + 1)
		stopTestLogWriter(t, writer, 2*time.Second)
		require.Zero(t, writer.queued.Load())
		require.Positive(t, writer.retries.Load())

		outage.Store(false)
		restarted := newLogWriter(config, db, nil)
		t.Cleanup(func() { stopTestLogWriter(t, restarted, 2*time.Second) })
		require.Eventually(t, func() bool { return restarted.written.Load() == 2 }, 5*time.Second, 5*time.Millisecond)
		stopTestLogWriter(t, restarted, 2*time.Second)
		files, err := os.ReadDir(config.SpoolDir)
		require.NoError(t, err)
		require.Empty(t, files)
		var rows []Log
		require.NoError(t, db.Where("request_id LIKE ?", "outage-%").Order("request_id").Find(&rows).Error)
		require.Len(t, rows, count+2)
		for i, row := range rows {
			assert.Equal(t, i+1, row.Quota)
		}
	})

	t.Run("committed but not acknowledged", func(t *testing.T) {
		config := common.LogWriterConfig{BatchSize: 2, Interval: 10 * time.Millisecond, SpoolDir: t.TempDir()}
		batch := []queuedLog{
			{Key: uuid.NewString(), Log: Log{RequestId: "shared-request", Quota: 5}},
			{Key: uuid.NewString(), Log: Log{RequestId: "shared-request", Quota: 9}},
		}
		writer := &logWriter{config: config, db: db, writeCtx: context.Background()}
		require.NoError(t, writer.spoolBatch(batch, config.SpoolDir, ""))
		require.NoError(t, writer.insert(batch))
		// Leave the file behind as if the process exited before acknowledging.
		restarted := newLogWriter(config, db, nil)
		t.Cleanup(func() { stopTestLogWriter(t, restarted, 2*time.Second) })
		require.Eventually(t, func() bool {
			files, err := os.ReadDir(config.SpoolDir)
			return err == nil && len(files) == 0
		}, 5*time.Second, 5*time.Millisecond)
		stopTestLogWriter(t, restarted, 2*time.Second)
		assert.Zero(t, restarted.written.Load())
		var rows []Log
		require.NoError(t, db.Where("request_id = ?", "shared-request").Order("quota").Find(&rows).Error)
		require.Len(t, rows, 2)
		assert.Equal(t, 5, rows[0].Quota)
		assert.Equal(t, 9, rows[1].Quota)
	})

	t.Run("truncates request IDs and isolates a rejected live row", func(t *testing.T) {
		config := common.LogWriterConfig{Enabled: true, Capacity: 3, BatchSize: 3, Interval: time.Minute, Workers: 1, SpoolDir: t.TempDir()}
		writer := newLogWriter(config, db, nil)
		t.Cleanup(func() { stopTestLogWriter(t, writer, 2*time.Second) })

		writer.enqueue(queuedLog{Log: Log{RequestId: "healthy", UpstreamRequestId: strings.Repeat("界", 129)}})
		writer.enqueue(queuedLog{Log: Log{RequestId: "rejected", Quota: 27}})
		writer.enqueue(queuedLog{Log: Log{RequestId: strings.Repeat("界", 65)}})
		stopTestLogWriter(t, writer, 2*time.Second)

		assert.EqualValues(t, 2, writer.written.Load())
		assert.EqualValues(t, 1, writer.isolated.Load())
		assert.Zero(t, writer.queued.Load())
		assert.Zero(t, writer.retries.Load())
		var rows []Log
		require.NoError(t, db.Where("request_id IN ?", []string{"healthy", "rejected", strings.Repeat("界", 64)}).Find(&rows).Error)
		var storedIDs []string
		for _, row := range rows {
			storedIDs = append(storedIDs, row.RequestId)
			if row.RequestId == "healthy" {
				assert.Equal(t, strings.Repeat("界", 128), row.UpstreamRequestId)
			}
		}
		assert.ElementsMatch(t, []string{"healthy", strings.Repeat("界", 64)}, storedIDs)
		dir := filepath.Join(config.SpoolDir, "isolated")
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, files, 1)
		isolated, err := readLogSpool(filepath.Join(dir, files[0].Name()))
		require.NoError(t, err)
		require.Len(t, isolated, 1)
		assert.Equal(t, Log{RequestId: "rejected", Quota: 27}, isolated[0].Log)
	})

	t.Run("replay continues after an earlier file fails", func(t *testing.T) {
		spoolDir := t.TempDir()
		writer := &logWriter{config: common.LogWriterConfig{SpoolDir: spoolDir}, db: db, writeCtx: context.Background()}
		bad := queuedLog{Key: uuid.NewString(), Log: Log{RequestId: "legacy-bad", UpstreamRequestId: strings.Repeat("x", 129)}}
		mixed := []queuedLog{bad, {Key: uuid.NewString(), Log: Log{RequestId: "legacy-healthy"}}}
		healthy := []queuedLog{{Key: uuid.NewString(), Log: Log{RequestId: "later-file"}}}
		first := filepath.Join(spoolDir, "relay-01.jsonl")
		last := filepath.Join(spoolDir, "relay-02.jsonl")
		for i, batch := range [][]queuedLog{mixed, healthy} {
			var data []byte
			for _, entry := range batch {
				line, err := common.Marshal(entry)
				require.NoError(t, err)
				data = append(append(data, line...), '\n')
			}
			require.NoError(t, os.WriteFile([]string{first, last}[i], data, 0600))
		}
		firstData, err := os.ReadFile(first)
		require.NoError(t, err)
		isolationDir := filepath.Join(spoolDir, "isolated")
		require.NoError(t, os.WriteFile(isolationDir, nil, 0600))
		require.Error(t, writer.replay())
		require.FileExists(t, first)
		require.NoFileExists(t, last)
		assert.EqualValues(t, 2, writer.written.Load())
		assert.Zero(t, writer.isolated.Load())

		require.NoError(t, os.Remove(isolationDir))
		require.NoError(t, writer.replay())
		require.NoFileExists(t, first)
		isolated, err := readLogSpool(filepath.Join(isolationDir, bad.Key+".jsonl"))
		require.NoError(t, err)
		assert.Equal(t, []queuedLog{bad}, isolated)

		// Replaying the source again neither duplicates the healthy row nor
		// replaces or recounts the already published isolation file.
		require.NoError(t, os.WriteFile(first, firstData, 0600))
		require.NoError(t, writer.replay())
		require.NoFileExists(t, first)
		assert.EqualValues(t, 2, writer.written.Load())
		assert.EqualValues(t, 1, writer.isolated.Load())
		var ids []string
		require.NoError(t, db.Where("request_id IN ?", []string{"legacy-bad", "legacy-healthy", "later-file"}).Pluck("request_id", &ids).Error)
		assert.ElementsMatch(t, []string{"legacy-healthy", "later-file"}, ids)
	})
}

func stopTestLogWriter(t *testing.T, writer *logWriter, timeout time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	require.NoError(t, writer.shutdown(ctx))
}
