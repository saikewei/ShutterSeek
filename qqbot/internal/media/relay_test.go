package media

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRelay_StreamConsumeExpireAndBase64(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bot/photos/12/original":
			if r.Header.Get("Authorization") != "Bearer pub-tok" {
				http.Error(w, "bad pub auth", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("PUB-JPEG"))
		case "/api/v1/bot/photos/99/original":
			if r.Header.Get("Authorization") != "Bearer adm-tok" {
				http.Error(w, "bad adm auth", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("ADM-PNG"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	relay := NewRelay(upstream.URL, "pub-tok", "adm-tok", "http://qqbot:8090", 5*time.Second)

	// Public ticket allows defaultTicketUses (2) fetches then disappears.
	urlStr, tok := relay.Mint(12, "public")
	if !strings.HasPrefix(urlStr, "http://qqbot:8090/media/") || tok == "" {
		t.Fatalf("unexpected url=%q tok=%q", urlStr, tok)
	}
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/media/"+tok, nil)
		relay.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "PUB-JPEG" {
			t.Fatalf("fetch %d = (%d, %q, %q)", i, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	wExhaust := httptest.NewRecorder()
	relay.ServeHTTP(wExhaust, httptest.NewRequest(http.MethodGet, "/media/"+tok, nil))
	if wExhaust.Code != http.StatusNotFound {
		t.Fatalf("exhausted token status = %d, want 404", wExhaust.Code)
	}

	// Admin ticket selects adm-tok.
	_, admTok := relay.Mint(99, "admin")
	wAdm := httptest.NewRecorder()
	relay.ServeHTTP(wAdm, httptest.NewRequest(http.MethodGet, "/media/"+admTok, nil))
	if wAdm.Code != http.StatusOK || wAdm.Header().Get("Content-Type") != "image/png" || wAdm.Body.String() != "ADM-PNG" {
		t.Fatalf("admin stream = (%d, %q, %q)", wAdm.Code, wAdm.Header().Get("Content-Type"), wAdm.Body.String())
	}

	// Expired ticket returns 404.
	shortRelay := NewRelay(upstream.URL, "pub-tok", "", "http://qqbot:8090", 10*time.Millisecond)
	_, expTok := shortRelay.Mint(12, "public")
	time.Sleep(25 * time.Millisecond)
	wExp := httptest.NewRecorder()
	shortRelay.ServeHTTP(wExp, httptest.NewRequest(http.MethodGet, "/media/"+expTok, nil))
	if wExp.Code != http.StatusNotFound {
		t.Fatalf("expired token status = %d, want 404", wExp.Code)
	}

	// Unknown ticket returns 404.
	wUnknown := httptest.NewRecorder()
	relay.ServeHTTP(wUnknown, httptest.NewRequest(http.MethodGet, "/media/nope", nil))
	if wUnknown.Code != http.StatusNotFound {
		t.Fatalf("unknown token status = %d, want 404", wUnknown.Code)
	}

	// FetchBase64 returns base64 of original bytes.
	b64, err := relay.FetchBase64(context.Background(), 12, "public")
	if err != nil {
		t.Fatalf("FetchBase64: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || string(raw) != "PUB-JPEG" {
		t.Fatalf("decoded base64 = (%q, %v)", string(raw), err)
	}
}

func TestRelay_FetchThumbnailBase64(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/bot/photos/77/thumbnail" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("format") != "jpeg" || r.URL.Query().Get("max_edge") != "512" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer pub-tok":
			_, _ = w.Write([]byte("PUB-THUMB"))
		case "Bearer adm-tok":
			_, _ = w.Write([]byte("ADM-THUMB"))
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()

	relay := NewRelay(upstream.URL, "pub-tok", "adm-tok", "http://qqbot:8090", 5*time.Second)

	pubB64, err := relay.FetchThumbnailBase64(context.Background(), 77, "public", 0)
	if err != nil {
		t.Fatalf("FetchThumbnailBase64 public: %v", err)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil || string(pubRaw) != "PUB-THUMB" {
		t.Fatalf("public thumb = (%q, %v)", string(pubRaw), err)
	}

	admB64, err := relay.FetchThumbnailBase64(context.Background(), 77, "admin", 512)
	if err != nil {
		t.Fatalf("FetchThumbnailBase64 admin: %v", err)
	}
	admRaw, err := base64.StdEncoding.DecodeString(admB64)
	if err != nil || string(admRaw) != "ADM-THUMB" {
		t.Fatalf("admin thumb = (%q, %v)", string(admRaw), err)
	}
}
