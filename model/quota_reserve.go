package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

type cacheQuotaResult int

const (
	cacheQuotaInsufficient cacheQuotaResult = iota
	cacheQuotaOK
	cacheQuotaMiss
)

var relayBalanceAdmission = newRelayDBAdmission(
	common.GetEnvOrDefault("REDIS_BALANCE_DB_RATE", 100),
	common.GetEnvOrDefault("REDIS_BALANCE_DB_BURST", 16),
	common.GetEnvOrDefault("REDIS_BALANCE_DB_CONCURRENCY", 16),
)

type balanceLoadEpochKey struct{}

// Capture the epoch before the database read so a late fill cannot mark old
// database data as belonging to a newly recovered epoch.
func withBalanceLoadEpoch(ctx context.Context) context.Context {
	epoch := ""
	if common.RedisHealthy() {
		value, err := common.RDB.Get(ctx, common.RedisBalanceEpochKey).Result()
		if err == nil {
			epoch = value
		} else if errors.Is(err, redis.Nil) {
			epoch = "0"
		}
	}
	return context.WithValue(ctx, balanceLoadEpochKey{}, epoch)
}

func balanceLoadEpoch(ctx context.Context) string {
	epoch, ok := ctx.Value(balanceLoadEpochKey{}).(string)
	if !ok {
		return "0"
	}
	return epoch
}

const balanceEpochGuard = `
if (redis.call('HGET', KEYS[1], 'BalanceEpoch') or '0') ~= (redis.call('GET', KEYS[2]) or '0') then
  return -1
end
`

const userQuotaReserveScript = balanceEpochGuard + `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
local quota = tonumber(redis.call('HGET', KEYS[1], 'Quota'))
if quota == nil or quota < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'Quota', -tonumber(ARGV[1]))
return 1`

const userQuotaDeltaScript = balanceEpochGuard + `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'Quota', ARGV[1])
return 1`

const tokenQuotaReserveScript = balanceEpochGuard + `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
local remain = tonumber(redis.call('HGET', KEYS[1], 'RemainQuota'))
if remain == nil or remain < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', -tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

const tokenQuotaDeltaScript = balanceEpochGuard + `
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', -tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

func quotaResultFromLua(result int, err error) (cacheQuotaResult, error) {
	if err != nil {
		return cacheQuotaMiss, err
	}
	switch result {
	case 1:
		return cacheQuotaOK, nil
	case 0:
		return cacheQuotaInsufficient, nil
	default:
		return cacheQuotaMiss, nil
	}
}

func cacheTryReserveUserQuota(ctx context.Context, userID int, amount int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(ctx, userQuotaReserveScript,
		[]string{getUserCacheKey(userID), common.RedisBalanceEpochKey}, amount, userID, userCacheSchemaVersion).Int()
	return quotaResultFromLua(result, err)
}

func cacheApplyUserQuotaDelta(userID int, delta int64) (cacheQuotaResult, error) {
	return cacheApplyUserQuotaDeltaContext(context.Background(), userID, delta)
}

func cacheApplyUserQuotaDeltaContext(ctx context.Context, userID int, delta int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(ctx, userQuotaDeltaScript,
		[]string{getUserCacheKey(userID), common.RedisBalanceEpochKey}, delta, userID, userCacheSchemaVersion).Int()
	return quotaResultFromLua(result, err)
}

func cacheTryReserveTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	return cacheTryReserveTokenQuotaContext(context.Background(), id, key, amount)
}

func cacheTryReserveTokenQuotaContext(ctx context.Context, id int, key string, amount int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(ctx, tokenQuotaReserveScript,
		[]string{getTokenCacheKey(key), common.RedisBalanceEpochKey}, amount, id, common.GetTimestamp()).Int()
	return quotaResultFromLua(result, err)
}

func cacheApplyTokenQuotaDelta(id int, key string, delta int64) (cacheQuotaResult, error) {
	return cacheApplyTokenQuotaDeltaContext(context.Background(), id, key, delta)
}

func cacheApplyTokenQuotaDeltaContext(ctx context.Context, id int, key string, delta int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(ctx, tokenQuotaDeltaScript,
		[]string{getTokenCacheKey(key), common.RedisBalanceEpochKey}, delta, id, common.GetTimestamp()).Int()
	return quotaResultFromLua(result, err)
}

// persistUserQuotaDelta 把已在缓存侧预扣成功的增量落库；批量模式下入队，
// 直写模式下要求行存在（用户已删除时报错，交由调用方补偿缓存）。
func persistUserQuotaDelta(id int, delta int) error {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, delta)
		return nil
	}
	result := DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func persistTokenQuotaDelta(id int, delta int) error {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeTokenQuota, id, delta)
		return nil
	}
	result := DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]any{
			"remain_quota":  gorm.Expr("remain_quota + ?", delta),
			"used_quota":    gorm.Expr("used_quota - ?", delta),
			"accessed_time": common.GetTimestamp(),
		},
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func admitBalanceFallback() (func(), error) {
	if !relayBalanceAdmission.acquire(time.Now()) {
		return nil, ErrRelayDatabaseBusy
	}
	finish, ok := common.BeginRedisBalanceFallback()
	if !ok {
		relayBalanceAdmission.release()
		return nil, ErrRelayDatabaseBusy
	}
	return func() {
		finish()
		relayBalanceAdmission.release()
	}, nil
}

