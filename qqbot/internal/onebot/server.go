package onebot

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"shutterseek-qqbot/internal/agent"
	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/media"
	"shutterseek-qqbot/internal/prompts"
	"shutterseek-qqbot/internal/state"
)

const (
	defaultActionTimeout  = 20 * time.Second
	defaultProgressRepeat = 15 * time.Second
	maxConcurrentTurns    = 4
)

// AgentRunner abstracts PhotoAgent for decoupled OneBot server testing.
type AgentRunner interface {
	Chat(ctx context.Context, req agent.ChatRequest) (agent.ChatResponse, error)
}

type actionRequest struct {
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
	Echo   string         `json:"echo"`
}

// Server terminates OneBot v11 Reverse WebSocket connections and handles group/DM chats.
type Server struct {
	cfg            *config.Config
	agent          AgentRunner
	store          *state.Store
	relay          *media.Relay
	prompts        *prompts.Loader
	upgrader       websocket.Upgrader
	sem            chan struct{}
	echoSeq        atomic.Uint64
	progressDelay  time.Duration
	progressRepeat time.Duration

	connMu  sync.Mutex
	conn    *websocket.Conn
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan Event
}

// NewServer constructs an OneBot v11 Reverse WebSocket server.
func NewServer(cfg *config.Config, ag AgentRunner, store *state.Store, relay *media.Relay) *Server {
	return &Server{
		cfg:   cfg,
		agent: ag,
		store: store,
		relay: relay,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(*http.Request) bool { return true },
		},
		sem:            make(chan struct{}, maxConcurrentTurns),
		pending:        make(map[string]chan Event),
		progressDelay:  cfg.ProgressDelay,
		progressRepeat: defaultProgressRepeat,
	}
}

// SetPrompts attaches a hot-reloading prompts loader for customizable QQ copy.
func (s *Server) SetPrompts(loader *prompts.Loader) {
	s.prompts = loader
}

func (s *Server) currentPrompts() prompts.Config {
	if s.prompts != nil {
		return s.prompts.Current()
	}
	return prompts.DefaultConfig()
}

// ServeWS authenticates and upgrades incoming OneBot v11 Reverse WebSocket connections.
func (s *Server) ServeWS(w http.ResponseWriter, r *http.Request) {
	if s.cfg.OneBotToken == "" {
		http.NotFound(w, r)
		return
	}
	if !s.authorizeWS(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("onebot ws upgrade: %v", err)
		return
	}

	s.setConn(ws)
	log.Printf("✓ OneBot client connected from %s", r.RemoteAddr)
	defer func() {
		s.clearConn(ws)
		_ = ws.Close()
		log.Printf("⚠ OneBot client disconnected")
	}()

	for {
		_, payload, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var evt Event
		if err := json.Unmarshal(payload, &evt); err != nil {
			continue
		}
		if evt.Echo != "" {
			s.resolveEcho(evt)
			continue
		}
		if evt.PostType == "message" {
			go s.handleEventBounded(evt)
		}
	}
}

func (s *Server) authorizeWS(r *http.Request) bool {
	tok := ""
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > len("Bearer ") && strings.EqualFold(auth[:7], "Bearer ") {
		tok = strings.TrimSpace(auth[7:])
	}
	if tok == "" {
		tok = strings.TrimSpace(r.URL.Query().Get("access_token"))
	}
	if tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.OneBotToken)) == 1
}

func (s *Server) setConn(ws *websocket.Conn) {
	s.connMu.Lock()
	old := s.conn
	s.conn = ws
	s.connMu.Unlock()
	if old != nil && old != ws {
		_ = old.Close()
	}
}

func (s *Server) clearConn(ws *websocket.Conn) {
	s.connMu.Lock()
	if s.conn == ws {
		s.conn = nil
	}
	s.connMu.Unlock()
}

func (s *Server) resolveEcho(evt Event) {
	s.pendingMu.Lock()
	ch := s.pending[evt.Echo]
	if ch != nil {
		delete(s.pending, evt.Echo)
	}
	s.pendingMu.Unlock()
	if ch != nil {
		ch <- evt
	}
}

func (s *Server) handleEventBounded(evt Event) {
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	s.handleMessage(context.Background(), evt)
}

