package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/config"
	"shutterseek/internal/handler"
)

func TestBotRoutesAndAPINoRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	engine := Setup(&handler.Handler{
		BotCfg: config.BotConfig{PublicToken: "pub-tok"},
	}, t.TempDir(), t.TempDir())

	// Unknown /api/* routes must return JSON 404 instead of SPA index.html.
	for _, path := range []string{"/api", "/api/nonexistent", "/api/v1/bot/does-not-exist"} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, w.Code)
		}
		if !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s content-type = %q, want JSON", path, w.Header().Get("Content-Type"))
		}
	}

	// Registered bot routes must enforce BotAuthRequired (401 without token).
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/bot/mcp"},
		{http.MethodPost, "/api/v1/bot/photos/query"},
		{http.MethodGet, "/api/v1/bot/photos/1"},
		{http.MethodGet, "/api/v1/bot/photos/1/original"},
		{http.MethodGet, "/api/v1/bot/photos/1/thumbnail"},
		{http.MethodGet, "/api/v1/bot/albums"},
		{http.MethodGet, "/api/v1/bot/dates"},
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status = %d, want 401", tc.method, tc.path, w.Code)
		}
	}
}