func reserveUserQuotaDB(id int, quota int) (bool, error) {
	result := DB.Model(&User{}).
		Where("id = ? AND quota >= ? AND status = ?", id, quota, common.UserStatusEnabled).
		Update("quota", gorm.Expr("quota - ?", quota))
	return result.RowsAffected == 1, result.Error
}

func reserveTokenQuotaDB(id int, quota int, unlimited bool) (bool, error) {
	query := DB.Model(&Token{}).
		Where("id = ? AND status = ? AND (expired_time = -1 OR expired_time > ?)", id, common.TokenStatusEnabled, common.GetTimestamp())
	if unlimited {
		query = query.Where("unlimited_quota = ?", true)
	} else {
		query = query.Where("remain_quota >= ?", quota)
	}
	result := query.Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota - ?", quota),
		"used_quota":    gorm.Expr("used_quota + ?", quota),
		"accessed_time": common.GetTimestamp(),
	})
	return result.RowsAffected == 1, result.Error
}

// TryReserveUserQuota atomically checks and deducts a user's wallet quota.
// 缓存命中时以缓存余额为准（避免批量模式下过期的数据库余额放大并发超扣）；
// Redis 异常或水合失败时降级为数据库条件更新，保证服务可用。
func TryReserveUserQuota(id int, quota int) (bool, error) {
	return TryReserveUserQuotaContext(context.Background(), id, quota)
}

func TryReserveUserQuotaContext(ctx context.Context, id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if !common.RedisEnabled {
		return reserveUserQuotaDB(id, quota)
	}

	result, err := cacheQuotaMiss, error(nil)
	if !common.RedisRequestDegraded(ctx) {
		result, err = cacheTryReserveUserQuota(ctx, id, int64(quota))
		if err == nil && result == cacheQuotaMiss && !common.RedisRequestDegraded(ctx) {
			if _, hydrateErr := GetRelayUserCache(ctx, id); hydrateErr == nil && !common.RedisRequestDegraded(ctx) {
				result, err = cacheTryReserveUserQuota(ctx, id, int64(quota))
			}
		}
	}
	if err != nil || result == cacheQuotaMiss {
		if err != nil {
			common.SysLog(common.LogText("user quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		release, admissionErr := admitBalanceFallback()
		if admissionErr != nil {
			return false, admissionErr
		}
		defer release()
		return reserveUserQuotaDB(id, quota)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	if err = persistUserQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheApplyUserQuotaDeltaContext(ctx, id, int64(quota))
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved user quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}

// TryReserveTokenQuota atomically checks and deducts a token quota. Unlimited
// tokens skip the balance check but still update remain/used accounting.
func TryReserveTokenQuota(id int, key string, quota int, unlimited bool) (bool, error) {
	return TryReserveTokenQuotaContext(context.Background(), id, key, quota, unlimited)
}

func TryReserveTokenQuotaContext(ctx context.Context, id int, key string, quota int, unlimited bool) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if quota == 0 {
		return true, nil
	}
	if unlimited && (!common.RedisEnabled || !common.RedisRequestDegraded(ctx)) {
		return true, DecreaseTokenQuota(id, key, quota)
	}
	if !common.RedisEnabled {
		return reserveTokenQuotaDB(id, quota, unlimited)
	}

	result, err := cacheQuotaMiss, error(nil)
	if !unlimited && !common.RedisRequestDegraded(ctx) {
		result, err = cacheTryReserveTokenQuotaContext(ctx, id, key, int64(quota))
		if err == nil && result == cacheQuotaMiss && !common.RedisRequestDegraded(ctx) {
			if _, hydrateErr := getRelayToken(ctx, key); hydrateErr == nil && !common.RedisRequestDegraded(ctx) {
				result, err = cacheTryReserveTokenQuotaContext(ctx, id, key, int64(quota))
			}
		}
	}
	if err != nil || result == cacheQuotaMiss {
		if err != nil {
			common.SysLog(common.LogText("token quota cache reserve unavailable, falling back to database: %s", err.Error()))
		}
		release, admissionErr := admitBalanceFallback()
		if admissionErr != nil {
			return false, admissionErr
		}
		defer release()
		return reserveTokenQuotaDB(id, quota, unlimited)
	}
	if result == cacheQuotaInsufficient {
		return false, nil
	}
	if err = persistTokenQuotaDelta(id, -quota); err != nil {
		compensated, compensateErr := cacheApplyTokenQuotaDeltaContext(ctx, id, key, int64(quota))
		if compensateErr != nil || compensated != cacheQuotaOK {
			common.SysError(common.LogText("failed to compensate reserved token quota: result=%d error=%v", compensated, compensateErr))
		}
		return false, err
	}
	return true, nil
}
