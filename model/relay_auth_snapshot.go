package model

import (
	"context"
	"errors"
	"hash/maphash"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var ErrRelayDatabaseBusy = errors.New("relay database capacity temporarily exhausted")

// Admission is shared across keys. The virtual arrival time enforces both
// the sustained rate and the burst without a process-wide mutex.
type relayDBAdmission struct {
	next     atomic.Int64
	interval time.Duration
	burst    int
	active   chan struct{}
}

var relayAdmissionClock = time.Now()

func newRelayDBAdmission(rate, burst, concurrency int) *relayDBAdmission {
	return &relayDBAdmission{
		interval: max(time.Nanosecond, time.Second/time.Duration(max(1, rate))),
		burst:    max(1, burst),
		active:   make(chan struct{}, max(1, concurrency)),
	}
}

func (a *relayDBAdmission) acquire(now time.Time) bool {
	select {
	case a.active <- struct{}{}:
	default:
		return false
	}
	elapsed := int64(now.Sub(relayAdmissionClock))
	for {
		current := a.next.Load()
		next := max(current, elapsed) + int64(a.interval)
		if next-elapsed > int64(a.interval)*int64(a.burst) {
			a.release()
			return false
		}
		if a.next.CompareAndSwap(current, next) {
			return true
		}
	}
}

func (a *relayDBAdmission) release() { <-a.active }

var relayAuthAdmission = newRelayDBAdmission(
	common.GetEnvOrDefault("REDIS_AUTH_DB_RATE", 50),
	common.GetEnvOrDefault("REDIS_AUTH_DB_BURST", 8),
	common.GetEnvOrDefault("REDIS_AUTH_DB_CONCURRENCY", 8),
)
var relayAuthDBTimeout = time.Duration(max(1, common.GetEnvOrDefault("REDIS_AUTH_DB_TIMEOUT_MS", 100))) * time.Millisecond
var relaySnapshotSeed = maphash.MakeSeed()

const relayAuthShards = 256

type relaySnapshot[V any] struct {
	value V
	until time.Time
	size  int
}

type relayAuthFlight[V any] struct {
	done  chan struct{}
	value V
	err   error
}

type relayAuthShard[V any] struct {
	mu         sync.Mutex
	values     map[string]relaySnapshot[V]
	negative   map[string]time.Time
	flights    map[string]*relayAuthFlight[V]
	bytes      int
	generation uint64
}

type relayAuthCache[V any] struct {
	shards  [relayAuthShards]relayAuthShard[V]
	entries int
	bytes   int
}

var relayTokens = relayAuthCache[Token]{
	entries: max(1, common.GetEnvOrDefault("REDIS_AUTH_TOKEN_ENTRIES", 2000000)/relayAuthShards),
	bytes:   max(1, common.GetEnvOrDefault("REDIS_AUTH_TOKEN_BYTES", 1024<<20)/relayAuthShards),
}
var relayUsers = relayAuthCache[UserBase]{
	entries: max(1, common.GetEnvOrDefault("REDIS_AUTH_USER_ENTRIES", 1000000)/relayAuthShards),
	bytes:   max(1, common.GetEnvOrDefault("REDIS_AUTH_USER_BYTES", 512<<20)/relayAuthShards),
}

func relaySnapshotTTL() time.Duration {
	return time.Duration(min(tokenCacheTTLSeconds(), 60)) * time.Second
}

func (c *relayAuthCache[V]) shard(key string) *relayAuthShard[V] {
	return &c.shards[maphash.String(relaySnapshotSeed, key)%relayAuthShards]
}

func (c *relayAuthCache[V]) invalidate(key string) {
	s := c.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bytes -= s.values[key].size
	delete(s.values, key)
	delete(s.negative, key)
	s.generation++
}

func (c *relayAuthCache[V]) store(s *relayAuthShard[V], key string, value relaySnapshot[V], generation uint64, now time.Time) {
	if generation != s.generation || !now.Before(value.until) || value.size > c.bytes {
		return
	}
	if s.values == nil {
		s.values = make(map[string]relaySnapshot[V])
	}
	if existing, ok := s.values[key]; ok {
		if existing.until.After(value.until) {
			return
		}
		s.bytes -= existing.size
		delete(s.values, key)
	}
	for len(s.values) >= c.entries || s.bytes+value.size > c.bytes {
		for victim, entry := range s.values {
			s.bytes -= entry.size
			delete(s.values, victim)
			break
		}
	}
	delete(s.negative, key)
	s.values[key] = value
	s.bytes += value.size
}

func (c *relayAuthCache[V]) lookup(ctx context.Context, key string, healthy func(context.Context) (V, relaySnapshot[V], error), load func(context.Context, time.Time) (V, relaySnapshot[V], error)) (V, error) {
	s := c.shard(key)
	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	if !common.RedisRequestDegraded(ctx) {
		value, entry, err := healthy(ctx)
		if err == nil {
			s.mu.Lock()
			c.store(s, key, entry, generation, time.Now())
			s.mu.Unlock()
			return value, nil
		}
		if common.RedisUnavailable(err) {
			common.MarkRedisRequestDegraded(ctx)
		} else {
			s.mu.Lock()
			s.bytes -= s.values[key].size
			delete(s.values, key)
			s.mu.Unlock()
			if errors.Is(err, ErrUserAuthCachePending) {
				var zero V
				return zero, err
			}
		}
	}

	now := time.Now()
	s.mu.Lock()
	if common.RedisRequestDegraded(ctx) {
		if entry, ok := s.values[key]; ok && now.Before(entry.until) {
			s.mu.Unlock()
			return entry.value, nil
		}
	}
	if now.Before(s.negative[key]) {
		s.mu.Unlock()
		var zero V
		return zero, gorm.ErrRecordNotFound
	}
	if flight := s.flights[key]; flight != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		case <-flight.done:
			return flight.value, flight.err
		}
	}
	if !relayAuthAdmission.acquire(now) {
		s.mu.Unlock()
		var zero V
		return zero, ErrRelayDatabaseBusy
	}
	if s.flights == nil {
		s.flights = make(map[string]*relayAuthFlight[V])
	}
	flight := &relayAuthFlight[V]{done: make(chan struct{})}
	s.flights[key] = flight
	generation = s.generation
	s.mu.Unlock()

	queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), relayAuthDBTimeout)
	result, entry, err := load(queryCtx, now)
	cancel()
	relayAuthAdmission.release()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		if generation != s.generation || !time.Now().Before(entry.until) {
			err = ErrRelayDatabaseBusy
		} else {
			c.store(s, key, entry, generation, time.Now())
		}
	} else if errors.Is(err, gorm.ErrRecordNotFound) && generation == s.generation {
		if s.negative == nil {
			s.negative = make(map[string]time.Time)
		}
		if len(s.negative) >= 64 {
			for victim := range s.negative {
				delete(s.negative, victim)
				break
			}
		}
		s.negative[key] = time.Now().Add(2 * time.Second)
	}
	flight.value, flight.err = result, err
	delete(s.flights, key)
	close(flight.done)
	return result, err
}

