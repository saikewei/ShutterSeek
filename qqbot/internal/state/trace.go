package state

import (
	"context"
	"encoding/json"
	"time"
)

const (
	// TracesRedisKey stores recent structured agent call traces shared with ShutterSeek admin UI.
	TracesRedisKey  = "qqbot:traces:v1"
	maxStoredTraces = 200
	tracesTTL       = 30 * 24 * time.Hour
)

// TraceToolCall represents one tool invocation planned by an LLM step.
type TraceToolCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// TraceStep captures timing, token usage, and payload metadata for one LLM, vision, or tool step.
type TraceStep struct {
	Seq               int             `json:"seq"`
	Kind              string          `json:"kind"` // llm | vision | tool
	Name              string          `json:"name"`
	StartOffsetMS     int64           `json:"start_offset_ms"`
	DurationMS        int64           `json:"duration_ms"`
	Status            string          `json:"status"` // ok | error
	FinishReason      string          `json:"finish_reason,omitempty"`
	PromptTokens      int             `json:"prompt_tokens,omitempty"`
	CompletionTokens  int             `json:"completion_tokens,omitempty"`
	TotalTokens       int             `json:"total_tokens,omitempty"`
	MsgCount          int             `json:"msg_count,omitempty"`
	ToolCount         int             `json:"tool_count,omitempty"`
	Content           string          `json:"content,omitempty"`
	Reasoning         string          `json:"reasoning,omitempty"`
	ToolCalls         []TraceToolCall `json:"tool_calls,omitempty"`
	Arguments         string          `json:"arguments,omitempty"`
	Result            string          `json:"result,omitempty"`
	ResultBytes       int             `json:"result_bytes,omitempty"`
	InspectedPhotoIDs []int64         `json:"inspected_photo_ids,omitempty"`
	Error             string          `json:"error,omitempty"`
}

// TraceRecord captures one full conversational turn executed by PhotoAgent.
type TraceRecord struct {
	ID               string      `json:"id"`
	ConvKey          string      `json:"conv_key"`
	Scope            string      `json:"scope"`
	Status           string      `json:"status"` // ok | error
	StartedAt        string      `json:"started_at"`
	FinishedAt       string      `json:"finished_at"`
	DurationMS       int64       `json:"duration_ms"`
	HistoryTurns     int         `json:"history_turns"`
	SeenCount        int         `json:"seen_count"`
	UserMessage      string      `json:"user_message"`
	Reply            string      `json:"reply,omitempty"`
	Error            string      `json:"error,omitempty"`
	PhotoIDs         []int64     `json:"photo_ids,omitempty"`
	LLMCalls         int         `json:"llm_calls"`
	VisionCalls      int         `json:"vision_calls"`
	ToolCalls        int         `json:"tool_calls"`
	PromptTokens     int         `json:"prompt_tokens"`
	CompletionTokens int         `json:"completion_tokens"`
	TotalTokens      int         `json:"total_tokens"`
	Steps            []TraceStep `json:"steps"`
}

// SaveTrace prepends a structured trace record to Redis (and retains a bounded in-memory copy fallback).
func (s *Store) SaveTrace(ctx context.Context, rec TraceRecord) {
	if s.rdb != nil {
		raw, err := json.Marshal(rec)
		if err == nil {
			pipe := s.rdb.Pipeline()
			pipe.LPush(ctx, TracesRedisKey, string(raw))
			pipe.LTrim(ctx, TracesRedisKey, 0, maxStoredTraces-1)
			pipe.Expire(ctx, TracesRedisKey, tracesTTL)
			if _, err := pipe.Exec(ctx); err == nil {
				return
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.traces = append([]TraceRecord{rec}, s.traces...)
	if len(s.traces) > maxStoredTraces {
		s.traces = s.traces[:maxStoredTraces]
	}
}

// RecentTraces returns up to limit recent trace records, newest first.
func (s *Store) RecentTraces(ctx context.Context, limit int) []TraceRecord {
	if limit <= 0 || limit > maxStoredTraces {
		limit = maxStoredTraces
	}
	if s.rdb != nil {
		rawList, err := s.rdb.LRange(ctx, TracesRedisKey, 0, int64(limit-1)).Result()
		if err == nil {
			out := make([]TraceRecord, 0, len(rawList))
			for _, raw := range rawList {
				var rec TraceRecord
				if json.Unmarshal([]byte(raw), &rec) == nil {
					out = append(out, rec)
				}
			}
			return out
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.traces)
	if limit < n {
		n = limit
	}
	out := make([]TraceRecord, n)
	copy(out, s.traces[:n])
	return out
}
