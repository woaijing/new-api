package common

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedisBreakerBudgetAndFailureThreshold(t *testing.T) {
	breaker := &redisBreaker{threshold: 3, wake: make(chan struct{}, 1)}
	parent := WithRedisBudget(context.Background())
	budget := parent.Value(redisBudgetKey{}).(*redisBudget)
	budget.spent.Store(int64(redisRequestTimeout - time.Millisecond))
	ctx, err := breaker.BeforeProcess(parent, nil)
	require.NoError(t, err)
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.LessOrEqual(t, time.Until(deadline), time.Millisecond)

	cmd := redis.NewStringCmd(ctx)
	cmd.SetErr(context.DeadlineExceeded)
	require.NoError(t, breaker.AfterProcess(ctx, cmd))
	_, err = breaker.BeforeProcess(parent, nil)
	require.ErrorIs(t, err, ErrRedisUnavailable)

	breaker.observe(0, redis.Nil)
	assert.Zero(t, breaker.state.Load())
	for range 3 {
		breaker.observe(0, context.DeadlineExceeded)
	}
	_, err = breaker.BeforeProcess(context.Background(), nil)
	require.ErrorIs(t, err, ErrRedisUnavailable)
	assert.Len(t, breaker.wake, 1)
	breaker.generation.Add(1)
	breaker.state.Store(0)
	breaker.observe(0, context.DeadlineExceeded)
	assert.Zero(t, breaker.state.Load())
}

// The transport hook returns without dialing. Its final command behaves like
// Redis stalled for two seconds, unless the supplied deadline expires first.
type delayedRedisTransport struct {
	calls int
}

func (h *delayedRedisTransport) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	h.calls++
	delay := 15 * time.Millisecond
	if h.calls >= 3 {
		delay = 2 * time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx, ctx.Err()
	case <-timer.C:
		return ctx, redis.Nil
	}
}

func (*delayedRedisTransport) AfterProcess(context.Context, redis.Cmder) error { return nil }

func (h *delayedRedisTransport) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return h.BeforeProcess(ctx, nil)
}

func (*delayedRedisTransport) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestRedisRequestBudgetClipsBillingCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		oldOperation, oldRequest := redisOperationTimeout, redisRequestTimeout
		redisOperationTimeout, redisRequestTimeout = 20*time.Millisecond, 40*time.Millisecond
		defer func() { redisOperationTimeout, redisRequestTimeout = oldOperation, oldRequest }()
		breaker := &redisBreaker{threshold: 3, wake: make(chan struct{}, 1)}
		client := redis.NewClient(&redis.Options{})
		defer client.Close()
		transport := &delayedRedisTransport{}
		client.AddHook(breaker)
		client.AddHook(transport)

		ctx := WithRedisBudget(t.Context())
		start := time.Now()
		require.ErrorIs(t, client.Get(ctx, "token").Err(), redis.Nil)
		require.ErrorIs(t, client.HGetAll(ctx, "user").Err(), redis.Nil)
		require.ErrorIs(t, client.Eval(ctx, "return 1", nil).Err(), context.DeadlineExceeded)
		require.ErrorIs(t, client.Eval(ctx, "return 1", nil).Err(), ErrRedisUnavailable)
		assert.Equal(t, 40*time.Millisecond, time.Since(start))
		assert.Equal(t, 3, transport.calls)

		for range 2 {
			ctx := WithRedisBudget(t.Context())
			start := time.Now()
			require.ErrorIs(t, client.Get(ctx, "token").Err(), context.DeadlineExceeded)
			assert.Equal(t, 20*time.Millisecond, time.Since(start))
		}
		start = time.Now()
		require.ErrorIs(t, client.Get(WithRedisBudget(t.Context()), "token").Err(), ErrRedisUnavailable)
		assert.Zero(t, time.Since(start))
		assert.Equal(t, 5, transport.calls)
	})
}
