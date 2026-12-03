package state

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

const (
	historyTTL = 30 * time.Minute
	seenTTL    = 24 * time.Hour
	maxTurns   = 6
	maxSeenIDs = 100
)

// Turn represents a single user/assistant conversation exchange stored for context.
type Turn struct {
	User       string `json:"user"`
	Assistant  string `json:"assistant"`
	PhotoCount int    `json:"photo_count,omitempty"`
}

// Store persists conversation history, seen photo IDs, and rate-limit counters
// in Redis (qqbot:* prefix) with transparent in-memory fallback.
type Store struct {
	rdb *goredis.Client

	mu       sync.Mutex
	history  map[string]memEntry[[]Turn]
	seen     map[string]memEntry[[]int64]
	rateHits map[string]memRate
	traces   []TraceRecord
}

type memEntry[T any] struct {
	val       T
	expiresAt time.Time
}

type memRate struct {
	window int64
	count  int
}

// NewRedisClient creates a short-timeout Redis client matching ShutterSeek's resilience policy.
func NewRedisClient(host string, port int, password string, db int) *goredis.Client {
	if host == "" {
		return nil
	}
	return goredis.NewClient(&goredis.Options{
		Addr:         fmt.Sprintf("%s:%d", host, port),
		Password:     password,
		DB:           db,
		DialTimeout:  500 * time.Millisecond,
		ReadTimeout:  300 * time.Millisecond,
		WriteTimeout: 300 * time.Millisecond,
		MaxRetries:   1,
	})
}

// NewStore creates a Store backed by rdb (nil selects pure in-memory mode).
func NewStore(rdb *goredis.Client) *Store {
	return &Store{
		rdb:      rdb,
		history:  make(map[string]memEntry[[]Turn]),
		seen:     make(map[string]memEntry[[]int64]),
		rateHits: make(map[string]memRate),
	}
}

// AllowRate returns true if bucket has remaining quota in the current 1-minute window.
func (s *Store) AllowRate(ctx context.Context, bucket string, maxPerMin int) bool {
	if maxPerMin <= 0 {
		return true
	}
	now := time.Now()
	win := now.Unix() / 60
	key := fmt.Sprintf("qqbot:rl:%s:%d", bucket, win)

	if s.rdb != nil {
		count, err := s.rdb.Incr(ctx, key).Result()
		if err == nil {
			if count == 1 {
				_ = s.rdb.Expire(ctx, key, 2*time.Minute).Err()
			}
			return count <= int64(maxPerMin)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.rateHits {
		if v.window < win-1 {
			delete(s.rateHits, k)
		}
	}
	entry := s.rateHits[bucket]
	if entry.window != win {
		entry = memRate{window: win, count: 0}
	}
	entry.count++
	s.rateHits[bucket] = entry
	return entry.count <= maxPerMin
}

// SeenPhotoIDs returns recently delivered photo IDs for convKey.
func (s *Store) SeenPhotoIDs(ctx context.Context, convKey string) []int64 {
	key := "qqbot:seen:" + convKey
	if s.rdb != nil {
		raw, err := s.rdb.LRange(ctx, key, 0, maxSeenIDs-1).Result()
		if err == nil {
			out := make([]int64, 0, len(raw))
			seen := make(map[int64]bool, len(raw))
			for _, item := range raw {
				id, err := strconv.ParseInt(item, 10, 64)
				if err == nil && id > 0 && !seen[id] {
					seen[id] = true
					out = append(out, id)
				}
			}
			return out
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.seen[convKey]
	if !ok || time.Now().After(e.expiresAt) {
		delete(s.seen, convKey)
		return nil
	}
	cp := make([]int64, len(e.val))
	copy(cp, e.val)
	return cp
}

// RecordSeenPhotos prepends delivered photo IDs to convKey's deduplication list.
func (s *Store) RecordSeenPhotos(ctx context.Context, convKey string, ids []int64) {
	if len(ids) == 0 {
		return
	}
	key := "qqbot:seen:" + convKey
	if s.rdb != nil {
		vals := make([]interface{}, 0, len(ids))
		for _, id := range ids {
			if id > 0 {
				vals = append(vals, strconv.FormatInt(id, 10))
			}
		}
		if len(vals) > 0 {
			pipe := s.rdb.Pipeline()
			pipe.LPush(ctx, key, vals...)
			pipe.LTrim(ctx, key, 0, maxSeenIDs-1)
			pipe.Expire(ctx, key, seenTTL)
			if _, err := pipe.Exec(ctx); err == nil {
				return
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var existing []int64
	if e, ok := s.seen[convKey]; ok && now.Before(e.expiresAt) {
		existing = e.val
	}
	merged := make([]int64, 0, len(ids)+len(existing))
	dup := make(map[int64]bool, len(ids)+len(existing))
	for _, id := range ids {
		if id > 0 && !dup[id] {
			dup[id] = true
			merged = append(merged, id)
		}
	}
	for _, id := range existing {
		if !dup[id] {
			dup[id] = true
			merged = append(merged, id)
		}
		if len(merged) >= maxSeenIDs {
			break
		}
	}
	s.seen[convKey] = memEntry[[]int64]{val: merged, expiresAt: now.Add(seenTTL)}
}

// History returns the rolling conversation history (oldest to newest) for convKey.
func (s *Store) History(ctx context.Context, convKey string) []Turn {
	key := "qqbot:hist:" + convKey
	if s.rdb != nil {
		raw, err := s.rdb.Get(ctx, key).Bytes()
		if err == nil {
			var turns []Turn
			if json.Unmarshal(raw, &turns) == nil {
				return turns
			}
		} else if err == goredis.Nil {
			return nil
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.history[convKey]
	if !ok || time.Now().After(e.expiresAt) {
		delete(s.history, convKey)
		return nil
	}
	cp := make([]Turn, len(e.val))
	copy(cp, e.val)
	return cp
}

// AppendHistory appends a conversation turn and retains the most recent maxTurns exchanges.
func (s *Store) AppendHistory(ctx context.Context, convKey, userMsg, assistantMsg string) {
	s.AppendHistoryWithPhotos(ctx, convKey, userMsg, assistantMsg, 0)
}

// AppendHistoryWithPhotos appends a conversation turn with delivered photo count and retains the most recent maxTurns exchanges.
func (s *Store) AppendHistoryWithPhotos(ctx context.Context, convKey, userMsg, assistantMsg string, photoCount int) {
	turns := s.History(ctx, convKey)
	turns = append(turns, Turn{User: userMsg, Assistant: assistantMsg, PhotoCount: photoCount})
	if len(turns) > maxTurns {
		turns = turns[len(turns)-maxTurns:]
	}

	key := "qqbot:hist:" + convKey
	if s.rdb != nil {
		if data, err := json.Marshal(turns); err == nil {
			if s.rdb.Set(ctx, key, data, historyTTL).Err() == nil {
				return
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.history[convKey] = memEntry[[]Turn]{val: turns, expiresAt: time.Now().Add(historyTTL)}
}

// Clear resets history and seen photo IDs for convKey.
func (s *Store) Clear(ctx context.Context, convKey string) {
	if s.rdb != nil {
		_ = s.rdb.Del(ctx, "qqbot:hist:"+convKey, "qqbot:seen:"+convKey).Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.history, convKey)
	delete(s.seen, convKey)
}
