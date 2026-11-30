package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Cache keys and TTLs. Write paths actively invalidate affected keys via
// AlbumService.InvalidateCaches and UploadService's CacheInvalidator, so
// albums and first-page entries can safely stay warm longer than 60s.
const (
	KeyTotalPhotos = "cache:total_photos"
	KeyFirstPage   = "cache:first_page:"
	TTLTotal       = 5 * time.Minute
	TTLFirstPage   = 10 * time.Minute
	TTLAlbums      = 10 * time.Minute
	TTLDates       = 5 * time.Minute

	cacheOpTimeout   = 300 * time.Millisecond
	cacheCBThreshold = int32(3)
	cacheCBCooldown  = 30 * time.Second
)

// Cache wraps Redis operations with bounded timeouts and a lightweight circuit
// breaker. A nil Redis client safely degrades to cache misses (no-op).
type Cache struct {
	Redis *goredis.Client

	// Optional overrides for tests.
	OpTimeout  time.Duration
	CBCooldown time.Duration

	consecFails   atomic.Int32
	openUntilNano atomic.Int64
}

func (c *Cache) opTimeout() time.Duration {
	if c.OpTimeout > 0 {
		return c.OpTimeout
	}
	return cacheOpTimeout
}

func (c *Cache) cbCooldown() time.Duration {
	if c.CBCooldown > 0 {
		return c.CBCooldown
	}
	return cacheCBCooldown
}

// allow reports whether a Redis operation should be attempted right now.
// When the breaker is open, callers skip Redis immediately until cooldown ends.
func (c *Cache) allow() bool {
	if c == nil || c.Redis == nil {
		return false
	}
	until := c.openUntilNano.Load()
	if until == 0 {
		return true
	}
	if time.Now().UnixNano() < until {
		return false
	}
	// Cooldown elapsed: allow a single probe request and reset the gate.
	c.openUntilNano.CompareAndSwap(until, 0)
	return true
}

func (c *Cache) record(err error) {
	if err == nil || errors.Is(err, goredis.Nil) {
		c.consecFails.Store(0)
		c.openUntilNano.Store(0)
		return
	}
	if c.consecFails.Add(1) >= cacheCBThreshold {
		c.openUntilNano.Store(time.Now().Add(c.cbCooldown()).UnixNano())
	}
}

func (c *Cache) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), c.opTimeout())
}

func (c *Cache) GetJSON(key string, dst any) bool {
	data, ok := c.GetBytes(key)
	if !ok {
		return false
	}
	return json.Unmarshal(data, dst) == nil
}

func (c *Cache) SetJSON(key string, v any, ttl time.Duration) {
	if !c.allow() {
		return
	}
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.SetBytes(key, data, ttl)
}

func (c *Cache) GetBytes(key string) ([]byte, bool) {
	if !c.allow() {
		return nil, false
	}
	ctx, cancel := c.opCtx()
	defer cancel()
	data, err := c.Redis.Get(ctx, key).Bytes()
	c.record(err)
	if err != nil {
		return nil, false
	}
	return data, true
}

func (c *Cache) SetBytes(key string, data []byte, ttl time.Duration) {
	if !c.allow() {
		return
	}
	ctx, cancel := c.opCtx()
	defer cancel()
	err := c.Redis.Set(ctx, key, data, ttl).Err()
	c.record(err)
}

func (c *Cache) Touch(key string, ttl time.Duration) {
	if !c.allow() || ttl <= 0 {
		return
	}
	ctx, cancel := c.opCtx()
	defer cancel()
	err := c.Redis.Expire(ctx, key, ttl).Err()
	c.record(err)
}

func (c *Cache) Del(keys ...string) {
	if !c.allow() || len(keys) == 0 {
		return
	}
	ctx, cancel := c.opCtx()
	defer cancel()
	err := c.Redis.Del(ctx, keys...).Err()
	c.record(err)
}

// DelPatterns deletes keys matching each glob pattern via SCAN+DEL.
func (c *Cache) DelPatterns(patterns ...string) {
	if !c.allow() {
		return
	}
	for _, pat := range patterns {
		var cursor uint64
		for {
			ctx, cancel := c.opCtx()
			keys, next, err := c.Redis.Scan(ctx, cursor, pat, 100).Result()
			cancel()
			c.record(err)
			if err != nil {
				break
			}
			if len(keys) > 0 {
				dctx, dcancel := c.opCtx()
				derr := c.Redis.Del(dctx, keys...).Err()
				dcancel()
				c.record(derr)
				if derr != nil {
					break
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
}

// flightGroup coalesces concurrent calls for the same key into a single load.
type flightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

type flightCall[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

func (g *flightGroup[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &flightCall[T]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		c.wg.Done()
	}()

	c.val, c.err = fn()
	return c.val, c.err
}
