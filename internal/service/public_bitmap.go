package service

import (
	"context"
	"sync/atomic"
	"time"
)

const defaultPublicBitmapTTL = 5 * time.Minute

type publicBitmap struct {
	words     []uint64
	expiresAt time.Time
}

func newPublicBitmap(ids []int64, ttl time.Duration) *publicBitmap {
	var maxID int64
	for _, id := range ids {
		if id > maxID {
			maxID = id
		}
	}
	var words []uint64
	if maxID > 0 {
		words = make([]uint64, int(maxID>>6)+1)
		for _, id := range ids {
			if id > 0 {
				words[id>>6] |= uint64(1) << (uint(id) & 63)
			}
		}
	}
	return &publicBitmap{
		words:     words,
		expiresAt: time.Now().Add(ttl),
	}
}

func (b *publicBitmap) contains(id int64) bool {
	if b == nil || id <= 0 {
		return false
	}
	idx := int(id >> 6)
	if idx < 0 || idx >= len(b.words) {
		return false
	}
	return (b.words[idx] & (uint64(1) << (uint(id) & 63))) != 0
}

func (b *publicBitmap) expired(now time.Time) bool {
	return b == nil || now.After(b.expiresAt)
}

// publicPhotoCache holds an immutable lock-free bitset of all photo IDs that
// belong to at least one public album. Reads are O(1) bit checks (~5ns); writes
// invalidate immediately via AlbumService.InvalidateCaches, with a 5m fallback
// TTL for out-of-band SQL edits.
type publicPhotoCache struct {
	ttl    time.Duration
	snap   atomic.Pointer[publicBitmap]
	flight flightGroup[*publicBitmap]
}

func newPublicPhotoCache(ttl time.Duration) *publicPhotoCache {
	if ttl <= 0 {
		ttl = defaultPublicBitmapTTL
	}
	return &publicPhotoCache{ttl: ttl}
}

func (c *publicPhotoCache) Contains(ctx context.Context, id int64, load func(context.Context) ([]int64, error)) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	if b := c.snap.Load(); b != nil && !b.expired(time.Now()) {
		return b.contains(id), nil
	}
	b, err := c.flight.Do("public", func() (*publicBitmap, error) {
		if cur := c.snap.Load(); cur != nil && !cur.expired(time.Now()) {
			return cur, nil
		}
		ids, err := load(ctx)
		if err != nil {
			return nil, err
		}
		fresh := newPublicBitmap(ids, c.ttl)
		c.snap.Store(fresh)
		return fresh, nil
	})
	if err != nil {
		// Fail closed: never guess visibility if DB lookup failed.
		return false, err
	}
	return b.contains(id), nil
}

func (c *publicPhotoCache) Invalidate() {
	if c == nil {
		return
	}
	c.snap.Store(nil)
}
