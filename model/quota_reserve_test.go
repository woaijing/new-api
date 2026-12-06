package model

import (
	"context"
	"database/sql/driver"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func createReserveTestUser(t *testing.T, quota int) User {
	t.Helper()
	user := User{
		Username:    "reserve-user-" + common.GetRandomString(6),
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
		Quota:       quota,
		AffCode:     "reserve-aff-" + common.GetRandomString(8),
	}
	require.NoError(t, DB.Create(&user).Error)
	return user
}

func createReserveTestToken(t *testing.T, remainQuota int) Token {
	t.Helper()
	token := Token{
		UserId:      1,
		Key:         "reserve-token-" + common.GetRandomString(8),
		Name:        "reserve-test",
		Status:      common.TokenStatusEnabled,
		ExpiredTime: -1,
		RemainQuota: remainQuota,
	}
	require.NoError(t, token.Insert())
	return token
}

func getUserQuotaFromDB(t *testing.T, id int) int {
	t.Helper()
	var user User
	require.NoError(t, DB.Select("quota").First(&user, id).Error)
	return user.Quota
}

func getTokenFromDB(t *testing.T, id int) Token {
	t.Helper()
	var token Token
	require.NoError(t, DB.First(&token, id).Error)
	return token
}

func resetBatchUpdateTestState(t *testing.T) {
	t.Helper()
	oldBalance, oldUsage := common.BatchUpdateEnabled, common.BatchUsageUpdateEnabled
	common.BatchUpdateEnabled, common.BatchUsageUpdateEnabled = false, false
	quotaBatch = batchAccumulator{}
	require.NoError(t, DB.AutoMigrate(&quotaBatchReceipt{}))
	t.Cleanup(func() {
		common.BatchUpdateEnabled, common.BatchUsageUpdateEnabled = oldBalance, oldUsage
		quotaBatch = batchAccumulator{}
	})
}

func TestTryReserveQuotaWithoutRedis(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	common.BatchUsageUpdateEnabled = true

	user := createReserveTestUser(t, 100)
	reserved, err := TryReserveUserQuota(user.Id, 60)
	require.NoError(t, err)
	assert.True(t, reserved)
	assert.Equal(t, 40, getUserQuotaFromDB(t, user.Id))

	reserved, err = TryReserveUserQuota(user.Id, 41)
	require.NoError(t, err)
	assert.False(t, reserved)
	assert.Equal(t, 40, getUserQuotaFromDB(t, user.Id))

	token := createReserveTestToken(t, 80)
	reserved, err = TryReserveTokenQuota(token.Id, token.Key, 25, false)
	require.NoError(t, err)
	assert.True(t, reserved)
	reloaded := getTokenFromDB(t, token.Id)
	assert.Equal(t, 55, reloaded.RemainQuota)
	assert.Equal(t, 25, reloaded.UsedQuota)

	reserved, err = TryReserveTokenQuota(token.Id, token.Key, 56, false)
	require.NoError(t, err)
	assert.False(t, reserved)
	assert.Equal(t, 55, getTokenFromDB(t, token.Id).RemainQuota)
}

func TestRedisReserveReloadsCommittedBalancesWithUsageBatching(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)
	common.BatchUsageUpdateEnabled = true

	user := createReserveTestUser(t, 10)
	token := createReserveTestToken(t, 9)
	reserved, err := TryReserveUserQuota(user.Id, 8)
	require.NoError(t, err)
	require.True(t, reserved)
	reserved, err = TryReserveTokenQuota(token.Id, token.Key, 7, false)
	require.NoError(t, err)
	require.True(t, reserved)
	assert.Equal(t, 2, getUserQuotaFromDB(t, user.Id))
	assert.Equal(t, 2, getTokenFromDB(t, token.Id).RemainQuota)

	server.FastForward(time.Duration(max(userCacheTTLSeconds(), tokenCacheTTLSeconds())+1) * time.Second)
	require.False(t, server.Exists(getUserCacheKey(user.Id)))
	require.False(t, server.Exists(getTokenCacheKey(token.Key)))
	reserved, err = TryReserveUserQuota(user.Id, 3)
	require.NoError(t, err)
	assert.False(t, reserved)
	reserved, err = TryReserveTokenQuota(token.Id, token.Key, 3, false)
	require.NoError(t, err)
	assert.False(t, reserved)
	assert.Equal(t, 2, getUserQuotaFromDB(t, user.Id))
	assert.Equal(t, 2, getTokenFromDB(t, token.Id).RemainQuota)
}

