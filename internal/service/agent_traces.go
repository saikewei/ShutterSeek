package service

import (
	"context"
	"encoding/json"
	"strings"

	goredis "github.com/redis/go-redis/v9"
)

const (
	agentTracesRedisKey = "qqbot:traces:v1"
	maxAgentTraceFetch  = 200
)

// AgentTraceToolCall describes one planned tool invocation returned by an LLM step.
type AgentTraceToolCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// AgentTraceStep captures timing, token metrics, and payload previews for one LLM, vision, or tool call.
type AgentTraceStep struct {
	Seq               int                  `json:"seq"`
	Kind              string               `json:"kind"` // llm | vision | tool
	Name              string               `json:"name"`
	StartOffsetMS     int64                `json:"start_offset_ms"`
	DurationMS        int64                `json:"duration_ms"`
	Status            string               `json:"status"` // ok | error
	FinishReason      string               `json:"finish_reason,omitempty"`
	PromptTokens      int                  `json:"prompt_tokens,omitempty"`
	CompletionTokens  int                  `json:"completion_tokens,omitempty"`
	TotalTokens       int                  `json:"total_tokens,omitempty"`
	MsgCount          int                  `json:"msg_count,omitempty"`
	ToolCount         int                  `json:"tool_count,omitempty"`
	Content           string               `json:"content,omitempty"`
	Reasoning         string               `json:"reasoning,omitempty"`
	ToolCalls         []AgentTraceToolCall `json:"tool_calls,omitempty"`
	Arguments         string               `json:"arguments,omitempty"`
	Result            string               `json:"result,omitempty"`
	ResultBytes       int                  `json:"result_bytes,omitempty"`
	InspectedPhotoIDs []int64              `json:"inspected_photo_ids,omitempty"`
	Error             string               `json:"error,omitempty"`
}

// AgentTraceRecord represents one full conversational turn recorded by qqbot.
type AgentTraceRecord struct {
	ID               string           `json:"id"`
	ConvKey          string           `json:"conv_key"`
	Scope            string           `json:"scope"`
	Status           string           `json:"status"`
	StartedAt        string           `json:"started_at"`
	FinishedAt       string           `json:"finished_at"`
	DurationMS       int64            `json:"duration_ms"`
	HistoryTurns     int              `json:"history_turns"`
	SeenCount        int              `json:"seen_count"`
	UserMessage      string           `json:"user_message"`
	Reply            string           `json:"reply,omitempty"`
	Error            string           `json:"error,omitempty"`
	PhotoIDs         []int64          `json:"photo_ids,omitempty"`
	LLMCalls         int              `json:"llm_calls"`
	VisionCalls      int              `json:"vision_calls"`
	ToolCalls        int              `json:"tool_calls"`
	PromptTokens     int              `json:"prompt_tokens"`
	CompletionTokens int              `json:"completion_tokens"`
	TotalTokens      int              `json:"total_tokens"`
	Steps            []AgentTraceStep `json:"steps"`
}

// AgentTraceQuery filters and pages recent agent call traces.
type AgentTraceQuery struct {
	Limit  int
	Offset int
	Scope  string
	Status string
	Q      string
}

// AgentTraceSummary aggregates KPI metrics across stored traces.
type AgentTraceSummary struct {
	TotalTurns       int            `json:"total_turns"`
	OKTurns          int            `json:"ok_turns"`
	ErrorTurns       int            `json:"error_turns"`
	AvgDurationMS    int64          `json:"avg_duration_ms"`
	TotalTokens      int            `json:"total_tokens"`
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	TotalLLMCalls    int            `json:"total_llm_calls"`
	TotalVisionCalls int            `json:"total_vision_calls"`
	TotalToolCalls   int            `json:"total_tool_calls"`
	ToolCounts       map[string]int `json:"tool_counts"`
}

