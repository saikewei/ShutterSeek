package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/config"
)

func newBotAuthTestEngine(cfg config.BotConfig) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/v1/bot/ping", BotAuthRequired(cfg), func(c *gin.Context) {
		ctxAuth, ok := BotAuthFromContext(c.Request.Context())
		c.JSON(http.StatusOK, gin.H{
			"role":       c.GetString("role"),
			"bot_scope":  c.GetString("bot_scope"),
			"ctx_ok":     ok,
			"ctx_role":   ctxAuth.Role,
			"ctx_scope":  ctxAuth.Scope,
		})
	})
	return r
}

func TestBotAuthRequired_DisabledReturns404(t *testing.T) {
	r := newBotAuthTestEngine(config.BotConfig{})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/ping", nil)
	req.Header.Set("Authorization", "Bearer anything")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
}

func TestBotAuthRequired_InvalidAndValidTokens(t *testing.T) {
	r := newBotAuthTestEngine(config.BotConfig{
		PublicToken: "pub-tok",
		AdminToken:  "adm-tok",
	})

	cases := []struct {
		name      string
		header    string
		wantCode  int
		wantRole  string
		wantScope string
	}{
		{name: "missing header", header: "", wantCode: http.StatusUnauthorized},
		{name: "non-bearer scheme", header: "Basic pub-tok", wantCode: http.StatusUnauthorized},
		{name: "empty bearer token", header: "Bearer   ", wantCode: http.StatusUnauthorized},
		{name: "wrong token", header: "Bearer wrong", wantCode: http.StatusUnauthorized},
		{name: "public token", header: "Bearer pub-tok", wantCode: http.StatusOK, wantRole: "guest", wantScope: "public"},
		{name: "lowercase bearer scheme", header: "bearer pub-tok", wantCode: http.StatusOK, wantRole: "guest", wantScope: "public"},
		{name: "admin token", header: "Bearer adm-tok", wantCode: http.StatusOK, wantRole: "admin", wantScope: "admin"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/ping", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			r.ServeHTTP(w, req)
			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.wantCode, w.Body.String())
			}
			if tc.wantCode == http.StatusOK {
				body := w.Body.String()
				if body == "" || !containsAll(body, tc.wantRole, tc.wantScope, `"ctx_ok":true`) {
					t.Fatalf("unexpected body: %s", body)
				}
			}
		})
	}
}

func TestBotAuthRequired_EqualTokensDegradeToPublic(t *testing.T) {
	r := newBotAuthTestEngine(config.BotConfig{
		PublicToken: "same-tok",
		AdminToken:  "same-tok",
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bot/ping", nil)
	req.Header.Set("Authorization", "Bearer same-tok")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if !containsAll(w.Body.String(), `"role":"guest"`, `"bot_scope":"public"`) {
		t.Fatalf("expected guest/public downgrade, got %s", w.Body.String())
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