func TestBatchUpdateAccumulatesTwoMaximumRequestCharges(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	common.BatchUpdateEnabled = true

	user := createReserveTestUser(t, common.MaxQuota*2+100)
	require.NoError(t, DecreaseUserQuota(user.Id, common.MaxQuota, false))
	require.NoError(t, DecreaseUserQuota(user.Id, common.MaxQuota, false))

	batchUpdate()
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
}

func TestBatchUpdateAccumulatorSaturatesOverflow(t *testing.T) {
	var batch batchAccumulator
	batch.add(batchUsers, batchDelta{ID: 1, Used: math.MaxInt})
	batch.add(batchUsers, batchDelta{ID: 1, Used: 1})
	batch.add(batchUsers, batchDelta{ID: 2, Used: math.MinInt})
	batch.add(batchUsers, batchDelta{ID: 2, Used: -1})
	work := batch.drain()
	require.Len(t, work, 1)
	assert.Equal(t, []batchDelta{{ID: 1, Used: math.MaxInt}, {ID: 2, Used: math.MinInt}}, work[0].Deltas)
}

func TestReserveFallsBackToDatabaseWhenRedisIsUnavailable(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)

	user := createReserveTestUser(t, 20)
	require.NoError(t, populateUserCache(user))
	server.Close()

	// Redis 故障时降级为数据库条件更新：服务保持可用且不会超扣。
	reserved, err := TryReserveUserQuota(user.Id, 5)
	require.NoError(t, err)
	assert.True(t, reserved)
	assert.Equal(t, 15, getUserQuotaFromDB(t, user.Id))

	reserved, err = TryReserveUserQuota(user.Id, 16)
	require.NoError(t, err)
	assert.False(t, reserved)
	assert.Equal(t, 15, getUserQuotaFromDB(t, user.Id))
}

func TestSynchronousReserveCompensatesCacheWhenPersistenceFails(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)

	user := createReserveTestUser(t, 10)
	require.NoError(t, populateUserCache(user))
	require.NoError(t, DB.Delete(&user).Error)

	reserved, err := TryReserveUserQuota(user.Id, 6)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	cached, cacheErr := cacheGetUserBase(user.Id)
	require.NoError(t, cacheErr)
	assert.Equal(t, 10, cached.Quota)

	token := createReserveTestToken(t, 12)
	_, err = GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	require.NoError(t, DB.Delete(&token).Error)
	reserved, err = TryReserveTokenQuota(token.Id, token.Key, 7, false)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	cachedToken, cacheErr := cacheGetTokenByKey(token.Key)
	require.NoError(t, cacheErr)
	assert.Equal(t, 12, cachedToken.RemainQuota)
	assert.Zero(t, cachedToken.UsedQuota)
}

func TestTokenCacheInitPreservesLiveQuotaAndFenceBlocksStaleSnapshot(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)

	token := createReserveTestToken(t, 100)
	loaded, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	stale := *loaded

	result, err := cacheApplyTokenQuotaDelta(token.Id, token.Key, -70)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)

	// 已存在的哈希只刷新 TTL：数据库快照不得覆盖已被原子预扣的余额。
	code, err := cacheInitToken(stale)
	require.NoError(t, err)
	assert.Equal(t, 2, code)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 30, cached.RemainQuota)

	// 变更期间：fence 删除缓存并拦截并发读者手中的过期快照。
	require.NoError(t, invalidateTokenCacheForMutation(token.Key))
	code, err = cacheInitToken(stale)
	require.NoError(t, err)
	assert.Zero(t, code, "the pre-mutation snapshot must not be published while fenced")
	_, err = cacheGetTokenByKey(token.Key)
	assert.Error(t, err)

	// fence 过期后可重新从数据库水合。
	server.FastForward(time.Duration(tokenCacheFenceSeconds+1) * time.Second)
	fresh, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 100, fresh.RemainQuota)
	cached, err = cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 100, cached.RemainQuota)
}

func TestQuotaBatchPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: "t08_batch_test_"},
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	tables := []any{&User{}, &Channel{}, &quotaBatchReceipt{}}
	require.NoError(t, db.AutoMigrate(tables...))
	t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(tables...)) })
	require.NoError(t, db.AutoMigrate(tables...))

	t.Run("retry after transient update failure", func(t *testing.T) {
		var batch batchAccumulator
		dir := t.TempDir()
		for id := range 3 {
			require.NoError(t, db.Create(&User{Id: id + 1, Username: "batch-user-" + strconv.Itoa(id), AffCode: strconv.Itoa(id)}).Error)
			batch.add(batchUsers, batchDelta{ID: id + 1, Used: 7, Requests: 1})
		}
		require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:transient", func(tx *gorm.DB) {
			tx.AddError(driver.ErrBadConn)
		}))
		batch.flush(db, dir)
		require.NoError(t, db.Callback().Update().Remove("test:transient"))
		var users []User
		require.NoError(t, db.Order("id").Find(&users).Error)
		require.Len(t, users, 3)
		for _, user := range users {
			assert.Zero(t, user.UsedQuota)
			assert.Zero(t, user.RequestCount)
		}
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, files)
		batch.flush(db, dir)
		require.NoError(t, db.Order("id").Find(&users).Error)
		for _, user := range users {
			assert.Equal(t, 7, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
		}
	})

	for _, replay := range []bool{false, true} {
		name := "periodic flush isolates a permanent row error"
		if replay {
			name = "spool replay isolates a permanent row error"
		}
		t.Run(name, func(t *testing.T) {
			require.NoError(t, db.Model(&User{}).Where("id IN ?", []int{1, 2, 3}).Updates(map[string]any{"used_quota": 0, "request_count": 0}).Error)
			const addConstraint = "ALTER TABLE t08_batch_test_users ADD CONSTRAINT quota_batch_bad_row CHECK (id <> 1 OR used_quota = 0)"
			const dropConstraint = "ALTER TABLE t08_batch_test_users DROP CONSTRAINT IF EXISTS quota_batch_bad_row"
			require.NoError(t, db.Exec(addConstraint).Error)
			t.Cleanup(func() { assert.NoError(t, db.Exec(dropConstraint).Error) })

			dir := t.TempDir()
			var batch batchAccumulator
			for id := 1; id <= 3; id++ {
				batch.add(batchUsers, batchDelta{ID: id, Used: 11, Requests: 1})
			}
			before := quarantinedBatchRows.Load()
			if replay {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:offline", func(tx *gorm.DB) {
					tx.AddError(driver.ErrBadConn)
				}))
				require.NoError(t, batch.shutdown(db, dir))
				require.NoError(t, db.Callback().Update().Remove("test:offline"))
				files, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Len(t, files, 1)
				path := filepath.Join(dir, files[0].Name())
				original, err := os.ReadFile(path)
				require.NoError(t, err)
				var work []batchWork
				require.NoError(t, common.Unmarshal(original, &work))
				require.Len(t, work, 1)
				blocked := filepath.Join(dir, batchQuarantinePrefix+(batchWork{Receipt: work[0].derivedReceipt("left")}).derivedReceipt("quarantine")+".json")
				require.NoError(t, os.Mkdir(blocked, 0700))
				require.Error(t, replayQuotaBatches(db, dir))
				require.FileExists(t, path)
				var healthy User
				require.NoError(t, db.First(&healthy, 2).Error)
				assert.Equal(t, 11, healthy.UsedQuota)

				// Simulate recovery after healthy rows committed but the quarantine
				// write failed. Even if the constraint changed, the original file
				// must keep the same split decision and skip committed increments.
				require.NoError(t, db.Exec(dropConstraint).Error)
				require.NoError(t, os.Remove(blocked))
				require.NoError(t, replayQuotaBatches(db, dir))
				require.NoError(t, os.WriteFile(path, original, 0600))
				require.NoError(t, replayQuotaBatches(db, dir))
				assert.NoFileExists(t, path)
			} else {
				batch.flush(db, dir)
				batch.flush(db, dir)
			}

			var users []User
			require.NoError(t, db.Order("id").Find(&users).Error)
			require.Len(t, users, 3)
			assert.Zero(t, users[0].UsedQuota)
			assert.Zero(t, users[0].RequestCount)
			for _, user := range users[1:] {
				assert.Equal(t, 11, user.UsedQuota)
				assert.Equal(t, 1, user.RequestCount)
			}
			files, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Contains(t, files[0].Name(), batchQuarantinePrefix)
			data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
			require.NoError(t, err)
			var isolated []batchWork
			require.NoError(t, common.Unmarshal(data, &isolated))
			require.Len(t, isolated, 1)
			assert.Equal(t, batchUsers, isolated[0].Kind)
			require.Len(t, isolated[0].Deltas, 1)
			expected := batchDelta{ID: 1, Used: 11, Requests: 1}
			if replay {
				expected.Failures = 1
			}
			assert.Equal(t, expected, isolated[0].Deltas[0])
			assert.Equal(t, before+1, quarantinedBatchRows.Load())
		})
	}

	t.Run("independent nodes and concurrent accumulation", func(t *testing.T) {
		require.NoError(t, db.Create(&Channel{Id: 1, Key: "batch"}).Error)
		var first, second batchAccumulator
		dir := t.TempDir()
		var producers sync.WaitGroup
		for range 1000 {
			producers.Go(func() {
				first.add(batchChannels, batchDelta{ID: 1, Used: 3})
			})
		}
		producers.Wait()
		second.add(batchChannels, batchDelta{ID: 1, Used: 300})
		var flushers sync.WaitGroup
		flushers.Go(func() { first.flush(db, dir) })
		flushers.Go(func() { second.flush(db, dir) })
		flushers.Wait()
		var channel Channel
		require.NoError(t, db.First(&channel, 1).Error)
		assert.Equal(t, int64(3300), channel.UsedQuota)
	})

	t.Run("retry after commit result is unknown", func(t *testing.T) {
		channel := Channel{Id: 3, Key: "unknown-commit"}
		require.NoError(t, db.Create(&channel).Error)
		var batch batchAccumulator
		dir := t.TempDir()
		batch.add(batchChannels, batchDelta{ID: channel.Id, Used: 23})

		// Commit the real transaction here so the commit inside apply returns
		// sql.ErrTxDone even though the receipt and increment are durable.
		commitAttempted := false
		var commitErr error
		require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:early_commit", func(tx *gorm.DB) {
			if tx.Error == nil {
				commitAttempted = true
				commitErr = tx.Commit().Error
			}
		}))
		batch.flush(db, dir)
		require.NoError(t, db.Callback().Update().Remove("test:early_commit"))
		require.True(t, commitAttempted)
		require.NoError(t, commitErr)
		require.NoError(t, db.First(&channel, channel.Id).Error)
		require.Equal(t, int64(23), channel.UsedQuota)

		batch.flush(db, dir)
		require.NoError(t, db.First(&channel, channel.Id).Error)
		assert.Equal(t, int64(23), channel.UsedQuota)
	})

	t.Run("failed shutdown and replay with a surviving file", func(t *testing.T) {
		var batch batchAccumulator
		require.NoError(t, db.Create(&Channel{Id: 2, Key: "shutdown"}).Error)
		batch.add(batchChannels, batchDelta{ID: 2, Used: 19})
		dir := t.TempDir()
		require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:shutdown", func(tx *gorm.DB) {
			tx.AddError(errors.New("injected shutdown write failure"))
		}))
		require.NoError(t, batch.shutdown(db, dir))
		require.NoError(t, db.Callback().Update().Remove("test:shutdown"))
		files, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, files, 1)
		path := filepath.Join(dir, files[0].Name())
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var channel Channel
		require.NoError(t, db.First(&channel, 2).Error)
		require.Zero(t, channel.UsedQuota)

		require.NoError(t, replayQuotaBatches(db, dir))
		require.NoError(t, os.WriteFile(path, data, 0600))
		require.NoError(t, replayQuotaBatches(db, dir))
		require.NoError(t, db.First(&channel, 2).Error)
		assert.Equal(t, int64(19), channel.UsedQuota)
		assert.NoFileExists(t, path)
	})
}