// AgentTraceListResponse is returned by GET /api/v1/admin/agent-traces.
type AgentTraceListResponse struct {
	Items   []AgentTraceRecord `json:"items"`
	Total   int                `json:"total"`
	Summary AgentTraceSummary  `json:"summary"`
	RedisOK bool               `json:"redis_ok"`
}

// AgentTraceService reads structured qqbot execution traces from shared Redis.
type AgentTraceService struct {
	rdb *goredis.Client
}

// NewAgentTraceService constructs an AgentTraceService backed by rdb.
func NewAgentTraceService(rdb *goredis.Client) *AgentTraceService {
	return &AgentTraceService{rdb: rdb}
}

// ListTraces returns filtered recent agent traces and aggregate KPIs.
// Never returns an error: Redis unavailability is surfaced via RedisOK=false.
func (s *AgentTraceService) ListTraces(ctx context.Context, q AgentTraceQuery) *AgentTraceListResponse {
	resp := &AgentTraceListResponse{
		Items: []AgentTraceRecord{},
		Summary: AgentTraceSummary{
			ToolCounts: map[string]int{},
		},
	}
	if s == nil || s.rdb == nil {
		return resp
	}

	rawList, err := s.rdb.LRange(ctx, agentTracesRedisKey, 0, maxAgentTraceFetch-1).Result()
	if err != nil {
		return resp
	}
	resp.RedisOK = true

	var (
		all        = make([]AgentTraceRecord, 0, len(rawList))
		durationMS int64
	)
	for _, raw := range rawList {
		var rec AgentTraceRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		all = append(all, rec)

		resp.Summary.TotalTurns++
		if rec.Status == "error" {
			resp.Summary.ErrorTurns++
		} else {
			resp.Summary.OKTurns++
		}
		durationMS += rec.DurationMS
		resp.Summary.TotalTokens += rec.TotalTokens
		resp.Summary.PromptTokens += rec.PromptTokens
		resp.Summary.CompletionTokens += rec.CompletionTokens
		resp.Summary.TotalLLMCalls += rec.LLMCalls
		resp.Summary.TotalVisionCalls += rec.VisionCalls
		resp.Summary.TotalToolCalls += rec.ToolCalls
		for _, st := range rec.Steps {
			if st.Kind == "tool" && st.Name != "" {
				resp.Summary.ToolCounts[st.Name]++
			}
		}
	}
	if resp.Summary.TotalTurns > 0 {
		resp.Summary.AvgDurationMS = durationMS / int64(resp.Summary.TotalTurns)
	}

	scopeFilter := strings.ToLower(strings.TrimSpace(q.Scope))
	statusFilter := strings.ToLower(strings.TrimSpace(q.Status))
	kw := strings.ToLower(strings.TrimSpace(q.Q))

	filtered := make([]AgentTraceRecord, 0, len(all))
	for _, rec := range all {
		if scopeFilter != "" && strings.ToLower(rec.Scope) != scopeFilter {
			continue
		}
		if statusFilter != "" && strings.ToLower(rec.Status) != statusFilter {
			continue
		}
		if kw != "" && !traceMatchesKeyword(rec, kw) {
			continue
		}
		filtered = append(filtered, rec)
	}

	resp.Total = len(filtered)
	limit := q.Limit
	if limit <= 0 || limit > maxAgentTraceFetch {
		limit = 50
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(filtered) {
		return resp
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	resp.Items = filtered[offset:end]
	return resp
}

func traceMatchesKeyword(rec AgentTraceRecord, kw string) bool {
	if strings.Contains(strings.ToLower(rec.UserMessage), kw) ||
		strings.Contains(strings.ToLower(rec.Reply), kw) ||
		strings.Contains(strings.ToLower(rec.ConvKey), kw) ||
		strings.Contains(strings.ToLower(rec.Error), kw) ||
		strings.Contains(strings.ToLower(rec.ID), kw) {
		return true
	}
	for _, st := range rec.Steps {
		if strings.Contains(strings.ToLower(st.Name), kw) {
			return true
		}
	}
	return false
}
