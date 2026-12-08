package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
)

const redisRateLimitNamespace = "rateLimit:v2"

// Redis rate limiting intentionally uses a fixed window. The single Lua script
// makes increment, expiry, and the limit decision atomic, while retaining the
// simple fixed-window behavior: traffic at a window boundary can burst up to
// twice the configured limit. Do not replace this with a sliding-window ZSET
// unless that externally visible behavior is intentionally changed.
const redisFixedWindowScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  ttl = redis.call('TTL', KEYS[1])
end
if count > tonumber(ARGV[1]) then
  return {0, count, ttl}
end
return {1, count, ttl}
`

// statusClientClosedRequest is the nginx convention for a request the client
// abandoned before the server responded. It is never seen by the client and
// only keeps access logs from counting the abort as a server error.
const statusClientClosedRequest = 499

var inMemoryRateLimiter common.ShardedRateLimiter
var nextRateLimitFallbackWarning atomic.Int64

func warnRateLimitFallback(ctx context.Context) {
	now := time.Now()
	next := nextRateLimitFallbackWarning.Load()
	if now.UnixNano() >= next && nextRateLimitFallbackWarning.CompareAndSwap(next, now.Add(time.Minute).UnixNano()) {
		logger.LogWarn(ctx, common.LogText("Redis rate limiting unavailable, using node-local limits"))
	}
}

// requestCanceledByClient reports whether a Redis rate limit failure was caused
// by the client closing its request.
func requestCanceledByClient(c *gin.Context, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(c.Request.Context().Err(), context.Canceled)
}

var defNext = func(c *gin.Context) {
	c.Next()
}

func redisIPRateLimitKey(mark string, clientIP string) string {
	return fmt.Sprintf("%s:ip:%s:%s", redisRateLimitNamespace, mark, clientIP)
}

func redisUserRateLimitKey(mark string, userID int) string {
	return fmt.Sprintf("%s:user:%s:%d", redisRateLimitNamespace, mark, userID)
}

func redisReplyInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer reply type %T", value)
	}
}

func redisFixedWindowTake(ctx context.Context, key string, maxRequestNum int, duration int64) (bool, int64, int64, error) {
	if common.RDB == nil {
		return false, 0, 0, errors.New("Redis client is not initialized")
	}
	if key == "" {
		return false, 0, 0, errors.New("rate limit key is empty")
	}
	if maxRequestNum <= 0 {
		return false, 0, 0, errors.New("rate limit maximum must be positive")
	}
	if duration <= 0 {
		return false, 0, 0, errors.New("rate limit duration must be positive")
	}

	values, err := common.RDB.Eval(
		ctx,
		redisFixedWindowScript,
		[]string{key},
		maxRequestNum,
		duration,
	).Slice()
	if err != nil {
		return false, 0, 0, err
	}
	if len(values) != 3 {
		return false, 0, 0, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}

	allowedValue, err := redisReplyInteger(values[0])
	if err != nil {
		return false, 0, 0, err
	}
	count, err := redisReplyInteger(values[1])
	if err != nil {
		return false, 0, 0, err
	}
	ttlSeconds, err := redisReplyInteger(values[2])
	if err != nil {
		return false, 0, 0, err
	}

	return allowedValue == 1, count, ttlSeconds, nil
}

// redisRateLimitTake shares the Redis budget with other limiters on the same request.
func redisRateLimitTake(c *gin.Context, key string, maxRequestNum int, duration int64) (bool, int64, error) {
	ctx := common.WithRedisBudget(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	if err := ctx.Err(); err != nil {
		return false, 0, err
	}
	if common.RedisRequestDegraded(ctx) {
		return false, 0, common.ErrRedisUnavailable
	}
	allowed, _, ttl, err := redisFixedWindowTake(ctx, key, maxRequestNum, duration)
	return allowed, ttl, err
}

func rateLimitRequest(c *gin.Context, key string, maxRequestNum int, duration int64) {
	if common.RedisEnabled {
		allowed, ttl, err := redisRateLimitTake(c, key, maxRequestNum, duration)
		if err == nil {
			if !allowed {
				writeRateLimited(c, ttl)
			}
			return
		}
		if requestCanceledByClient(c, err) {
			c.AbortWithStatus(statusClientClosedRequest)
			return
		}
		if c.Request.Context().Err() != nil || maxRequestNum <= 0 || duration <= 0 {
			logger.LogError(c.Request.Context(), common.LogText("rate limit check failed: %v", err))
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
		common.MarkRedisRequestDegraded(c.Request.Context())
		warnRateLimitFallback(c.Request.Context())
	}
	if !inMemoryRateLimiter.Shard(key, common.RateLimitKeyExpirationDuration).Request(key, maxRequestNum, duration) {
		writeRateLimited(c, duration)
	}
}

// writeRateLimited rejects the request with 429 and a Retry-After hint so
// clients can back off instead of treating the rejection as a fatal error.
// The in-memory limiter cannot report the remaining window, so callers
// without a TTL pass the full window duration as a conservative upper bound.
func writeRateLimited(c *gin.Context, retryAfterSeconds int64) {
	if retryAfterSeconds > 0 {
		c.Header("Retry-After", strconv.FormatInt(retryAfterSeconds, 10))
	}
	c.Status(http.StatusTooManyRequests)
	c.Abort()
}

func rateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	return func(c *gin.Context) {
		rateLimitRequest(c, redisIPRateLimitKey(mark, c.ClientIP()), maxRequestNum, duration)
	}
}

// GlobalWebRateLimit limits dashboard pages and other fallback paths per IP.
// Files that exist in the frontend build count against a separate static
// limiter instead, so lazy-loaded chunks and icons do not use up the page
// budget. The static limiter is disabled by default.
func GlobalWebRateLimit(frontendFS static.ServeFileSystem) func(c *gin.Context) {
	webLimit := defNext
	if common.GlobalWebRateLimitEnable {
		webLimit = rateLimitFactory(common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration, "GW")
	}
	staticLimit := defNext
	if common.GlobalStaticRateLimitEnable {
		staticLimit = rateLimitFactory(common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration, "GS")
	}
	return func(c *gin.Context) {
		if frontendFS.Exists("/", c.Request.URL.Path) {
			staticLimit(c)
			return
		}
		webLimit(c)
	}
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	if common.GlobalApiRateLimitEnable {
		return rateLimitFactory(common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration, "GA")
	}
	return defNext
}

func CriticalRateLimit() func(c *gin.Context) {
	if common.CriticalRateLimitEnable {
		return rateLimitFactory(common.CriticalRateLimitNum, common.CriticalRateLimitDuration, "CT")
	}
	return defNext
}

// AllowSessionRefresh uses an empty SID for requests without a verified credential.
func AllowSessionRefresh(c *gin.Context, verifiedSID string) bool {
	if verifiedSID == "" {
		rateLimitRequest(c, redisIPRateLimitKey("SRF", c.ClientIP()), common.CriticalRateLimitNum, common.CriticalRateLimitDuration)
	} else if common.SessionRefreshRateLimitEnable {
		rateLimitRequest(c, redisRateLimitNamespace+":session:SRF:"+verifiedSID, common.SessionRefreshRateLimitNum, common.SessionRefreshRateLimitDuration)
	}
	return !c.IsAborted()
}

func UserCriticalRateLimit(scope string) func(c *gin.Context) {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(
		common.CriticalRateLimitNum,
		common.CriticalRateLimitDuration,
		"UC:"+scope,
	)
}

func DownloadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.DownloadRateLimitNum, common.DownloadRateLimitDuration, "DW")
}

func UploadRateLimit() func(c *gin.Context) {
	return rateLimitFactory(common.UploadRateLimitNum, common.UploadRateLimitDuration, "UP")
}

// userRateLimitFactory creates a rate limiter keyed by authenticated user ID
// instead of client IP, making it resistant to proxy rotation attacks.
// Must be used AFTER authentication middleware (UserAuth).
func userRateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		if userID == 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		rateLimitRequest(c, redisUserRateLimitKey(mark, userID), maxRequestNum, duration)
	}
}

// SearchRateLimit returns a per-user rate limiter for search endpoints.
// Configurable via SEARCH_RATE_LIMIT_ENABLE / SEARCH_RATE_LIMIT / SEARCH_RATE_LIMIT_DURATION.
func SearchRateLimit() func(c *gin.Context) {
	if !common.SearchRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.SearchRateLimitNum, common.SearchRateLimitDuration, "SR")
}