func TestUsageBatchRequestUpdatesOnlyBalancesSynchronously(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	common.BatchUsageUpdateEnabled = true
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	user := createReserveTestUser(t, 100)
	token := createReserveTestToken(t, 100)
	channel := Channel{Key: "batch-request"}
	require.NoError(t, DB.Create(&channel).Error)

	var updates atomic.Int32
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:request", func(tx *gorm.DB) {
		switch tx.Statement.Table {
		case "users", "tokens", "channels":
			updates.Add(1)
		}
	}))
	t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove("test:request")) })
	UpdateUserUsedQuotaAndRequestCount(user.Id, 8)
	UpdateChannelUsedQuota(channel.Id, 8)
	assert.Zero(t, updates.Load())
	require.NoError(t, DecreaseUserQuota(user.Id, 8, false))
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 8))
	assert.EqualValues(t, 2, updates.Load())
	batchUpdate()
	assert.EqualValues(t, 4, updates.Load())
}

type relayFaultHook struct{ down atomic.Bool }

func (h *relayFaultHook) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	if h.down.Load() {
		return ctx, common.ErrRedisUnavailable
	}
	return ctx, nil
}
func (*relayFaultHook) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (h *relayFaultHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return h.BeforeProcess(ctx, nil)
}
func (*relayFaultHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestRelayRedisDegradationPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: "t15_redis_test_"},
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	tables := []any{&User{}, &Token{}}
	require.NoError(t, db.AutoMigrate(tables...))
	t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(tables...)) })
	previous := DB
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	DB = db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, logType)
	initCol()
	t.Cleanup(func() {
		DB = previous
		common.SetDatabaseTypes(mainType, logType)
		initCol()
	})
	redisServer := useUserCacheMiniRedis(t)
	hook := &relayFaultHook{}
	common.RDB.AddHook(hook)

	user := createReserveTestUser(t, 10)
	token := createReserveTestToken(t, 10)
	require.NoError(t, db.Model(&token).Updates(map[string]any{"user_id": user.Id, "route_strategy": "price_first"}).Error)
	require.NoError(t, populateUserCache(user))
	_, err = GetTokenByKey(token.Key, true)
	require.NoError(t, err)

	ctx := common.WithRedisBudget(context.Background())
	_, err = ValidateRelayToken(ctx, token.Key)
	require.NoError(t, err)
	_, err = GetRelayUserCache(ctx, user.Id)
	require.NoError(t, err)

	var selects atomic.Int64
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("t15:selects", func(*gorm.DB) {
		selects.Add(1)
	}))
	hook.down.Store(true)
	ctx = common.WithRedisBudget(context.Background())
	cached, err := ValidateRelayToken(ctx, token.Key)
	require.NoError(t, err)
	assert.Zero(t, cached.RemainQuota)
	base, err := GetRelayUserCache(ctx, user.Id)
	require.NoError(t, err)
	assert.Zero(t, base.Quota)
	assert.Zero(t, selects.Load())

	cold := createReserveTestToken(t, 10)
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			_, err := ValidateRelayToken(common.WithRedisBudget(context.Background()), cold.Key)
			assert.NoError(t, err)
		})
	}
	group.Wait()
	assert.EqualValues(t, 1, selects.Load())

	for _, reserve := range []func() (bool, error){
		func() (bool, error) { return TryReserveUserQuota(user.Id, 10) },
		func() (bool, error) { return TryReserveTokenQuota(token.Id, token.Key, 10, false) },
	} {
		var admitted atomic.Int64
		for range 2 {
			group.Go(func() {
				ok, err := reserve()
				assert.NoError(t, err)
				if ok {
					admitted.Add(1)
				}
			})
		}
		group.Wait()
		assert.EqualValues(t, 1, admitted.Load())
	}
	assert.Equal(t, "10", redisServer.HGet(getUserCacheKey(user.Id), "Quota"))
	assert.Equal(t, "10", redisServer.HGet(getTokenCacheKey(token.Key), "RemainQuota"))

	// Another node can see the old hashes. It uses the new shared epoch
	// after the recovering node has published it.
	require.NoError(t, redisServer.Set(common.RedisBalanceEpochKey, "1"))
	hook.down.Store(false)
	ok, err := TryReserveUserQuota(user.Id, 1)
	require.NoError(t, err)
	assert.False(t, ok)
	ok, err = TryReserveTokenQuota(token.Id, token.Key, 1, false)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Zero(t, getUserQuotaFromDB(t, user.Id))
	chargedToken := getTokenFromDB(t, token.Id)
	assert.Zero(t, chargedToken.RemainQuota)
	assert.Equal(t, 10, chargedToken.UsedQuota)

	t.Run("unlimited token uses degraded write admission", func(t *testing.T) {
		unlimited := createReserveTestToken(t, 0)
		require.NoError(t, db.Model(&unlimited).Update("unlimited_quota", true).Error)

		original := relayBalanceAdmission
		relayBalanceAdmission = newRelayDBAdmission(1, 4, 1)
		t.Cleanup(func() { relayBalanceAdmission = original })
		now := time.Now()
		require.True(t, relayBalanceAdmission.acquire(now))
		ctx := common.WithRedisBudget(t.Context())
		common.MarkRedisRequestDegraded(ctx)
		ok, err := TryReserveTokenQuotaContext(ctx, unlimited.Id, unlimited.Key, 7, true)
		relayBalanceAdmission.release()
		require.ErrorIs(t, err, ErrRelayDatabaseBusy)
		assert.False(t, ok)
		assert.Zero(t, getTokenFromDB(t, unlimited.Id).UsedQuota)

		ok, err = TryReserveTokenQuotaContext(ctx, unlimited.Id, unlimited.Key, 7, true)
		require.NoError(t, err)
		require.True(t, ok)
		charged := getTokenFromDB(t, unlimited.Id)
		assert.Equal(t, -7, charged.RemainQuota)
		assert.Equal(t, 7, charged.UsedQuota)

		for _, tc := range []struct {
			name    string
			status  int
			expires int64
		}{
			{name: "disabled", status: common.TokenStatusDisabled, expires: -1},
			{name: "expired", status: common.TokenStatusEnabled, expires: common.GetTimestamp() - 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, db.Model(&unlimited).Updates(map[string]any{
					"status": tc.status, "expired_time": tc.expires,
				}).Error)
				reserved, err := TryReserveTokenQuotaContext(ctx, unlimited.Id, unlimited.Key, 7, true)
				require.NoError(t, err)
				assert.False(t, reserved)
				current := getTokenFromDB(t, unlimited.Id)
				assert.Equal(t, charged.RemainQuota, current.RemainQuota)
				assert.Equal(t, charged.UsedQuota, current.UsedQuota)
			})
		}
	})

	// Advance the expiry boundary deterministically without a timer. The
	// database changes bypass local invalidation to model another node.
	hook.down.Store(true)
	require.NoError(t, db.Model(&user).Update("status", common.UserStatusDisabled).Error)
	require.NoError(t, db.Model(&cold).Update("expired_time", common.GetTimestamp()-1).Error)
	userKey := strconv.Itoa(user.Id)
	userShard := relayUsers.shard(userKey)
	userShard.mu.Lock()
	userEntry := userShard.values[userKey]
	userEntry.until = time.Now().Add(-time.Second)
	userShard.values[userKey] = userEntry
	userShard.mu.Unlock()
	tokenKey := getTokenCacheKey(cold.Key)
	tokenShard := relayTokens.shard(tokenKey)
	tokenShard.mu.Lock()
	tokenEntry := tokenShard.values[tokenKey]
	tokenEntry.until = time.Now().Add(-time.Second)
	tokenShard.values[tokenKey] = tokenEntry
	tokenShard.mu.Unlock()
	base, err = GetRelayUserCache(common.WithRedisBudget(context.Background()), user.Id)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusDisabled, base.Status)
	_, err = ValidateRelayToken(common.WithRedisBudget(context.Background()), cold.Key)
	assert.ErrorIs(t, err, ErrTokenInvalid)
}

