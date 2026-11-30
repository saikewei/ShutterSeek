package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func openAIEmbedJSON(t *testing.T, w http.ResponseWriter, vec []float32) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	parts := make([]string, len(vec))
	for i, f := range vec {
		parts[i] = fmt.Sprintf("%g", f)
	}
	fmt.Fprintf(w, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[%s]}],"model":"BAAI/bge-m3"}`, strings.Join(parts, ","))
}

func TestOpenAIEmbedderSuccessAndNormalize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("Authorization = %q", got)
		}
		var req openAIEmbedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Model != "BAAI/bge-m3" || req.Input != "海边日落" {
			t.Errorf("unexpected body: %+v", req)
		}
		// Return an unnormalized 1024-dim vector to confirm L2 normalization.
		raw := make([]float32, 1024)
		for i := range raw {
			raw[i] = 2.0
		}
		openAIEmbedJSON(t, w, raw)
	}))
	defer srv.Close()

	emb := NewOpenAIEmbedder(srv.URL, "sk-test", "BAAI/bge-m3", time.Second)
	vec, err := emb.Embed(context.Background(), "海边日落")
	if err != nil {
		t.Fatal(err)
	}
	if len(vec) != 1024 {
		t.Fatalf("len = %d, want 1024", len(vec))
	}
	var sumSq float64
	for _, f := range vec {
		sumSq += float64(f) * float64(f)
	}
	if math.Abs(math.Sqrt(sumSq)-1.0) > 1e-4 {
		t.Fatalf("norm = %f, want 1.0", math.Sqrt(sumSq))
	}
}

func TestOpenAIEmbedderErrorMapping(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":"bad key"}`, ErrEmbedInvalid},
		{"rate_limited", http.StatusTooManyRequests, `{"error":"429"}`, ErrEmbedUnavailable},
		{"server_error", http.StatusBadGateway, `bad gateway`, ErrEmbedUnavailable},
		{"wrong_dim", http.StatusOK, `{"data":[{"embedding":[0.1,0.2]}]}`, ErrEmbedInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			emb := NewOpenAIEmbedder(srv.URL, "sk-secret-key", "BAAI/bge-m3", time.Second)
			_, err := emb.Embed(context.Background(), "test")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "sk-secret-key") {
				t.Fatalf("API key leaked into error: %v", err)
			}
		})
	}
}

func TestOpenAIEmbedderPing(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"head_not_found_still_reachable", http.StatusNotFound, false},
		{"head_method_not_allowed_reachable", http.StatusMethodNotAllowed, false},
		{"unauthorized", http.StatusUnauthorized, true},
		{"server_error", http.StatusBadGateway, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead {
					t.Errorf("method = %s, want HEAD", r.Method)
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			err := NewOpenAIEmbedder(srv.URL, "sk-test", "BAAI/bge-m3", time.Second).Ping(context.Background())
			if tc.wantErr && err == nil {
				t.Fatalf("status %d expected error", tc.status)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("status %d unexpected error: %v", tc.status, err)
			}
		})
	}
}

func TestFallbackEmbedderBehavior(t *testing.T) {
	primaryVec := vec1024()
	secondaryVec := make([]float32, 1024)
	secondaryVec[0] = 1.0

	t.Run("primary_succeeds", func(t *testing.T) {
		p := &stubEmbedder{vec: primaryVec}
		s := &stubEmbedder{vec: secondaryVec}
		fb := NewFallbackEmbedder(p, s)
		got, err := fb.Embed(context.Background(), "sea")
		if err != nil {
			t.Fatal(err)
		}
		if p.calls != 1 || s.calls != 0 || got[0] != primaryVec[0] {
			t.Fatalf("p=%d s=%d got[0]=%f", p.calls, s.calls, got[0])
		}
	})

	t.Run("falls_back_on_primary_error", func(t *testing.T) {
		p := &stubEmbedder{err: ErrEmbedUnavailable}
		s := &stubEmbedder{vec: secondaryVec}
		fb := NewFallbackEmbedder(p, s)
		got, err := fb.Embed(context.Background(), "sea")
		if err != nil {
			t.Fatal(err)
		}
		if p.calls != 1 || s.calls != 1 || got[0] != 1.0 {
			t.Fatalf("p=%d s=%d got[0]=%f", p.calls, s.calls, got[0])
		}
	})

	t.Run("ping_healthy_if_either_ok", func(t *testing.T) {
		fb := NewFallbackEmbedder(failingPinger{}, workingPinger{})
		if err := fb.Ping(context.Background()); err != nil {
			t.Fatalf("expected healthy fallback ping, got %v", err)
		}
		fbBad := NewFallbackEmbedder(failingPinger{}, failingPinger{})
		if err := fbBad.Ping(context.Background()); err == nil {
			t.Fatal("expected error when both pingers fail")
		}
	})
}

func TestQueryCacheKeyNormalization(t *testing.T) {
	if queryCacheKey("海边日落") != queryCacheKey("  海边日落 \t ") {
		t.Fatal("trimmed single-word query must share cache key")
	}
	if queryCacheKey("海边   日落") != queryCacheKey("海边 日落") {
		t.Fatal("extra whitespace must normalize to the same cache key")
	}
}
