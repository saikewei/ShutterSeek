package state

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func exerciseStore(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	conv := "group:12345"

	// Rate limit
	if !s.AllowRate(ctx, conv, 2) || !s.AllowRate(ctx, conv, 2) {
		t.Fatal("expected first 2 rate checks to pass")
	}
	if s.AllowRate(ctx, conv, 2) {
		t.Fatal("expected 3rd rate check to fail")
	}

	// Seen IDs
	s.RecordSeenPhotos(ctx, conv, []int64{10, 20, 30})
	s.RecordSeenPhotos(ctx, conv, []int64{20, 40})
	seen := s.SeenPhotoIDs(ctx, conv)
	if len(seen) != 4 {
		t.Fatalf("seen len = %d, want 4 (%v)", len(seen), seen)
	}

	// History rolling cap at maxTurns (6) and PhotoCount persistence
	for i := 0; i < 8; i++ {
		s.AppendHistory(ctx, conv, "u", "a")
	}
	s.AppendHistoryWithPhotos(ctx, conv, "u-photo", "a-photo", 3)
	hist := s.History(ctx, conv)
	if len(hist) != maxTurns {
		t.Fatalf("history len = %d, want %d", len(hist), maxTurns)
	}
	if last := hist[len(hist)-1]; last.User != "u-photo" || last.Assistant != "a-photo" || last.PhotoCount != 3 {
		t.Fatalf("last turn = %+v, want u-photo/a-photo/PhotoCount=3", last)
	}

	// Clear resets both history and seen IDs
	s.Clear(ctx, conv)
	if len(s.History(ctx, conv)) != 0 || len(s.SeenPhotoIDs(ctx, conv)) != 0 {
		t.Fatal("expected Clear to wipe history and seen IDs")
	}
}

func TestStoreWithRedisAndMemoryFallback(t *testing.T) {
	t.Run("redis", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
		exerciseStore(t, NewStore(rdb))
	})

	t.Run("memory", func(t *testing.T) {
		exerciseStore(t, NewStore(nil))
	})
}
