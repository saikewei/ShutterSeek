package onebot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"shutterseek-qqbot/internal/agent"
	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/media"
	"shutterseek-qqbot/internal/state"
)

type stubAgent struct {
	lastReq agent.ChatRequest
	resp    agent.ChatResponse
	chatFn  func(context.Context, agent.ChatRequest) (agent.ChatResponse, error)
}

func (s *stubAgent) Chat(ctx context.Context, req agent.ChatRequest) (agent.ChatResponse, error) {
	s.lastReq = req
	if s.chatFn != nil {
		return s.chatFn(ctx, req)
	}
	return s.resp, nil
}

func TestExtractPrompt(t *testing.T) {
	evt := Event{
		SelfID:  999,
		Message: json.RawMessage(`[{"type":"at","data":{"qq":"999"}},{"type":"text","data":{"text":"  找海边日落 "}}]`),
	}
	txt, mentioned := ExtractPrompt(evt)
	if !mentioned || txt != "找海边日落" {
		t.Fatalf("ExtractPrompt array = (%q, %v)", txt, mentioned)
	}

	evtCQ := Event{
		SelfID:     999,
		RawMessage: "[CQ:at,qq=999] 看看 2020 年",
	}
	txt2, m2 := ExtractPrompt(evtCQ)
	if !m2 || txt2 != "看看 2020 年" {
		t.Fatalf("ExtractPrompt CQ = (%q, %v)", txt2, m2)
	}
}

func TestOneBotServer_GroupPublicAndOwnerDMAdminAndForward(t *testing.T) {
	cfg := &config.Config{
		PublicToken:       "pub-tok",
		AdminToken:        "adm-tok",
		OneBotToken:       "ob-secret",
		AllowedGroups:     map[int64]bool{111: true},
		OwnerIDs:          map[int64]bool{777: true},
		MaxPhotosPerReply: 6,
		ForwardThreshold:  5,
		RateLimitPerMin:   10,
		MediaMode:         "url",
		MediaBaseURL:      "http://qqbot:8090",
		MediaTTL:          60 * time.Second,
	}
	st := state.NewStore(nil)
	relay := media.NewRelay("http://127.0.0.1:8080", "pub-tok", "adm-tok", cfg.MediaBaseURL, cfg.MediaTTL)
	ag := &stubAgent{resp: agent.ChatResponse{
		Reply:    "挑了5张日落~",
		PhotoIDs: []int64{10, 20, 30, 40, 50},
	}}

	ob := NewServer(cfg, ag, st, relay)
	mux := http.NewServeMux()
	mux.HandleFunc("/onebot/v11/ws", ob.ServeWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/onebot/v11/ws?access_token=ob-secret"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close()

	var wsMu sync.Mutex
	writeWS := func(v any) error {
		wsMu.Lock()
		defer wsMu.Unlock()
		return ws.WriteJSON(v)
	}

	// Helper to collect outgoing action calls from qqbot
	actions := make(chan actionRequest, 8)
	go func() {
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var req actionRequest
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			_ = writeWS(map[string]any{
				"echo":    req.Echo,
				"status":  "ok",
				"retcode": 0,
			})
			actions <- req
		}
	}()

	// 1) Owner speaking in an allowed group MUST stay ScopePublic and use merged forward (>=5 photos).
	err = writeWS(Event{
		PostType:    "message",
		MessageType: "group",
		SelfID:      999,
		GroupID:     111,
		UserID:      777, // owner in group!
		Message:     json.RawMessage(`[{"type":"at","data":{"qq":"999"}},{"type":"text","data":{"text":" 海边日落"}}]`),
	})
	if err != nil {
		t.Fatal(err)
	}

	act1 := <-actions
	act2 := <-actions
	if act1.Action != "send_group_msg" || act2.Action != "send_group_forward_msg" {
		t.Fatalf("unexpected group actions: %s, %s", act1.Action, act2.Action)
	}
	if ag.lastReq.Scope != mcpbridge.ScopePublic {
		t.Fatalf("group scope = %q, want public even for owner", ag.lastReq.Scope)
	}

	// 2) Owner DM MUST unlock ScopeAdmin and send <=4 photos directly without merged forward.
	ag.resp = agent.ChatResponse{Reply: "私密照片4张", PhotoIDs: []int64{40, 41, 42, 43}}
	err = writeWS(Event{
		PostType:    "message",
		MessageType: "private",
		SelfID:      999,
		UserID:      777,
		RawMessage:  "看看私密照片",
	})
	if err != nil {
		t.Fatal(err)
	}
	actDM := <-actions
	if actDM.Action != "send_private_msg" {
		t.Fatalf("dm action = %s, want send_private_msg", actDM.Action)
	}
	if ag.lastReq.Scope != mcpbridge.ScopeAdmin {
		t.Fatalf("owner dm scope = %q, want admin", ag.lastReq.Scope)
	}
}

