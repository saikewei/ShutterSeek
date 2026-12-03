package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"shutterseek-qqbot/internal/agent"
	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/media"
	"shutterseek-qqbot/internal/onebot"
	"shutterseek-qqbot/internal/state"
)

type fakeRunner struct {
	lastReq agent.ChatRequest
}

func (f *fakeRunner) Chat(_ context.Context, req agent.ChatRequest) (agent.ChatResponse, error) {
	f.lastReq = req
	return agent.ChatResponse{
		Reply:    "这是测试回复",
		PhotoIDs: []int64{42},
	}, nil
}

func TestHTTPMux_HealthAndDebugChat(t *testing.T) {
	cfg := &config.Config{
		PublicToken:  "pub-tok",
		AdminToken:   "",
		DebugToken:   "dbg-secret",
		MediaMode:    "url",
		MediaBaseURL: "http://qqbot:8090",
		MediaTTL:     60 * time.Second,
	}
	st := state.NewStore(nil)
	relay := media.NewRelay("http://127.0.0.1:8080", "pub-tok", "", cfg.MediaBaseURL, cfg.MediaTTL)
	runner := &fakeRunner{}
	ob := onebot.NewServer(cfg, runner, st, relay)
	mux := NewMux(cfg, runner, st, relay, ob)

	// Healthz
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("healthz = %d", w.Code)
	}

	// Debug endpoint rejects bad token
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/debug/chat", strings.NewReader(`{"message":"hi"}`))
	reqBad.Header.Set("Authorization", "Bearer nope")
	mux.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusUnauthorized {
		t.Fatalf("bad token = %d, want 401", wBad.Code)
	}

	// Valid request with scope=admin degrades to public when AdminToken is unset
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/debug/chat", strings.NewReader(`{"conv_key":"dbg:1","scope":"admin","message":"日落"}`))
	reqOK.Header.Set("Authorization", "Bearer dbg-secret")
	mux.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("debug chat = %d (%s)", wOK.Code, wOK.Body.String())
	}
	var resp debugChatResponse
	if err := json.Unmarshal(wOK.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Scope != "public" || len(resp.PhotoIDs) != 1 || len(resp.MediaURLs) != 1 {
		t.Fatalf("unexpected debug resp: %+v", resp)
	}
}
