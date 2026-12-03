package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"shutterseek/internal/config"
	"shutterseek/internal/handler"
	"shutterseek/internal/router"
	"shutterseek/internal/service"
)

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	rt := b.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

func connectTestMCPClient(t *testing.T, endpoint, token string) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-bot", Version: "1.0.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		DisableStandaloneSSE: true,
		HTTPClient: &http.Client{
			Transport: bearerRoundTripper{token: token},
		},
	}
	return client.Connect(context.Background(), transport, nil)
}

func TestBotMCP_AuthAndEndToEndTools(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1) Disabled bot config -> 404
	disabledEngine := router.Setup(&handler.Handler{}, t.TempDir(), t.TempDir())
	disabledSrv := httptest.NewServer(disabledEngine)
	defer disabledSrv.Close()
	resp, err := http.Post(disabledSrv.URL+"/api/v1/bot/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled mcp status = %d, want 404", resp.StatusCode)
	}

	// 2) Enabled router with mock DB
	sqldb, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}

	searchSvc := service.NewSearchService(gdb, nil, 200)
	albumSvc := service.NewAlbumService(gdb, nil)
	photoSvc := service.NewPhotoService(gdb, nil, albumSvc)
	origSvc := service.NewOriginalService(t.TempDir(), t.TempDir(), t.TempDir())
	botSvc := service.NewBotService(gdb, nil, searchSvc, albumSvc, photoSvc, origSvc, t.TempDir())

	engine := router.Setup(&handler.Handler{
		BotCfg: config.BotConfig{PublicToken: "pub-secret", AdminToken: "adm-secret"},
		BotSvc: botSvc,
	}, t.TempDir(), t.TempDir())
	srv := httptest.NewServer(engine)
	defer srv.Close()

	mcpURL := srv.URL + "/api/v1/bot/mcp"

	// Unauthorized request -> 401
	unauthReq, _ := http.NewRequest(http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	unauthReq.Header.Set("Authorization", "Bearer wrong")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", unauthResp.StatusCode)
	}

	// Connect official MCP Go SDK client with public token
	session, err := connectTestMCPClient(t, mcpURL, "pub-secret")
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer session.Close()

	toolsRes, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	seenTools := map[string]bool{}
	for _, tool := range toolsRes.Tools {
		seenTools[tool.Name] = true
	}
	for _, want := range []string{"search_photos", "get_photo", "list_albums", "get_date_distribution"} {
		if !seenTools[want] {
			t.Fatalf("missing MCP tool %q in %+v", want, seenTools)
		}
	}

	// Call list_albums (guest SQL enforced via HTTP Bearer -> Context)
	mock.ExpectQuery(`SELECT \* FROM "albums" WHERE is_public = true ORDER BY sort_order, id`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "is_public", "sort_order"}).
			AddRow(int64(503), "HKZX", "public", true, 1))
	mock.ExpectQuery(`SELECT album_id, COUNT\(\*\) AS cnt FROM album_photos`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "cnt"}).AddRow(int64(503), int64(21058)))
	mock.ExpectQuery(`CROSS JOIN LATERAL`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "photo_id"}).AddRow(int64(503), int64(1)))
	mock.ExpectQuery(`SELECT ap\.album_id`).
		WithArgs(int64(503)).
		WillReturnRows(sqlmock.NewRows([]string{"album_id", "date_min", "date_max"}).
			AddRow(int64(503), "2016-11-07", "2021-06-04"))

	albumsCall, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_albums"})
	if err != nil || albumsCall.IsError {
		t.Fatalf("list_albums call = (%+v, %v)", albumsCall, err)
	}
	albumsJSON, _ := json.Marshal(albumsCall.StructuredContent)
	if !strings.Contains(string(albumsJSON), `"scope":"public"`) || !strings.Contains(string(albumsJSON), `"HKZX"`) {
		t.Fatalf("unexpected list_albums output: %s", string(albumsJSON))
	}

	// Call get_date_distribution
	mock.ExpectQuery(`SELECT to_char`).
		WillReturnRows(sqlmock.NewRows([]string{"date", "count"}).
			AddRow("2020-07-18", int64(5)).
			AddRow("2020-07-01", int64(2)))

	datesCall, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_date_distribution",
		Arguments: map[string]any{"granularity": "month"},
	})
	if err != nil || datesCall.IsError {
		t.Fatalf("get_date_distribution = (%+v, %v)", datesCall, err)
	}

	// Call search_photos with sort=recent -> verify URLs present & NO file_path or base64 blobs
	taken := time.FixedZone("CST", 8*3600)
	takenAt := time.Date(2020, 7, 18, 18, 0, 0, 0, taken)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM photos p WHERE`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT p\.\*, 0::double precision AS score\s+FROM photos p\s+WHERE TRUE AND p\.id IN`).
		WithArgs(5).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path", "taken_at", "width", "height", "score"}).
			AddRow(int64(88), "secret/dir/sunset.jpg", takenAt, 4000, 3000, 0.0))

	searchCall, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "search_photos",
		Arguments: map[string]any{"sort": "recent", "limit": 5},
	})
	if err != nil || searchCall.IsError {
		t.Fatalf("search_photos = (%+v, %v)", searchCall, err)
	}
	searchJSON, _ := json.Marshal(searchCall.StructuredContent)
	if !strings.Contains(string(searchJSON), `"/api/v1/bot/photos/88/original"`) ||
		!strings.Contains(string(searchJSON), `"/api/v1/bot/photos/88/thumbnail"`) {
		t.Fatalf("missing media URLs in search_photos: %s", string(searchJSON))
	}
	if strings.Contains(string(searchJSON), "secret/dir") || strings.Contains(string(searchJSON), `"file_path"`) {
		t.Fatalf("secret file_path leaked in search_photos: %s", string(searchJSON))
	}

	// Call get_photo for public photo 88 (admin session test follows next)
	mock.ExpectQuery(`SELECT DISTINCT ap\.photo_id FROM album_photos ap JOIN albums a ON a\.id = ap\.album_id WHERE a\.is_public = true`).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id"}).AddRow(int64(88)))
	mock.ExpectQuery(`SELECT \* FROM "photos" WHERE id = \$1`).
		WithArgs(int64(88), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_path", "taken_at", "width", "height"}).
			AddRow(int64(88), "secret/dir/sunset.jpg", takenAt, 4000, 3000))
	mock.ExpectQuery(`SELECT ap\.photo_id, a\.id AS album_id, a\.title\s+FROM album_photos ap\s+JOIN albums a ON a\.id = ap\.album_id\s+WHERE ap\.photo_id IN \(\$1\) AND a\.is_public = true`).
		WithArgs(int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"photo_id", "album_id", "title"}).
			AddRow(int64(88), int64(503), "HKZX"))

	getCall, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "get_photo",
		Arguments: map[string]any{"photo_id": 88},
	})
	if err != nil || getCall.IsError {
		t.Fatalf("get_photo = (%+v, %v)", getCall, err)
	}

	// Verify admin token unlocks admin scope cleanly
	admSession, err := connectTestMCPClient(t, mcpURL, "adm-secret")
	if err != nil {
		t.Fatalf("admin mcp connect: %v", err)
	}
	defer admSession.Close()

	mock.ExpectQuery(`SELECT \* FROM "albums" ORDER BY sort_order, id`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "description", "is_public", "sort_order"}))
	admAlbums, err := admSession.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_albums"})
	if err != nil || admAlbums.IsError {
		t.Fatalf("admin list_albums = (%+v, %v)", admAlbums, err)
	}
	admJSON, _ := json.Marshal(admAlbums.StructuredContent)
	if !strings.Contains(string(admJSON), `"scope":"admin"`) {
		t.Fatalf("expected admin scope, got %s", string(admJSON))
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}
