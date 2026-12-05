package cluster

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisLimiter counts rate-limit hits in Redis so that the limit holds for the
// whole cluster and not per instance (fixed one-minute windows).
type RedisLimiter struct {
	rdb    *redis.Client
	prefix string
}

// NewRedisLimiter creates a limiter whose keys start with namespace.
func NewRedisLimiter(rdb *redis.Client, namespace string) *RedisLimiter {
	return &RedisLimiter{rdb: rdb, prefix: namespace + ":rl:"}
}

// Allow records a hit and reports whether it is within limit per window.
// An error means the caller should fall back to its own counter.
func (l *RedisLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	bucket := time.Now().Unix() / int64(window.Seconds())
	k := l.prefix + key + ":" + strconv.FormatInt(bucket, 10)
	pipe := l.rdb.Pipeline()
	incr := pipe.Incr(ctx, k)
	pipe.Expire(ctx, k, window+5*time.Second)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return incr.Val() <= int64(limit), nil
}