func TestRelayDatabaseAdmissionBounds(t *testing.T) {
	now := time.Now()
	admission := newRelayDBAdmission(10, 2, 1)
	require.True(t, admission.acquire(now))
	assert.False(t, admission.acquire(now))
	admission.release()
	require.True(t, admission.acquire(now))
	admission.release()
	assert.False(t, admission.acquire(now))
	require.True(t, admission.acquire(now.Add(100*time.Millisecond)))
	admission.release()
}

func TestPendingBalanceDebitBlocksExpiredCacheReload(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)
	oldDir := *common.LogDir
	*common.LogDir = t.TempDir()
	t.Cleanup(func() { *common.LogDir = oldDir })

	user := createReserveTestUser(t, 100)
	token := createReserveTestToken(t, 100)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	_, err = GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:pending-debit", func(tx *gorm.DB) {
		tx.AddError(driver.ErrBadConn)
	}))
	t.Cleanup(func() { _ = DB.Callback().Update().Remove("test:pending-debit") })
	reserved, err := TryReserveTokenQuota(token.Id, token.Key, 10, true)
	require.Error(t, err)
	assert.False(t, reserved)
	staleLoad := withBalanceLoadEpoch(context.Background())
	require.NoError(t, DecreaseUserQuota(user.Id, 30, false))
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 30))
	require.NoError(t, DB.Callback().Update().Remove("test:pending-debit"))
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	assert.Equal(t, 100, getTokenFromDB(t, token.Id).RemainQuota)

	server.FastForward(61 * time.Second)
	// A loader that read the old token before the debit can reach Redis
	// after the balance hash expires, while the debit is still pending.
	_, err = cacheInitTokenContext(staleLoad, token)
	require.NoError(t, err)
	require.False(t, server.Exists(getTokenCacheKey(token.Key)))
	err = writeUserCacheContext(staleLoad, user.ToBaseUser(), true)
	if err == nil {
		wallet, readErr := GetRelayUserCache(context.Background(), user.Id)
		if assert.NoError(t, readErr) {
			assert.Equal(t, 70, wallet.Quota)
		}
	}
	require.ErrorIs(t, err, errBalanceWritePending)
	require.False(t, server.Exists(getUserCacheKey(user.Id)))
	_, err = GetUserCache(user.Id)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = GetTokenByKey(token.Key, false)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = getRelayToken(context.Background(), token.Key)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = GetRelayUserCache(context.Background(), user.Id)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = TryReserveUserQuota(user.Id, 80)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = TryReserveTokenQuota(token.Id, token.Key, 80, false)
	require.ErrorIs(t, err, errBalanceWritePending)

	require.NoError(t, InitBatchUpdater())
	require.NoError(t, ShutdownBatchUpdater())
	// Once the pending marker is gone, only the changed epoch can stop
	// the same loader from publishing its pre-debit balance.
	_, err = cacheInitTokenContext(staleLoad, token)
	require.NoError(t, err)
	wallet, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 70, wallet.Quota)
	reloaded, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 70, reloaded.RemainQuota)
	assert.Equal(t, 30, reloaded.UsedQuota)
}

