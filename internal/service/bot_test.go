package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func newBotMockDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqldb, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	t.Cleanup(func() { sqldb.Close() })
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm open: %v", err)
	}
	return gdb, mock
}

func newTestWebP(t *testing.T, w, h int) []byte {
	t.Helper()
	if _, err := exec.LookPath("cwebp"); err != nil {
		t.Skip("cwebp not installed in environment")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 220, G: 120, B: 40, A: 255})
		}
	}
	dir := t.TempDir()
	jpgPath := filepath.Join(dir, "in.jpg")
	webpPath := filepath.Join(dir, "out.webp")
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cwebp", "-quiet", "-q", "85", jpgPath, "-o", webpPath).CombinedOutput(); err != nil {
		t.Fatalf("cwebp: %v (%s)", err, string(out))
	}
	data, err := os.ReadFile(webpPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBotService_GuestRejectsPrivateAlbumQuery(t *testing.T) {
	gdb, mock := newBotMockDB(t)
	albumSvc := NewAlbumService(gdb, nil)
	searchSvc := NewSearchService(gdb, nil, 200)
	botSvc := NewBotService(gdb, nil, searchSvc, albumSvc, nil, nil, t.TempDir())

	mock.ExpectQuery(`SELECT "is_public" FROM "albums" WHERE "albums"\."id" = \$1`).
		WithArgs(int64(99), 1).
		WillReturnRows(sqlmock.NewRows([]string{"is_public"}).AddRow(false))

	_, err := botSvc.QueryPhotos(context.Background(), "guest", "public", BotQueryRequest{
		AlbumID: 99,
		Sort:    "recent",
	})
	if !errors.Is(err, ErrBotForbidden) {
		t.Fatalf("err = %v, want ErrBotForbidden", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestBotService_GetPhotoFiltersPrivateAlbumsForGuest(t *testing.T) {
	gdb, mock := newBotMockDB(t)
	photoSvc := NewPhotoService(gdb, nil, nil)
	botSvc := NewBotService(gdb, nil, nil, nil, photoSvc, nil, t.TempDir())
	taken := time.Date(2020, 7, 1, 18, 0, 0, 0, cstZone)

	// 1) public bitmap preload inside PhotoInPublicAlbum
	mock.ExpectQuery(`SELECT DISTINCT ap\.photo_id FROM album_photos ap JOIN albums a ON a\.id = ap\.album_id WHERE a\.is_public = true`).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id"}).AddRow(int64(10)))
	// 2) GetPhoto
	mock.ExpectQuery(`SELECT \* FROM "photos" WHERE id = \$1`).
		WithArgs(int64(10), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "file_path", "taken_at", "width", "height", "focal_length", "aperture", "iso",
		}).AddRow(int64(10), "2020/07/sunset.jpg", taken, 6000, 4000, 35.0, 2.8, 100))
	// 3) photoAlbums MUST include a.is_public = true when role == guest
	mock.ExpectQuery(`SELECT ap\.photo_id, a\.id AS album_id, a\.title\s+FROM album_photos ap\s+JOIN albums a ON a\.id = ap\.album_id\s+WHERE ap\.photo_id IN \(\$1\) AND a\.is_public = true`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id", "album_id", "title"}).
			AddRow(int64(10), int64(503), "HKZX"))

	item, err := botSvc.GetPhoto(context.Background(), "guest", 10)
	if err != nil {
		t.Fatalf("GetPhoto err = %v", err)
	}
	if item.ID != 10 || item.FileName != "sunset.jpg" || item.FocalLength != "35mm" || item.Aperture != "f/2.8" {
		t.Fatalf("unexpected item: %+v", item)
	}
	if item.OriginalURL != "/api/v1/bot/photos/10/original" || item.ThumbnailURL != "/api/v1/bot/photos/10/thumbnail" {
		t.Fatalf("unexpected urls: %+v", item)
	}
	if len(item.Albums) != 1 || item.Albums[0].Title != "HKZX" {
		t.Fatalf("unexpected albums: %+v", item.Albums)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestBotService_ListAlbumsWithDateBoundsAndCache(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	cache := &Cache{Redis: rdb}

	gdb, mock := newBotMockDB(t)
	albumSvc := NewAlbumService(gdb, cache)
	botSvc := NewBotService(gdb, cache, nil, albumSvc, nil, nil, t.TempDir())

	// AlbumSvc.ListAlbums("guest") queries
	mock.ExpectQuery(`SELECT \* FROM "albums" WHERE is_public = true ORDER BY sort_order, id`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "is_public", "sort_order"}).
			AddRow(int64(503), "HKZX", "public", true, 1))
	mock.ExpectQuery(`SELECT album_id, COUNT\(\*\) AS cnt FROM album_photos`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "cnt"}).AddRow(int64(503), int64(21058)))
	mock.ExpectQuery(`CROSS JOIN LATERAL`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "photo_id"}).AddRow(int64(503), int64(100)))
	// BotService.albumDateBounds query
	mock.ExpectQuery(`SELECT ap\.album_id`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "date_min", "date_max"}).
			AddRow(int64(503), "2016-11-07", "2021-06-04"))

	items, err := botSvc.ListAlbums(context.Background(), "guest")
	if err != nil {
		t.Fatalf("ListAlbums err = %v", err)
	}
	if len(items) != 1 || items[0].DateMin != "2016-11-07" || items[0].DateMax != "2021-06-04" || items[0].PhotoCount != 21058 {
		t.Fatalf("unexpected albums: %+v", items)
	}

	// Second call must hit cache:bot_albums:guest: with zero extra SQL queries.
	items2, err := botSvc.ListAlbums(context.Background(), "guest")
	if err != nil || len(items2) != 1 || items2[0].ID != 503 {
		t.Fatalf("cached ListAlbums = (%+v, %v)", items2, err)
	}
	if !mr.Exists("cache:bot_albums:guest:") {
		t.Fatal("expected cache:bot_albums:guest: key in Redis")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestBotService_GetDatesMonthAndDayAggregation(t *testing.T) {
	gdb, mock := newBotMockDB(t)
	photoSvc := NewPhotoService(gdb, nil, nil)
	botSvc := NewBotService(gdb, nil, nil, nil, photoSvc, nil, t.TempDir())

	rows := sqlmock.NewRows([]string{"date", "count"}).
		AddRow("2021-06-04", int64(5)).
		AddRow("2021-06-01", int64(3)).
		AddRow("2020-07-18", int64(12))
	mock.ExpectQuery(`SELECT to_char`).WillReturnRows(rows)

	monthResp, err := botSvc.GetDates(context.Background(), "guest", "public", 0, "")
	if err != nil {
		t.Fatalf("GetDates month err = %v", err)
	}
	if monthResp.Granularity != "month" || monthResp.Total != 20 || monthResp.DateMin != "2020-07-18" || monthResp.DateMax != "2021-06-04" {
		t.Fatalf("unexpected month summary: %+v", monthResp)
	}
	if len(monthResp.Months) != 2 || monthResp.Months[0].Month != "2021-06" || monthResp.Months[0].Count != 8 || monthResp.Months[1].Month != "2020-07" {
		t.Fatalf("unexpected months: %+v", monthResp.Months)
	}

	rowsDay := sqlmock.NewRows([]string{"date", "count"}).AddRow("2021-06-04", int64(5))
	mock.ExpectQuery(`SELECT to_char`).WillReturnRows(rowsDay)
	dayResp, err := botSvc.GetDates(context.Background(), "admin", "admin", 0, "day")
	if err != nil || dayResp.Granularity != "day" || len(dayResp.Days) != 1 {
		t.Fatalf("GetDates day = (%+v, %v)", dayResp, err)
	}

	if _, err := botSvc.GetDates(context.Background(), "admin", "admin", 0, "year"); !errors.Is(err, ErrBotBadRequest) {
		t.Fatalf("invalid granularity err = %v, want ErrBotBadRequest", err)
	}
}

func TestBotService_ReadThumbnailAndPrepareOriginal(t *testing.T) {
	thumbDir := t.TempDir()
	webpData := newTestWebP(t, 800, 400)
	if err := os.WriteFile(filepath.Join(thumbDir, "7.webp"), webpData, 0644); err != nil {
		t.Fatal(err)
	}

	gdb, mock := newBotMockDB(t)
	photoSvc := NewPhotoService(gdb, nil, nil)
	origDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(origDir, "pic.png"), []byte("pngbytes"), 0644); err != nil {
		t.Fatal(err)
	}
	origSvc := NewOriginalService(origDir, t.TempDir(), t.TempDir())
	botSvc := NewBotService(gdb, nil, nil, nil, photoSvc, origSvc, thumbDir)

	// Guest public bitmap says only photo 7 is public.
	mock.ExpectQuery(`SELECT DISTINCT ap\.photo_id FROM album_photos ap JOIN albums a ON a\.id = ap\.album_id WHERE a\.is_public = true`).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id"}).AddRow(int64(7)))

	// 1) WebP passthrough
	raw, ct, err := botSvc.ReadThumbnail(context.Background(), "guest", 7, "webp", 0, 0)
	if err != nil || ct != "image/webp" || !bytes.Equal(raw, webpData) {
		t.Fatalf("webp passthrough = (%dB, %q, %v)", len(raw), ct, err)
	}

	// 2) Transcode + downscale to max_edge=400 JPEG
	jpgBytes, ct, err := botSvc.ReadThumbnail(context.Background(), "guest", 7, "jpeg", 400, 80)
	if err != nil || ct != "image/jpeg" {
		t.Fatalf("jpeg resize err=%v ct=%q", err, ct)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(jpgBytes))
	if err != nil {
		t.Fatalf("decode resized jpeg: %v", err)
	}
	if cfg.Width != 400 || cfg.Height != 200 {
		t.Fatalf("resized dims = %dx%d, want 400x200", cfg.Width, cfg.Height)
	}

	// 3) Invalid params
	if _, _, err := botSvc.ReadThumbnail(context.Background(), "guest", 7, "webp", 400, 0); !errors.Is(err, ErrBotBadRequest) {
		t.Fatalf("webp with max_edge err = %v", err)
	}
	if _, _, err := botSvc.ReadThumbnail(context.Background(), "guest", 7, "gif", 0, 0); !errors.Is(err, ErrBotBadRequest) {
		t.Fatalf("invalid format err = %v", err)
	}
	// 4) Non-public photo rejected for guest (served from warm bitmap)
	if _, _, err := botSvc.ReadThumbnail(context.Background(), "guest", 999, "jpeg", 0, 0); !errors.Is(err, ErrBotForbidden) {
		t.Fatalf("private thumb err = %v, want ErrBotForbidden", err)
	}

	// 5) PrepareOriginal & StreamOriginal
	mock.ExpectQuery(`SELECT \* FROM "photos" WHERE id = \$1`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path"}).AddRow(int64(7), "pic.png"))
	fp, origCT, err := botSvc.PrepareOriginal(context.Background(), "guest", 7)
	if err != nil || origCT != "image/png" || fp != "pic.png" {
		t.Fatalf("PrepareOriginal = (%q, %q, %v)", fp, origCT, err)
	}
	var out bytes.Buffer
	if err := botSvc.StreamOriginal(context.Background(), fp, &out); err != nil || out.String() != "pngbytes" {
		t.Fatalf("StreamOriginal = (%q, %v)", out.String(), err)
	}
}
