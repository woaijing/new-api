package common

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-redis/redis/v8"
)

const RedisBalanceEpochKey = "quota:balance:epoch"

var ErrRedisUnavailable = errors.New("Redis temporarily unavailable")
var redisOperationTimeout = time.Duration(max(1, GetEnvOrDefault("REDIS_OPERATION_TIMEOUT_MS", 20))) * time.Millisecond
var redisRequestTimeout = time.Duration(max(1, GetEnvOrDefault("REDIS_REQUEST_BUDGET_MS", 40))) * time.Millisecond

type redisBudgetKey struct{}
type redisBudget struct {
	spent  atomic.Int64
	failed atomic.Bool
}

func WithRedisBudget(ctx context.Context) context.Context {
	if ctx.Value(redisBudgetKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, redisBudgetKey{}, &redisBudget{})
}

func RedisHealthy() bool {
	return RedisEnabled && RDB != nil && (redisHealth == nil || redisHealth.state.Load() >= 0)
}

func RedisRequestDegraded(ctx context.Context) bool {
	budget, _ := ctx.Value(redisBudgetKey{}).(*redisBudget)
	if !RedisHealthy() {
		if RedisEnabled && budget != nil {
			budget.failed.Store(true)
		}
		return true
	}
	return budget != nil && (budget.failed.Load() || time.Duration(budget.spent.Load()) >= redisRequestTimeout)
}

func MarkRedisRequestDegraded(ctx context.Context) {
	if budget, _ := ctx.Value(redisBudgetKey{}).(*redisBudget); budget != nil {
		budget.failed.Store(true)
	}
}

func RedisUnavailable(err error) bool {
	var networkError net.Error
	return errors.Is(err, ErrRedisUnavailable) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &networkError)
}

type redisBreaker struct {
	// Negative means open. Only the probe can close it.
	state      atomic.Int64
	generation atomic.Uint64
	fallback   sync.RWMutex
	wake       chan struct{}
	threshold  int64
}

var redisHealth *redisBreaker

type redisOperation struct {
	start      time.Time
	reserved   time.Duration
	parent     context.Context
	cancel     context.CancelFunc
	budget     *redisBudget
	generation uint64
}
type redisOperationKey struct{}

func (b *redisBreaker) before(ctx context.Context) (context.Context, error) {
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	if b.state.Load() < 0 {
		return ctx, ErrRedisUnavailable
	}
	timeout := redisOperationTimeout
	budget, _ := ctx.Value(redisBudgetKey{}).(*redisBudget)
	if budget != nil {
		for {
			used := budget.spent.Load()
			timeout = min(redisOperationTimeout, redisRequestTimeout-time.Duration(used))
			if timeout <= 0 || budget.failed.Load() {
				return ctx, ErrRedisUnavailable
			}
			if budget.spent.CompareAndSwap(used, used+int64(timeout)) {
				break
			}
		}
	}
	start := time.Now()
	limited, cancel := context.WithDeadline(ctx, start.Add(timeout))
	return context.WithValue(limited, redisOperationKey{}, &redisOperation{
		start: start, reserved: timeout, parent: ctx, cancel: cancel, budget: budget, generation: b.generation.Load(),
	}), nil
}

func (b *redisBreaker) observe(generation uint64, err error) {
	for {
		current := b.state.Load()
		if current < 0 || b.generation.Load() != generation {
			return
		}
		next := int64(0)
		if RedisUnavailable(err) {
			next = current + 1
			if next >= b.threshold {
				next = -1
			}
		}
		if b.state.CompareAndSwap(current, next) {
			if next < 0 {
				select {
				case b.wake <- struct{}{}:
				default:
				}
			}
			return
		}
	}
}

func (b *redisBreaker) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return b.before(ctx)
}

func (b *redisBreaker) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return b.before(ctx)
}

func (b *redisBreaker) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	b.after(ctx, cmd.Err())
	return nil
}

func (b *redisBreaker) AfterProcessPipeline(ctx context.Context, cmds []redis.Cmder) error {
	for _, cmd := range cmds {
		if RedisUnavailable(cmd.Err()) {
			b.after(ctx, cmd.Err())
			return nil
		}
	}
	b.after(ctx, nil)
	return nil
}

func (b *redisBreaker) after(ctx context.Context, err error) {
	op, _ := ctx.Value(redisOperationKey{}).(*redisOperation)
	if op == nil {
		return
	}
	op.cancel()
	if op.budget != nil {
		op.budget.spent.Add(-int64(max(0, op.reserved-time.Since(op.start))))
		if RedisUnavailable(err) {
			op.budget.failed.Store(true)
		}
	}
	if op.parent.Err() == nil {
		b.observe(op.generation, err)
	}
}

func (b *redisBreaker) probe(client *redis.Client) {
	initial := time.Duration(max(1, GetEnvOrDefault("REDIS_PROBE_INITIAL_MS", 1000))) * time.Millisecond
	ceiling := max(initial, time.Duration(GetEnvOrDefault("REDIS_PROBE_MAX_MS", 30000))*time.Millisecond)
	required := max(1, GetEnvOrDefault("REDIS_PROBE_SUCCESSES", 2))
	for range b.wake {
		delay, consecutive := initial, 0
		for b.state.Load() < 0 {
			time.Sleep(delay - time.Duration(rand.Int64N(max(1, int64(delay/5)))))
			ctx, cancel := context.WithTimeout(context.Background(), redisOperationTimeout)
			err := client.Eval(ctx, `return redis.call('SET', 'quota:redis:probe', '1', 'PX', 1000)`, nil).Err()
			cancel()
			if err != nil {
				consecutive = 0
				delay = min(2*delay, ceiling)
				continue
			}
			consecutive++
			delay = initial
			if consecutive < required {
				continue
			}
			b.fallback.Lock()
			ctx, cancel = context.WithTimeout(context.Background(), redisOperationTimeout)
			err = client.Incr(ctx, RedisBalanceEpochKey).Err()
			cancel()
			if err == nil {
				b.generation.Add(1)
				b.state.Store(0)
			}
			b.fallback.Unlock()
		}
	}
}

// BeginRedisBalanceFallback keeps the local breaker open until a database
// reservation finishes. Even a single failed write needs a new epoch because
// its cache-side result may be unknown.
func BeginRedisBalanceFallback() (func(), bool) {
	b := redisHealth
	if b == nil {
		return func() {}, true
	}
	if !b.fallback.TryRLock() {
		return nil, false
	}
	if b.state.Swap(-1) >= 0 {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
	return b.fallback.RUnlock, true
}
