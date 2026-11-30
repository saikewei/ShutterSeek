package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newMockGormDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("gorm.Open: %v", err)
	}
	return db, mock
}

func TestPublicPhotoCache_BitmapCoalescingInvalidateAndFailClosed(t *testing.T) {
	c := newPublicPhotoCache(time.Minute)
	var loads atomic.Int32
	gate := make(chan struct{})

	loader := func(context.Context) ([]int64, error) {
		loads.Add(1)
		<-gate
		return []int64{1, 63, 64, 65, 68655}, nil
	}

	const workers = 30
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := c.Contains(context.Background(), 68655, loader)
			if err != nil || !ok {
				t.Errorf("68655 = (%v, %v), want (true, nil)", ok, err)
			}
		}()
	}
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()

	if loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1", loads.Load())
	}

	// Verify hit/miss boundary conditions without reloading.
	for _, id := range []int64{1, 63, 64, 65, 68655} {
		if ok, err := c.Contains(context.Background(), id, loader); err != nil || !ok {
			t.Fatalf("id %d = (%v, %v), want true", id, ok, err)
		}
	}
	for _, id := range []int64{-1, 0, 2, 62, 66, 68654, 68656, 999999} {
		if ok, err := c.Contains(context.Background(), id, loader); err != nil || ok {
			t.Fatalf("id %d = (%v, %v), want false", id, ok, err)
		}
	}
	if loads.Load() != 1 {
		t.Fatalf("unexpected reload: loads=%d", loads.Load())
	}

	// Immediate invalidation forces reload on next check.
	c.Invalidate()
	ok, err := c.Contains(context.Background(), 68655, func(context.Context) ([]int64, error) {
		loads.Add(1)
		return []int64{1}, nil
	})
	if err != nil || ok {
		t.Fatalf("after revoke 68655 = (%v, %v), want (false, nil)", ok, err)
	}
	if loads.Load() != 2 {
		t.Fatalf("loads = %d, want 2", loads.Load())
	}

	// Fail-closed: loader error must deny access and never poison the cache.
	c.Invalidate()
	boom := errors.New("db down")
	if ok, err := c.Contains(context.Background(), 1, func(context.Context) ([]int64, error) {
		return nil, boom
	}); ok || !errors.Is(err, boom) {
		t.Fatalf("fail-closed = (%v, %v), want (false, boom)", ok, err)
	}
}

func TestAlbumInvalidateCachesClearsPhotoPublicBitmap(t *testing.T) {
	albumSvc := NewAlbumService(nil, nil)
	photoSvc := NewPhotoService(nil, nil, albumSvc)
	photoSvc.publicCache.snap.Store(newPublicBitmap([]int64{42}, time.Minute))

	if photoSvc.publicCache.snap.Load() == nil {
		t.Fatal("expected populated snapshot")
	}
	albumSvc.InvalidateCaches()
	if photoSvc.publicCache.snap.Load() != nil {
		t.Fatal("AlbumService.InvalidateCaches must synchronously clear PhotoService public bitmap")
	}
}

func TestAuthService_UserUpdatedAtCacheAndInvalidate(t *testing.T) {
	db, mock := newMockGormDB(t)
	svc := NewAuthService(db, "unit-secret")
	svc.SetUserCacheTTL(time.Minute)

	tok, err := svc.GenerateToken(7, "guest")
	if err != nil {
		t.Fatal(err)
	}

	past := time.Now().Add(-time.Hour)
	mock.ExpectQuery(`SELECT "updated_at" FROM "users"`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(past))

	// First validation hits DB; subsequent validations must hit L1 cache.
	for i := 0; i < 10; i++ {
		claims, err := svc.ValidateToken(tok)
		if err != nil || claims.UserID != 7 {
			t.Fatalf("call %d: (%+v, %v)", i, claims, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expected exactly 1 DB query for 10 validations: %v", err)
	}

	// Explicit invalidation forces next validation to observe revocation.
	svc.InvalidateUser(7)
	future := time.Now().Add(time.Hour)
	mock.ExpectQuery(`SELECT "updated_at" FROM "users"`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"updated_at"}).AddRow(future))

	if _, err := svc.ValidateToken(tok); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("after invalidate err = %v, want ErrTokenRevoked", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}
