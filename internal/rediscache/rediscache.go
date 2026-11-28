// Package rediscache adapts go-redis to the tenor.Cache interface.
package rediscache

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache is a fail-open Redis cache: any Redis problem behaves like a miss.
type Cache struct{ rdb *redis.Client }

// New wraps a Redis client.
func New(rdb *redis.Client) *Cache { return &Cache{rdb: rdb} }

// Get returns the cached value for key.
func (c *Cache) Get(ctx context.Context, key string) ([]byte, bool) {
	b, err := c.rdb.Get(ctx, key).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.Warn("redis cache get failed", "err", err)
		}
		return nil, false
	}
	return b, true
}

// Set stores val under key for ttl.
func (c *Cache) Set(ctx context.Context, key string, val []byte, ttl time.Duration) {
	if err := c.rdb.Set(ctx, key, val, ttl).Err(); err != nil {
		slog.Warn("redis cache set failed", "err", err)
	}
}