func (s *Server) handleMessage(ctx context.Context, evt Event) {
	text, mentioned := ExtractPrompt(evt)

	var (
		scope   = mcpbridge.ScopePublic
		convKey string
		bucket  string
		isGroup bool
	)

	switch evt.MessageType {
	case "group":
		if !s.cfg.AllowedGroups[evt.GroupID] {
			return
		}
		triggered := mentioned
		if !triggered && s.cfg.TriggerPrefix != "" && strings.HasPrefix(text, s.cfg.TriggerPrefix) {
			triggered = true
			text = strings.TrimSpace(strings.TrimPrefix(text, s.cfg.TriggerPrefix))
		}
		if !triggered {
			return
		}
		isGroup = true
		// Group chats always stay strictly public regardless of sender identity.
		scope = mcpbridge.ScopePublic
		convKey = fmt.Sprintf("group:%d", evt.GroupID)
		bucket = convKey

	case "private":
		if s.cfg.OwnerIDs[evt.UserID] {
			if s.cfg.AdminToken != "" {
				scope = mcpbridge.ScopeAdmin
			} else {
				scope = mcpbridge.ScopePublic
			}
		} else if s.cfg.AllowPublicDM {
			scope = mcpbridge.ScopePublic
		} else {
			return
		}
		convKey = fmt.Sprintf("dm:%d", evt.UserID)
		bucket = convKey

	default:
		return
	}

	p := s.currentPrompts()
	if text == "" {
		if isGroup {
			_ = s.sendText(ctx, evt, prompts.RenderBotTemplate(p.Messages.EmptyGroupPing, p.BotName, ""))
		}
		return
	}

	switch strings.ToLower(strings.TrimSpace(text)) {
	case "/help", "help", "帮助":
		_ = s.sendText(ctx, evt, helpText(p, scope))
		return
	case "/clear", "清空记忆", "重置":
		if s.store != nil {
			s.store.Clear(ctx, convKey)
		}
		_ = s.sendText(ctx, evt, prompts.RenderBotTemplate(p.Messages.Cleared, p.BotName, ""))
		return
	}

	if s.store != nil && !s.store.AllowRate(ctx, bucket, s.cfg.RateLimitPerMin) {
		_ = s.sendText(ctx, evt, prompts.RenderBotTemplate(p.Messages.RateLimited, p.BotName, ""))
		return
	}

	var hist []state.Turn
	var seen []int64
	if s.store != nil {
		hist = s.store.History(ctx, convKey)
		seen = s.store.SeenPhotoIDs(ctx, convKey)
	}

	onProgress, stopProgress := s.startProgressNotifier(ctx, evt)
	resp, err := s.agent.Chat(ctx, agent.ChatRequest{
		ConvKey:      convKey,
		Scope:        scope,
		UserMessage:  text,
		History:      hist,
		SeenPhotoIDs: seen,
		OnProgress:   onProgress,
	})
	stopProgress()
	if err != nil {
		log.Printf("onebot agent chat failed (conv=%s): %v", convKey, err)
		_ = s.sendText(ctx, evt, prompts.RenderBotTemplate(p.Messages.ChatError, p.BotName, ""))
		return
	}

	if s.store != nil {
		if !resp.SkipHistory {
			s.store.AppendHistoryWithPhotos(ctx, convKey, text, resp.Reply, len(resp.PhotoIDs))
		}
		s.store.RecordSeenPhotos(ctx, convKey, resp.PhotoIDs)
	}

	if err := s.deliverResponse(ctx, evt, scope, resp); err != nil {
		log.Printf("onebot deliver failed (conv=%s): %v", convKey, err)
	}
}

func helpText(p prompts.Config, scope string) string {
	scopeLabel := "公开相册"
	if scope == mcpbridge.ScopeAdmin {
		scopeLabel = "主人全库"
	}
	return prompts.RenderBotTemplate(p.Messages.HelpTemplate, p.BotName, scopeLabel)
}

func (s *Server) startProgressNotifier(ctx context.Context, evt Event) (func(string), func()) {
	if s.progressDelay <= 0 {
		return nil, func() {}
	}

	progCfg := s.currentPrompts().Progress
	const maxMsgs = 2
	var (
		mu       sync.Mutex
		stage    = progCfg.Initial
		lastSent string
		sent     int
		done     bool
	)

	stopCh := make(chan struct{})
	finished := make(chan struct{})

	onProgress := func(next string) {
		next = strings.TrimSpace(next)
		if next == "" {
			return
		}
		mu.Lock()
		if !done {
			stage = next
		}
		mu.Unlock()
	}

	trySend := func(fallback string) bool {
		mu.Lock()
		if done || sent >= maxMsgs {
			mu.Unlock()
			return false
		}
		msg := stage
		if msg == "" || msg == lastSent {
			if fallback == "" || fallback == lastSent {
				mu.Unlock()
				return false
			}
			msg = fallback
		}
		lastSent = msg
		sent++
		mu.Unlock()

		select {
		case <-stopCh:
			return false
		case <-ctx.Done():
			return false
		default:
		}
		_ = s.sendText(ctx, evt, msg)
		return true
	}

	go func() {
		defer close(finished)

		delayTimer := time.NewTimer(s.progressDelay)
		defer delayTimer.Stop()

		select {
		case <-stopCh:
			return
		case <-ctx.Done():
			return
		case <-delayTimer.C:
		}

		trySend("")

		repeat := s.progressRepeat
		if repeat <= 0 {
			repeat = defaultProgressRepeat
		}
		repeatTimer := time.NewTimer(repeat)
		defer repeatTimer.Stop()

		select {
		case <-stopCh:
			return
		case <-ctx.Done():
			return
		case <-repeatTimer.C:
			trySend(progCfg.StillWorking)
		}
	}()

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			mu.Lock()
			done = true
			mu.Unlock()
			close(stopCh)
			<-finished
		})
	}
	return onProgress, stop
}

