package service

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func newTestCache(t *testing.T) (*Cache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	c := &Cache{Redis: goredis.NewClient(&goredis.Options{Addr: mr.Addr()})}
	return c, mr
}

func TestCacheGetSetJSON(t *testing.T) {
	c, _ := newTestCache(t)
	type payload struct {
		N int
	}
	c.SetJSON("k:v1", payload{N: 42}, time.Minute)
	var got payload
	if !c.GetJSON("k:v1", &got) || got.N != 42 {
		t.Fatalf("got %+v", got)
	}
	var miss payload
	if c.GetJSON("k:miss", &miss) {
		t.Fatal("expected miss")
	}
}

func TestCacheNilRedisNoop(t *testing.T) {
	c := &Cache{Redis: nil}
	c.SetJSON("k", 1, time.Minute)
	if c.GetJSON("k", new(int)) {
		t.Fatal("nil redis must miss")
	}
	c.DelPatterns("cache:first_page:*")
}

func TestCacheDelPatterns(t *testing.T) {
	c, mr := newTestCache(t)
	c.SetJSON("cache:first_page:guest:50", 1, time.Minute)
	c.SetJSON("cache:first_page:50", 2, time.Minute)
	c.SetJSON("cache:albums:guest", 3, time.Minute)
	c.DelPatterns("cache:first_page:*")
	if mr.Exists("cache:first_page:guest:50") || mr.Exists("cache:first_page:50") {
		t.Fatal("first_page keys should be deleted")
	}
	if !mr.Exists("cache:albums:guest") {
		t.Fatal("albums key should remain")
	}
}

func TestCacheCircuitBreakerOpensAndRecovers(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	rdb := goredis.NewClient(&goredis.Options{
		Addr:        addr,
		DialTimeout: 50 * time.Millisecond,
		ReadTimeout: 50 * time.Millisecond,
		MaxRetries:  0,
	})
	defer rdb.Close()

	c := &Cache{
		Redis:      rdb,
		OpTimeout:  80 * time.Millisecond,
		CBCooldown: 120 * time.Millisecond,
	}
	c.SetBytes("k", []byte("ok"), time.Minute)
	if got, ok := c.GetBytes("k"); !ok || string(got) != "ok" {
		t.Fatalf("initial get = (%q, %v)", got, ok)
	}

	// Shut down Redis and trigger cacheCBThreshold consecutive failures.
	mr.Close()
	for i := 0; i < int(cacheCBThreshold); i++ {
		if _, ok := c.GetBytes("k"); ok {
			t.Fatal("expected miss while redis is down")
		}
	}
	if c.openUntilNano.Load() == 0 {
		t.Fatal("expected circuit breaker to open")
	}

	// While open, calls must short-circuit immediately without dialing Redis.
	t0 := time.Now()
	for i := 0; i < 50; i++ {
		c.GetBytes("k")
	}
	if elapsed := time.Since(t0); elapsed > 20*time.Millisecond {
		t.Fatalf("open breaker took %v for 50 calls, expected instant short-circuit", elapsed)
	}

	// Wait for cooldown and verify probe resets breaker against a live Redis.
	time.Sleep(150 * time.Millisecond)
	mr2 := miniredis.RunT(t)
	c.Redis = goredis.NewClient(&goredis.Options{Addr: mr2.Addr()})
	defer c.Redis.Close()
	c.SetBytes("k2", []byte("back"), time.Minute)
	if got, ok := c.GetBytes("k2"); !ok || string(got) != "back" {
		t.Fatalf("recovery get = (%q, %v)", got, ok)
	}
	if c.openUntilNano.Load() != 0 {
		t.Fatal("expected circuit breaker to close after recovery")
	}
}

func TestFlightGroupCoalescesConcurrentCalls(t *testing.T) {
	var fg flightGroup[int]
	var calls atomic.Int32
	gate := make(chan struct{})

	const workers = 20
	var wg sync.WaitGroup
	results := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			v, err := fg.Do("same", func() (int, error) {
				calls.Add(1)
				<-gate
				return 99, nil
			})
			if err != nil {
				t.Errorf("err = %v", err)
			}
			results[idx] = v
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	for i, v := range results {
		if v != 99 {
			t.Fatalf("results[%d] = %d, want 99", i, v)
		}
	}
}
