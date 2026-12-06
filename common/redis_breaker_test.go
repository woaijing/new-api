package common

import (
	"context"
	"testing"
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