func TestSubscriptionPostConsumeSaturatesOnOverflow(t *testing.T) {
	truncateTables(t)
	sub := UserSubscription{AmountUsed: math.MaxInt64 - 1, AmountTotal: math.MaxInt64}
	require.NoError(t, DB.Create(&sub).Error)
	require.NoError(t, PostConsumeUserSubscriptionDelta(sub.Id, 2))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, math.MaxInt64, sub.AmountUsed)
}

func TestPendingBalanceDebitFailsWhenSpoolIsUnavailable(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	spool := filepath.Join(t.TempDir(), "missing")
	oldDir := *common.LogDir
	*common.LogDir = spool
	t.Cleanup(func() { *common.LogDir = oldDir })

	user := createReserveTestUser(t, 100)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:failed-spool", func(tx *gorm.DB) {
		tx.AddError(driver.ErrBadConn)
	}))
	t.Cleanup(func() { _ = DB.Callback().Update().Remove("test:failed-spool") })

	err = DecreaseUserQuota(user.Id, 30, false)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.ErrorIs(t, err, driver.ErrBadConn)
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
}

func TestPendingBalanceDebitRetryAfterCleanupFailure(t *testing.T) {
	for _, scenario := range []struct {
		name             string
		failInitialWrite bool
	}{
		{name: "database already committed"},
		{name: "commit during replay", failInitialWrite: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			truncateTables(t)
			resetBatchUpdateTestState(t)
			useUserCacheMiniRedis(t)
			hook := &relayFaultHook{}
			common.RDB.AddHook(hook)
			dir := t.TempDir()
			oldDir := *common.LogDir
			*common.LogDir = dir
			t.Cleanup(func() { *common.LogDir = oldDir })

			user := createReserveTestUser(t, 100)
			_, err := GetUserCache(user.Id)
			require.NoError(t, err)
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:failed-cleanup", func(tx *gorm.DB) {
				if scenario.failInitialWrite {
					tx.AddError(driver.ErrBadConn)
				} else {
					hook.down.Store(true)
				}
			}))
			t.Cleanup(func() { _ = DB.Callback().Update().Remove("test:failed-cleanup") })
			require.NoError(t, DecreaseUserQuota(user.Id, 30, false))
			require.NoError(t, DB.Callback().Update().Remove("test:failed-cleanup"))

			wantBeforeReplay := 70
			if scenario.failInitialWrite {
				wantBeforeReplay = 100
			}
			require.Equal(t, wantBeforeReplay, getUserQuotaFromDB(t, user.Id))
			hook.down.Store(true)
			ctx := context.Background()
			require.ErrorIs(t, replayQuotaBatches(DB.WithContext(ctx), dir), common.ErrRedisUnavailable)
			require.Equal(t, 70, getUserQuotaFromDB(t, user.Id))

			hook.down.Store(false)
			require.NoError(t, replayQuotaBatches(DB.WithContext(ctx), dir))
			assert.Equal(t, 70, getUserQuotaFromDB(t, user.Id))
			wallet, err := GetUserCache(user.Id)
			require.NoError(t, err)
			assert.Equal(t, 70, wallet.Quota)
		})
	}
}

