package server

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"shutterseek-qqbot/internal/agent"
	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/media"
	"shutterseek-qqbot/internal/onebot"
	"shutterseek-qqbot/internal/state"
)

type debugChatRequest struct {
	ConvKey string `json:"conv_key"`
	Scope   string `json:"scope"`
	Message string `json:"message"`
	Clear   bool   `json:"clear"`
}

type debugChatResponse struct {
	Reply     string   `json:"reply"`
	PhotoIDs  []int64  `json:"photo_ids,omitempty"`
	MediaURLs []string `json:"media_urls,omitempty"`
	Scope     string   `json:"scope"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

// NewMux builds the HTTP handler exposing healthz, OneBot WS, media relay, and debug chat.
func NewMux(
	cfg *config.Config,
	ag onebot.AgentRunner,
	store *state.Store,
	relay *media.Relay,
	ob *onebot.Server,
) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("/onebot/v11/ws", ob.ServeWS)
	mux.Handle("/media/", relay)

	mux.HandleFunc("/debug/chat", func(w http.ResponseWriter, r *http.Request) {
		if cfg.DebugToken == "" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "debug endpoint disabled"})
			return
		}
		if !validBearer(r, cfg.DebugToken) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}

		var req debugChatRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		convKey := strings.TrimSpace(req.ConvKey)
		if convKey == "" {
			convKey = "debug:default"
		}
		if req.Clear {
			if store != nil {
				store.Clear(r.Context(), convKey)
			}
			writeJSON(w, http.StatusOK, map[string]any{"cleared": true, "conv_key": convKey})
			return
		}

		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "message is required"})
			return
		}

		scope := mcpbridge.ScopePublic
		if strings.EqualFold(strings.TrimSpace(req.Scope), mcpbridge.ScopeAdmin) && cfg.AdminToken != "" {
			scope = mcpbridge.ScopeAdmin
		}

		var hist []state.Turn
		var seen []int64
		if store != nil {
			hist = store.History(r.Context(), convKey)
			seen = store.SeenPhotoIDs(r.Context(), convKey)
		}

		started := time.Now()
		resp, err := ag.Chat(r.Context(), agent.ChatRequest{
			ConvKey:      convKey,
			Scope:        scope,
			UserMessage:  msg,
			History:      hist,
			SeenPhotoIDs: seen,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		if store != nil {
			if !resp.SkipHistory {
				store.AppendHistoryWithPhotos(r.Context(), convKey, msg, resp.Reply, len(resp.PhotoIDs))
			}
			store.RecordSeenPhotos(r.Context(), convKey, resp.PhotoIDs)
		}

		urls := make([]string, 0, len(resp.PhotoIDs))
		for _, id := range resp.PhotoIDs {
			u, _ := relay.Mint(id, scope)
			if u != "" {
				urls = append(urls, u)
			}
		}

		writeJSON(w, http.StatusOK, debugChatResponse{
			Reply:     resp.Reply,
			PhotoIDs:  resp.PhotoIDs,
			MediaURLs: urls,
			Scope:     scope,
			ElapsedMS: time.Since(started).Milliseconds(),
		})
	})

	return mux
}

func validBearer(r *http.Request, expected string) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) <= len("Bearer ") || !strings.EqualFold(auth[:7], "Bearer ") {
		return false
	}
	got := strings.TrimSpace(auth[7:])
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