func (s *Server) deliverResponse(ctx context.Context, evt Event, scope string, resp agent.ChatResponse) error {
	if len(resp.PhotoIDs) == 0 {
		if resp.Reply == "" {
			return nil
		}
		return s.sendText(ctx, evt, resp.Reply)
	}

	imageSegs := s.buildImageSegments(ctx, resp.PhotoIDs, scope)
	if len(imageSegs) == 0 {
		msg := resp.Reply
		if msg == "" {
			msg = "照片原图加载失败，请稍后重试。"
		}
		return s.sendText(ctx, evt, msg)
	}

	if len(imageSegs) >= s.cfg.ForwardThreshold {
		if resp.Reply != "" {
			_ = s.sendText(ctx, evt, resp.Reply)
		}
		if err := s.sendForward(ctx, evt, imageSegs); err == nil {
			return nil
		}
		// Fallback to direct messages if the client rejects merged forward.
	}

	segs := make([]Segment, 0, len(imageSegs)+1)
	if resp.Reply != "" {
		segs = append(segs, TextSegment(resp.Reply+"\n"))
	}
	segs = append(segs, imageSegs...)
	return s.sendSegments(ctx, evt, segs)
}

func (s *Server) buildImageSegments(ctx context.Context, photoIDs []int64, scope string) []Segment {
	segs := make([]Segment, 0, len(photoIDs))
	for _, id := range photoIDs {
		if s.cfg.MediaMode == "base64" {
			b64, err := s.relay.FetchBase64(ctx, id, scope)
			if err != nil {
				log.Printf("fetch base64 photo=%d: %v", id, err)
				continue
			}
			segs = append(segs, ImageSegment("base64://"+b64))
			continue
		}
		urlStr, _ := s.relay.Mint(id, scope)
		if urlStr != "" {
			segs = append(segs, ImageSegment(urlStr))
		}
	}
	return segs
}

func (s *Server) sendText(ctx context.Context, evt Event, text string) error {
	return s.sendSegments(ctx, evt, []Segment{TextSegment(text)})
}

func (s *Server) sendSegments(ctx context.Context, evt Event, segs []Segment) error {
	if evt.MessageType == "group" {
		return s.callAction(ctx, "send_group_msg", map[string]any{
			"group_id": evt.GroupID,
			"message":  segs,
		})
	}
	return s.callAction(ctx, "send_private_msg", map[string]any{
		"user_id": evt.UserID,
		"message": segs,
	})
}

func (s *Server) sendForward(ctx context.Context, evt Event, imageSegs []Segment) error {
	uin := strconv.FormatInt(evt.SelfID, 10)
	if evt.SelfID <= 0 {
		uin = "10000"
	}
	botName := s.currentPrompts().BotName
	nodes := make([]Segment, len(imageSegs))
	for i, img := range imageSegs {
		nodes[i] = ForwardNode(uin, botName, []Segment{img})
	}
	if evt.MessageType == "group" {
		return s.callAction(ctx, "send_group_forward_msg", map[string]any{
			"group_id": evt.GroupID,
			"messages": nodes,
		})
	}
	return s.callAction(ctx, "send_private_forward_msg", map[string]any{
		"user_id":  evt.UserID,
		"messages": nodes,
	})
}

func (s *Server) callAction(ctx context.Context, action string, params map[string]any) error {
	s.connMu.Lock()
	ws := s.conn
	s.connMu.Unlock()
	if ws == nil {
		return fmt.Errorf("no active OneBot WebSocket connection")
	}

	echo := fmt.Sprintf("ss-%d", s.echoSeq.Add(1))
	ch := make(chan Event, 1)
	s.pendingMu.Lock()
	s.pending[echo] = ch
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, echo)
		s.pendingMu.Unlock()
	}()

	req := actionRequest{
		Action: action,
		Params: params,
		Echo:   echo,
	}

	s.writeMu.Lock()
	err := ws.WriteJSON(req)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}

	timer := time.NewTimer(defaultActionTimeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.RetCode != 0 && strings.ToLower(resp.Status) == "failed" {
			return fmt.Errorf("onebot action %s failed (retcode=%d)", action, resp.RetCode)
		}
		return nil
	case <-timer.C:
		return fmt.Errorf("onebot action %s timed out", action)
	case <-ctx.Done():
		return ctx.Err()
	}
}
