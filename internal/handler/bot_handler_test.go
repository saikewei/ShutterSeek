package handler

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"shutterseek/internal/config"
	"shutterseek/internal/middleware"
	"shutterseek/internal/service"
)

func newHandlerTestDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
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

func makeHandlerWebP(t *testing.T, w, h int) []byte {
	t.Helper()
	if _, err := exec.LookPath("cwebp"); err != nil {
		t.Skip("cwebp not installed")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 140, B: 220, A: 255})
		}
	}
	dir := t.TempDir()
	jpgPath := filepath.Join(dir, "src.jpg")
	webpPath := filepath.Join(dir, "src.webp")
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
	b, err := os.ReadFile(webpPath)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func setupBotHandlerEngine(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	bot := r.Group("/api/v1/bot")
	bot.Use(middleware.BotAuthRequired(h.BotCfg))
	{
		bot.Any("/mcp", h.BotMCPHandler())
		bot.POST("/photos/query", h.BotQueryPhotos)
		bot.GET("/photos/:id", h.BotGetPhoto)
		bot.GET("/photos/:id/original", h.BotPhotoOriginal)
		bot.GET("/photos/:id/thumbnail", h.BotPhotoThumbnail)
		bot.GET("/albums", h.BotListAlbums)
		bot.GET("/dates", h.BotDates)
	}
	return r
}

func TestBotHandlers_QueryGetAlbumsDatesAndErrors(t *testing.T) {
	gdb, mock := newHandlerTestDB(t)
	searchSvc := service.NewSearchService(gdb, nil, 200)
	albumSvc := service.NewAlbumService(gdb, nil)
	photoSvc := service.NewPhotoService(gdb, nil, albumSvc)
	origDir := t.TempDir()
	origSvc := service.NewOriginalService(origDir, t.TempDir(), t.TempDir())
	thumbDir := t.TempDir()

	botSvc := service.NewBotService(gdb, nil, searchSvc, albumSvc, photoSvc, origSvc, thumbDir)
	h := &Handler{
		BotCfg: config.BotConfig{PublicToken: "pub-tok", AdminToken: "adm-tok"},
		BotSvc: botSvc,
	}
	engine := setupBotHandlerEngine(h)

	// 1) Invalid JSON body -> 400
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/bot/photos/query", strings.NewReader("{bad"))
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", w.Code)
	}

	// 2) Valid query without search term using sort=recent
	taken := time.Date(2020, 7, 1, 18, 0, 0, 0, cstZone)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM photos p WHERE`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT p\.\*, 0::double precision AS score\s+FROM photos p`).
		WithArgs(20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path", "taken_at", "width", "height", "score"}).
			AddRow(int64(101), "2020/07/sea.jpg", taken, 6000, 4000, 0.0))

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/bot/photos/query", strings.NewReader(`{"sort":"recent"}`))
	req.Header.Set("Authorization", "Bearer pub-tok")
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("query status = %d (%s)", w.Code, w.Body.String())
	}
	var qResp service.BotQueryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.Total != 1 || qResp.Items[0].ID != 101 || qResp.Meta.Scope != "public" || qResp.Items[0].OriginalURL != "/api/v1/bot/photos/101/original" {
		t.Fatalf("unexpected query resp: %+v", qResp)
	}
	if strings.Contains(w.Body.String(), `"file_path"`) {
		t.Fatalf("response must not expose file_path: %s", w.Body.String())
	}

	// 3) Invalid photo ID -> 400
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/abc", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status = %d, want 400", w.Code)
	}

	// 4) Dates invalid album_id -> 400
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/dates?album_id=bad", nil)
	req.Header.Set("Authorization", "Bearer adm-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad album_id status = %d, want 400", w.Code)
	}

	// 5) Albums endpoint
	mock.ExpectQuery(`SELECT \* FROM "albums" WHERE is_public = true ORDER BY sort_order, id`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "is_public", "sort_order"}).
			AddRow(int64(503), "HKZX", "public", true, 1))
	mock.ExpectQuery(`SELECT album_id, COUNT\(\*\) AS cnt FROM album_photos`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "cnt"}).AddRow(int64(503), int64(21)))
	mock.ExpectQuery(`CROSS JOIN LATERAL`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "photo_id"}).AddRow(int64(503), int64(101)))
	mock.ExpectQuery(`SELECT ap\.album_id`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "date_min", "date_max"}).
			AddRow(int64(503), "2020-01-01", "2020-12-31"))

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/albums", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"scope":"public"`) {
		t.Fatalf("albums = %d %s", w.Code, w.Body.String())
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestBotHandlers_OriginalAndThumbnailMedia(t *testing.T) {
	gdb, mock := newHandlerTestDB(t)
	albumSvc := service.NewAlbumService(gdb, nil)
	photoSvc := service.NewPhotoService(gdb, nil, albumSvc)
	origDir := t.TempDir()
	origSvc := service.NewOriginalService(origDir, t.TempDir(), t.TempDir())
	thumbDir := t.TempDir()

	// Write one existing original photo and one webp thumbnail
	if err := os.WriteFile(filepath.Join(origDir, "ok.jpg"), []byte("RAWJPEGDATA"), 0644); err != nil {
		t.Fatal(err)
	}
	webpData := makeHandlerWebP(t, 600, 300)
	if err := os.WriteFile(filepath.Join(thumbDir, "7.webp"), webpData, 0644); err != nil {
		t.Fatal(err)
	}

	botSvc := service.NewBotService(gdb, nil, nil, albumSvc, photoSvc, origSvc, thumbDir)
	h := &Handler{
		BotCfg: config.BotConfig{PublicToken: "pub-tok", AdminToken: "adm-tok"},
		BotSvc: botSvc,
	}
	engine := setupBotHandlerEngine(h)

	// Public bitmap allows ID 7 and ID 8
	mock.ExpectQuery(`SELECT DISTINCT ap\.photo_id FROM album_photos ap JOIN albums a ON a\.id = ap\.album_id WHERE a\.is_public = true`).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id"}).AddRow(int64(7)).AddRow(int64(8)))

	// 1) Original streaming success
	mock.ExpectQuery(`SELECT \* FROM "photos" WHERE id = \$1`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path"}).AddRow(int64(7), "ok.jpg"))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/7/original", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "RAWJPEGDATA" {
		t.Fatalf("original ok = (%d, %q, %q)", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}

	// 2) Original missing file on disk must return JSON 404 (not 200 image/jpeg!)
	mock.ExpectQuery(`SELECT \* FROM "photos" WHERE id = \$1`).
		WithArgs(int64(8), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path"}).AddRow(int64(8), "missing.jpg"))

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/8/original", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("missing original = (%d, %q, %s)", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}

	// 3) Thumbnail JPEG transcode + resize
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/7/thumbnail?format=jpeg&max_edge=300", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb jpeg = (%d, %q)", w.Code, w.Header().Get("Content-Type"))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
	if err != nil || cfg.Width != 300 || cfg.Height != 150 {
		t.Fatalf("thumb dims = (%dx%d, err=%v)", cfg.Width, cfg.Height, err)
	}

	// 4) Thumbnail WebP passthrough
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/7/thumbnail?format=webp", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/webp" || !bytes.Equal(w.Body.Bytes(), webpData) {
		t.Fatalf("thumb webp = (%d, %q, len=%d)", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}

	// 5) Private photo forbidden for guest
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/bot/photos/999/thumbnail", nil)
	req.Header.Set("Authorization", "Bearer pub-tok")
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("private thumb = %d, want 403", w.Code)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}