func tokenRelaySnapshot(token Token, until time.Time) relaySnapshot[Token] {
	token.Key = ""
	token.RemainQuota, token.UsedQuota = 0, 0
	size := 384 + len(token.Name) + len(token.Group) + len(token.AutoGroups) + len(token.ModelLimits) + len(token.RouteStrategy)
	if token.AllowIps != nil {
		ips := *token.AllowIps
		token.AllowIps = &ips
		size += len(ips)
	}
	if token.ExpiredTime != -1 && time.Unix(token.ExpiredTime, 0).Before(until) {
		until = time.Unix(token.ExpiredTime, 0)
	}
	return relaySnapshot[Token]{value: token, until: until, size: size}
}

func GetRelayUserCache(ctx context.Context, id int) (*UserBase, error) {
	if !common.RedisEnabled {
		return GetUserCache(id)
	}
	if id <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	user, err := relayUsers.lookup(ctx, strconv.Itoa(id), func(ctx context.Context) (UserBase, relaySnapshot[UserBase], error) {
		user, err := cacheGetUserBaseContext(ctx, id)
		if err != nil {
			return UserBase{}, relaySnapshot[UserBase]{}, err
		}
		return *user, userRelaySnapshot(*user, time.UnixMilli(user.CacheExpiresAt)), nil
	}, func(ctx context.Context, readAt time.Time) (UserBase, relaySnapshot[UserBase], error) {
		ctx = withBalanceLoadEpoch(ctx)
		var user User
		if err := DB.WithContext(ctx).Omit("password", "access_token").First(&user, id).Error; err != nil {
			return UserBase{}, relaySnapshot[UserBase]{}, err
		}
		base := user.ToBaseUser()
		if !common.RedisRequestDegraded(ctx) {
			err := writeUserCacheContext(ctx, base, true)
			if errors.Is(err, ErrUserAuthCachePending) {
				return UserBase{}, relaySnapshot[UserBase]{}, err
			}
		}
		return *base, userRelaySnapshot(*base, readAt.Add(relaySnapshotTTL())), nil
	})
	return &user, err
}

func userRelaySnapshot(user UserBase, until time.Time) relaySnapshot[UserBase] {
	user.Quota = 0
	return relaySnapshot[UserBase]{
		value: user, until: until,
		size: 256 + len(user.Group) + len(user.Email) + len(user.Username) + len(user.Setting),
	}
}

func getRelayToken(ctx context.Context, key string) (*Token, error) {
	if !common.RedisEnabled {
		return GetTokenByKey(key, false)
	}
	token, err := relayTokens.lookup(ctx, getTokenCacheKey(key), func(ctx context.Context) (Token, relaySnapshot[Token], error) {
		token, err := cacheGetTokenByKeyContext(ctx, key)
		if err != nil {
			return Token{}, relaySnapshot[Token]{}, err
		}
		return *token, tokenRelaySnapshot(*token, time.UnixMilli(token.CacheExpiresAt)), nil
	}, func(ctx context.Context, readAt time.Time) (Token, relaySnapshot[Token], error) {
		ctx = withBalanceLoadEpoch(ctx)
		var token Token
		if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(logger.Silent)}).Where(commonKeyCol+" = ?", key).First(&token).Error; err != nil {
			return Token{}, relaySnapshot[Token]{}, err
		}
		if !common.RedisRequestDegraded(ctx) {
			_, _ = cacheInitTokenContext(ctx, token)
		}
		entry := tokenRelaySnapshot(token, readAt.Add(relaySnapshotTTL()))
		// Expired credentials must reach the normal validity check.
		if token.ExpiredTime != -1 && !readAt.Before(time.Unix(token.ExpiredTime, 0)) {
			return Token{}, relaySnapshot[Token]{}, gorm.ErrRecordNotFound
		}
		return token, entry, nil
	})
	if err != nil {
		return nil, err
	}
	token.Key = key
	if token.AllowIps != nil {
		ips := *token.AllowIps
		token.AllowIps = &ips
	}
	return &token, nil
}
