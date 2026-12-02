package services

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// NatureCounters are the Redis counters Tanya Alam uses: calls per day to
// Pl@ntNet (the free-plan guard) and per-account / per-device abuse caps.
type NatureCounters interface {
	// PlantNetCalls adds one to the UTC day's Pl@ntNet count and returns it.
	PlantNetCalls(ctx context.Context, day string) (int64, error)
	// Hit adds one to key, expiring it after ttl on first use, and returns the
	// new count.
	Hit(ctx context.Context, key string, ttl time.Duration) (int64, error)
}

// RedisNatureCounters implements NatureCounters on Redis.
type RedisNatureCounters struct{ rdb *redis.Client }

func NewRedisNatureCounters(rdb *redis.Client) *RedisNatureCounters {
	return &RedisNatureCounters{rdb: rdb}
}

func (c *RedisNatureCounters) PlantNetCalls(ctx context.Context, day string) (int64, error) {
	return c.Hit(ctx, "nature:plantnet:"+day, 48*time.Hour)
}

func (c *RedisNatureCounters) Hit(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	n, err := c.rdb.Incr(ctx, key).Result()
	if err != nil {
		return 0, err
	}
	if n == 1 {
		c.rdb.Expire(ctx, key, ttl)
	}
	return n, nil
}

// MemNatureCounters is the in-process fallback used when Redis is not
// configured (development, tests). It forgets everything on restart.
type MemNatureCounters struct {
	mu sync.Mutex
	m  map[string]int64
}

func NewMemNatureCounters() *MemNatureCounters { return &MemNatureCounters{m: map[string]int64{}} }

func (c *MemNatureCounters) PlantNetCalls(ctx context.Context, day string) (int64, error) {
	return c.Hit(ctx, "nature:plantnet:"+day, 0)
}

func (c *MemNatureCounters) Hit(_ context.Context, key string, _ time.Duration) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key]++
	return c.m[key], nil
}

// dayCounterAdapter lets the Pl@ntNet adapter count through NatureCounters.
type dayCounterAdapter struct{ c NatureCounters }

func (d dayCounterAdapter) Incr(ctx context.Context, day string) (int64, error) {
	return d.c.PlantNetCalls(ctx, day)
}

// capKey is the abuse-cap counter key for scope ("acct" or "dev") and id.
func capKey(scope, id, day string) string { return fmt.Sprintf("nature:cap:%s:%s:%s", scope, id, day) }
