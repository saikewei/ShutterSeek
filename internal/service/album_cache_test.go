package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestListAlbumsCacheByRole(t *testing.T) {
	c, _ := newTestCache(t)
	s := NewAlbumService(nil, c)
	s.Cache.SetJSON("cache:albums:", []AlbumItem{{ID: 1, Title: "cached"}}, time.Minute)
	items, err := s.ListAlbums(context.Background(), "admin")
	if err != nil || len(items) != 1 || items[0].Title != "cached" {
		t.Fatalf("cache hit: %v %+v", err, items)
	}
}

func TestListAlbumPhotosPageCacheHit(t *testing.T) {
	c, _ := newTestCache(t)
	s := NewAlbumService(nil, c)
	page := &AlbumPhotoPage{Total: 3}
	data, _ := json.Marshal(page)
	c.Redis.Set(context.Background(), "cache:album_photos:7:50", data, time.Minute)
	got, err := s.ListAlbumPhotosPage(context.Background(), "admin", 7, 50, "", "")
	if err != nil || got.Total != 3 {
		t.Fatalf("cache hit: %v %+v", err, got)
	}
}

func TestListAlbumPhotosPageMonthBypassesFirstPageCache(t *testing.T) {
	db, mock := newMockGormDB(t)
	c, _ := newTestCache(t)
	s := NewAlbumService(db, c)

	// Populate first-page cache with Total=999; a month jump MUST NOT return it.
	data, _ := json.Marshal(&AlbumPhotoPage{Total: 999})
	c.Redis.Set(context.Background(), "cache:album_photos:7:50", data, time.Minute)

	mock.ExpectQuery(`SELECT count\(\*\) FROM "album_photos"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(10))
	mock.ExpectQuery(`SELECT \* FROM "photos"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "photos"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`SELECT \* FROM "photos"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := s.ListAlbumPhotosPage(context.Background(), "admin", 7, 50, "", "2020-06")
	if err != nil {
		t.Fatalf("month query err: %v", err)
	}
	if got.Total != 2 {
		t.Fatalf("month query returned Total=%d, want 2 (must not serve first-page cache)", got.Total)
	}
	// First-page cache must remain intact (not overwritten by month query).
	var stillCached AlbumPhotoPage
	if !c.GetJSON("cache:album_photos:7:50", &stillCached) || stillCached.Total != 999 {
		t.Fatalf("first-page cache corrupted: %+v", stillCached)
	}
}

func TestListAlbumsBatchesCountsAndFallbackCovers(t *testing.T) {
	db, mock := newMockGormDB(t)
	s := NewAlbumService(db, nil)

	now := time.Now()
	cover1 := int64(101)
	mock.ExpectQuery(`SELECT \* FROM "albums"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "cover_photo_id", "sort_order", "is_public", "created_at", "updated_at"}).
			AddRow(int64(1), "WithCover", "", &cover1, int32(0), true, now, now).
			AddRow(int64(2), "AutoCover", "", nil, int32(1), false, now, now))

	mock.ExpectQuery(`SELECT album_id, COUNT\(\*\) AS cnt FROM album_photos`).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "cnt"}).
			AddRow(int64(1), int64(12)).
			AddRow(int64(2), int64(5)))

	mock.ExpectQuery(`SELECT a\.id AS album_id, c\.photo_id FROM albums a CROSS JOIN LATERAL`).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "photo_id"}).
			AddRow(int64(2), int64(202)))

	items, err := s.listAlbums("")
	if err != nil {
		t.Fatalf("listAlbums: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len = %d, want 2", len(items))
	}
	if items[0].PhotoCount != 12 || items[0].CoverURL != ThumbnailURL(101) {
		t.Fatalf("album 0 = %+v", items[0])
	}
	if items[1].PhotoCount != 5 || items[1].CoverURL != ThumbnailURL(202) {
		t.Fatalf("album 1 = %+v", items[1])
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}
