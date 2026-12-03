package media

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultTicketUses   = 2
	maxBase64ImageBytes = 30 << 20
	maxThumbnailBytes   = 2 << 20
)

type ticket struct {
	photoID       int64
	scope         string
	expiresAt     time.Time
	remainingUses int
}

// Relay mints short-lived URLs that stream full-resolution original photos from
// ShutterSeek over HTTP without exposing long-lived bot tokens or buffering base64.
type Relay struct {
	shutterSeekURL string
	publicToken    string
	adminToken     string
	baseURL        string
	ttl            time.Duration
	client         *http.Client

	mu      sync.Mutex
	tickets map[string]ticket
}

// NewRelay constructs a media Relay pointing at ShutterSeek's bot original endpoint.
func NewRelay(shutterSeekURL, publicToken, adminToken, baseURL string, ttl time.Duration) *Relay {
	if ttl <= 0 {
		ttl = 90 * time.Second
	}
	return &Relay{
		shutterSeekURL: strings.TrimRight(shutterSeekURL, "/"),
		publicToken:    publicToken,
		adminToken:     adminToken,
		baseURL:        strings.TrimRight(baseURL, "/"),
		ttl:            ttl,
		client:         &http.Client{Timeout: 60 * time.Second},
		tickets:        make(map[string]ticket),
	}
}

// Mint issues a short-lived one-time-use URL (allowing 2 fetches for client retries).
func (r *Relay) Mint(photoID int64, scope string) (string, string) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// Should never fail with crypto/rand; return unique fallback timestamp if it does.
		return "", ""
	}
	tok := hex.EncodeToString(raw[:])
	now := time.Now()

	r.mu.Lock()
	r.pruneLocked(now)
	r.tickets[tok] = ticket{
		photoID:       photoID,
		scope:         scope,
		expiresAt:     now.Add(r.ttl),
		remainingUses: defaultTicketUses,
	}
	r.mu.Unlock()

	return fmt.Sprintf("%s/media/%s", r.baseURL, tok), tok
}

// ServeHTTP streams the authorized photo's full-resolution original bytes to w.
// Route expected: GET /media/<token>
func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok := strings.TrimPrefix(req.URL.Path, "/media/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, req)
		return
	}

	t, ok := r.consume(tok)
	if !ok {
		http.NotFound(w, req)
		return
	}

	upstream, err := r.fetchOriginal(req.Context(), t.photoID, t.scope)
	if err != nil {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
		return
	}
	defer upstream.Body.Close()

	if upstream.StatusCode != http.StatusOK {
		status := upstream.StatusCode
		if status != http.StatusNotFound && status != http.StatusForbidden {
			status = http.StatusBadGateway
		}
		http.Error(w, "upstream error", status)
		return
	}

	if ct := upstream.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cl := upstream.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if req.Method == http.MethodGet {
		_, _ = io.Copy(w, upstream.Body)
	}
}

// FetchBase64 downloads a photo original from ShutterSeek and returns base64 data
// (capped at maxBase64ImageBytes) for deployments using QQBOT_MEDIA_MODE=base64.
func (r *Relay) FetchBase64(ctx context.Context, photoID int64, scope string) (string, error) {
	resp, err := r.fetchOriginal(ctx, photoID, scope)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch original %d: status %d", photoID, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBase64ImageBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxBase64ImageBytes {
		return "", fmt.Errorf("original %d exceeds max base64 size (%d bytes)", photoID, maxBase64ImageBytes)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// FetchThumbnailBase64 downloads a JPEG thumbnail (max_edge clamped to 64..1080, default 512)
// using the caller's visibility scope and returns its base64 encoding.
func (r *Relay) FetchThumbnailBase64(ctx context.Context, photoID int64, scope string, maxEdge int) (string, error) {
	if maxEdge <= 0 {
		maxEdge = 512
	}
	if maxEdge < 64 {
		maxEdge = 64
	} else if maxEdge > 1080 {
		maxEdge = 1080
	}

	endpoint := fmt.Sprintf("%s/api/v1/bot/photos/%d/thumbnail?format=jpeg&max_edge=%d", r.shutterSeekURL, photoID, maxEdge)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	if token := r.tokenForScope(scope); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch thumbnail %d: status %d", photoID, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxThumbnailBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxThumbnailBytes {
		return "", fmt.Errorf("thumbnail %d exceeds max size (%d bytes)", photoID, maxThumbnailBytes)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func (r *Relay) fetchOriginal(ctx context.Context, photoID int64, scope string) (*http.Response, error) {
	endpoint := fmt.Sprintf("%s/api/v1/bot/photos/%d/original", r.shutterSeekURL, photoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	token := r.tokenForScope(scope)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return r.client.Do(req)
}

func (r *Relay) tokenForScope(scope string) string {
	if scope == "admin" && r.adminToken != "" {
		return r.adminToken
	}
	return r.publicToken
}

func (r *Relay) consume(tok string) (ticket, bool) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()

	t, ok := r.tickets[tok]
	if !ok {
		return ticket{}, false
	}
	if now.After(t.expiresAt) || t.remainingUses <= 0 {
		delete(r.tickets, tok)
		return ticket{}, false
	}
	t.remainingUses--
	if t.remainingUses <= 0 {
		delete(r.tickets, tok)
	} else {
		r.tickets[tok] = t
	}
	return t, true
}

func (r *Relay) pruneLocked(now time.Time) {
	for k, t := range r.tickets {
		if now.After(t.expiresAt) || t.remainingUses <= 0 {
			delete(r.tickets, k)
		}
	}
}
