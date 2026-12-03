package state

import (
	"context"
	"fmt"
	"testing"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func TestStore_SaveAndRecentTraces_RedisAndMemory(t *testing.T) {
	// 1) In-memory fallback
	memStore := NewStore(nil)
	for i := 1; i <= 3; i++ {
		memStore.SaveTrace(context.Background(), TraceRecord{
			ID:          fmt.Sprintf("turn-%d", i),
			ConvKey:     "dm:1",
			Scope:       "admin",
			Status:      "ok",
			UserMessage: fmt.Sprintf("msg-%d", i),
		})
	}
	gotMem := memStore.RecentTraces(context.Background(), 2)
	if len(gotMem) != 2 || gotMem[0].ID != "turn-3" || gotMem[1].ID != "turn-2" {
		t.Fatalf("unexpected memory traces: %+v", gotMem)
	}

	// 2) Redis-backed list + cap at maxStoredTraces
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	redisStore := NewStore(rdb)
	ctx := context.Background()
	for i := 1; i <= maxStoredTraces+5; i++ {
		redisStore.SaveTrace(ctx, TraceRecord{
			ID:          fmt.Sprintf("turn-%d", i),
			ConvKey:     "group:100",
			Scope:       "public",
			Status:      "ok",
			UserMessage: fmt.Sprintf("query-%d", i),
		})
	}

	all := redisStore.RecentTraces(ctx, maxStoredTraces+10)
	if len(all) != maxStoredTraces {
		t.Fatalf("stored traces len = %d, want capped %d", len(all), maxStoredTraces)
	}
	if all[0].ID != fmt.Sprintf("turn-%d", maxStoredTraces+5) {
		t.Fatalf("newest trace = %q, want turn-%d", all[0].ID, maxStoredTraces+5)
	}
}