func TestOneBotServer_SlowAndFastProgressNotices(t *testing.T) {
	cfg := &config.Config{
		PublicToken:       "pub-tok",
		AdminToken:        "adm-tok",
		OneBotToken:       "ob-secret",
		OwnerIDs:          map[int64]bool{777: true},
		MaxPhotosPerReply: 6,
		ForwardThreshold:  5,
		ProgressDelay:     35 * time.Millisecond,
		RateLimitPerMin:   10,
		MediaMode:         "url",
		MediaBaseURL:      "http://qqbot:8090",
		MediaTTL:          60 * time.Second,
	}
	st := state.NewStore(nil)
	relay := media.NewRelay("http://127.0.0.1:8080", "pub-tok", "adm-tok", cfg.MediaBaseURL, cfg.MediaTTL)
	ag := &stubAgent{}
	ob := NewServer(cfg, ag, st, relay)
	ob.progressRepeat = 500 * time.Millisecond

	mux := http.NewServeMux()
	mux.HandleFunc("/onebot/v11/ws", ob.ServeWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/onebot/v11/ws?access_token=ob-secret"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer ws.Close()

	var wsMu sync.Mutex
	writeWS := func(v any) error {
		wsMu.Lock()
		defer wsMu.Unlock()
		return ws.WriteJSON(v)
	}

	actions := make(chan actionRequest, 8)
	go func() {
		for {
			_, raw, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var req actionRequest
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			_ = writeWS(map[string]any{
				"echo":    req.Echo,
				"status":  "ok",
				"retcode": 0,
			})
			actions <- req
		}
	}()

	// Slow turn (> ProgressDelay) emits a progress hint before final photo reply.
	ag.chatFn = func(_ context.Context, req agent.ChatRequest) (agent.ChatResponse, error) {
		if req.OnProgress != nil {
			req.OnProgress("照片姬正在用识图功能逐张核对候选照片，请稍等一下～")
		}
		time.Sleep(100 * time.Millisecond)
		return agent.ChatResponse{Reply: "选好啦", PhotoIDs: []int64{1}}, nil
	}
	if err := writeWS(Event{
		PostType:    "message",
		MessageType: "private",
		SelfID:      999,
		UserID:      777,
		RawMessage:  "慢一点的找图",
	}); err != nil {
		t.Fatal(err)
	}
	first := <-actions
	second := <-actions
	rawFirst, _ := json.Marshal(first.Params)
	rawSecond, _ := json.Marshal(second.Params)
	if !strings.Contains(string(rawFirst), "照片姬正在用识图功能") {
		t.Fatalf("expected progress message first, got: %s", string(rawFirst))
	}
	if !strings.Contains(string(rawSecond), "选好啦") {
		t.Fatalf("expected final reply second, got: %s", string(rawSecond))
	}

	// Fast turn (< ProgressDelay) emits zero progress hints.
	ag.chatFn = func(_ context.Context, _ agent.ChatRequest) (agent.ChatResponse, error) {
		return agent.ChatResponse{Reply: "秒回结果", PhotoIDs: []int64{2}}, nil
	}
	if err := writeWS(Event{
		PostType:    "message",
		MessageType: "private",
		SelfID:      999,
		UserID:      777,
		RawMessage:  "快一点的找图",
	}); err != nil {
		t.Fatal(err)
	}
	fastAct := <-actions
	rawFast, _ := json.Marshal(fastAct.Params)
	if !strings.Contains(string(rawFast), "秒回结果") {
		t.Fatalf("expected direct final reply without progress notice, got: %s", string(rawFast))
	}
}
