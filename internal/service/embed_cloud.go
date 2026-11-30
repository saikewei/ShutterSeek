package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"time"
)

// OpenAIEmbedder calls an OpenAI-compatible /v1/embeddings endpoint (such as
// SiliconFlow serving BAAI/bge-m3) to produce L2-normalized 1024-dim vectors.
type OpenAIEmbedder struct {
	url    string
	apiKey string
	model  string
	client *http.Client
}

// NewOpenAIEmbedder constructs an OpenAI-compatible cloud embedding client
// with persistent keep-alive connections to avoid repeated TLS handshakes.
func NewOpenAIEmbedder(url, apiKey, model string, timeout time.Duration) *OpenAIEmbedder {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if strings.TrimSpace(model) == "" {
		model = "BAAI/bge-m3"
	}
	transport := &http.Transport{
		MaxIdleConns:        8,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     90 * time.Second,
	}
	return &OpenAIEmbedder{
		url:    strings.TrimSpace(url),
		apiKey: strings.TrimSpace(apiKey),
		model:  strings.TrimSpace(model),
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}
}

type openAIEmbedRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type openAIEmbedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

func (e *OpenAIEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	if e.url == "" || e.apiKey == "" {
		return nil, fmt.Errorf("%w: cloud embedder not configured", ErrEmbedUnavailable)
	}
	body, err := json.Marshal(openAIEmbedRequest{Model: e.model, Input: text})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.apiKey)

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: cloud embed request failed", ErrEmbedUnavailable)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode == http.StatusUnauthorized ||
			resp.StatusCode == http.StatusForbidden ||
			resp.StatusCode == http.StatusBadRequest {
			return nil, fmt.Errorf("%w: cloud embed status %d", ErrEmbedInvalid, resp.StatusCode)
		}
		return nil, fmt.Errorf("%w: cloud embed status %d", ErrEmbedUnavailable, resp.StatusCode)
	}

	var out openAIEmbedResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: decode cloud embed response: %v", ErrEmbedInvalid, err)
	}
	if len(out.Data) == 0 || len(out.Data[0].Embedding) != 1024 {
		got := 0
		if len(out.Data) > 0 {
			got = len(out.Data[0].Embedding)
		}
		return nil, fmt.Errorf("%w: cloud embed dim=%d", ErrEmbedInvalid, got)
	}

	vec := out.Data[0].Embedding
	var sumSq float64
	for _, f := range vec {
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return nil, fmt.Errorf("%w: cloud embed non-finite value", ErrEmbedInvalid)
		}
		sumSq += float64(f) * float64(f)
	}
	if sumSq <= 0 {
		return nil, fmt.Errorf("%w: cloud embed zero vector", ErrEmbedInvalid)
	}
	norm := math.Sqrt(sumSq)
	if math.Abs(norm-1.0) > 1e-4 {
		inv := float32(1.0 / norm)
		for i := range vec {
			vec[i] *= inv
		}
	}
	return vec, nil
}

// Ping verifies endpoint reachability with a zero-token HEAD probe so admin
// stats refresh does not consume embedding quota.
func (e *OpenAIEmbedder) Ping(ctx context.Context) error {
	if e.url == "" || e.apiKey == "" {
		return fmt.Errorf("cloud embed not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, e.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.apiKey)
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("cloud embed probe status %d", resp.StatusCode)
	}
	return nil
}

// FallbackEmbedder tries primary first (e.g. cloud GPU API) and transparently
// falls back to secondary (e.g. optional local ONNX sidecar) if primary fails.
type FallbackEmbedder struct {
	primary   Embedder
	secondary Embedder
}

func NewFallbackEmbedder(primary, secondary Embedder) *FallbackEmbedder {
	return &FallbackEmbedder{primary: primary, secondary: secondary}
}

func (f *FallbackEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	if f.primary != nil {
		v, err := f.primary.Embed(ctx, text)
		if err == nil {
			return v, nil
		}
		if f.secondary == nil {
			return nil, err
		}
		log.Printf("⚠ primary embedder failed (%v), falling back to secondary", err)
	}
	if f.secondary == nil {
		return nil, ErrEmbedUnavailable
	}
	return f.secondary.Embed(ctx, text)
}

// Ping reports healthy when either primary or secondary embedder is reachable.
func (f *FallbackEmbedder) Ping(ctx context.Context) error {
	var primaryErr error
	if p, ok := f.primary.(embedderPinger); ok {
		if err := p.Ping(ctx); err == nil {
			return nil
		} else {
			primaryErr = err
		}
	}
	if s, ok := f.secondary.(embedderPinger); ok {
		if err := s.Ping(ctx); err == nil {
			return nil
		} else if primaryErr == nil {
			return err
		}
	}
	if primaryErr != nil {
		return primaryErr
	}
	return fmt.Errorf("no healthy embedder")
}