func TestCommittedBalanceReloadAfterCleanupAndSpoolFailure(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)
	hook := &relayFaultHook{}
	common.RDB.AddHook(hook)
	dir := filepath.Join(t.TempDir(), "unavailable")
	oldDir := *common.LogDir
	*common.LogDir = dir
	t.Cleanup(func() { *common.LogDir = oldDir })

	user := createReserveTestUser(t, 100)
	token := createReserveTestToken(t, 100)
	_, err := GetUserCache(user.Id)
	require.NoError(t, err)
	_, err = GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:orphaned-balance-marker", func(tx *gorm.DB) {
		hook.down.Store(true)
	}))
	t.Cleanup(func() { _ = DB.Callback().Update().Remove("test:orphaned-balance-marker") })
	require.NoError(t, DecreaseUserQuota(user.Id, 30, false))
	hook.down.Store(false)
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 30))
	hook.down.Store(false)
	require.NoError(t, DB.Callback().Update().Remove("test:orphaned-balance-marker"))
	require.Equal(t, 70, getUserQuotaFromDB(t, user.Id))
	require.Equal(t, 70, getTokenFromDB(t, token.Id).RemainQuota)

	// Redis is reachable again, but neither committed debit has a cleanup file.
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, replayQuotaBatches(DB.WithContext(t.Context()), dir))
	server.FastForward(61 * time.Second)
	_, err = GetUserCache(user.Id)
	require.ErrorIs(t, err, errBalanceWritePending)
	_, err = GetTokenByKey(token.Key, false)
	require.ErrorIs(t, err, errBalanceWritePending)

	server.FastForward(time.Duration(balancePendingTTLSeconds()) * time.Second)
	wallet, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 70, wallet.Quota)
	reloaded, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 70, reloaded.RemainQuota)
	assert.Equal(t, 30, reloaded.UsedQuota)
	require.NoError(t, replayQuotaBatches(DB.WithContext(t.Context()), dir))
	assert.Equal(t, 70, getUserQuotaFromDB(t, user.Id))
	assert.Equal(t, 70, getTokenFromDB(t, token.Id).RemainQuota)
}
