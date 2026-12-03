package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/state"
)

type tracedChatModel struct {
	step int
}

func (m *tracedChatModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.step++
	usage := &schema.TokenUsage{
		PromptTokens:     120,
		CompletionTokens: 30,
		TotalTokens:      150,
	}
	if m.step == 1 {
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{
					ID:   "call_1",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "search_photos",
						Arguments: `{"query":"sunset"}`,
					},
				},
			},
			ResponseMeta: &schema.ResponseMeta{
				FinishReason: "tool_calls",
				Usage:        usage,
			},
		}, nil
	}
	if m.step == 2 {
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{
					ID:   "call_2",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "deliver_photos",
						Arguments: `{"photo_ids":[101,102],"caption":"sunset"}`,
					},
				},
			},
			ResponseMeta: &schema.ResponseMeta{
				FinishReason: "tool_calls",
				Usage:        usage,
			},
		}, nil
	}
	return &schema.Message{
		Role:    schema.Assistant,
		Content: "给你挑了 2 张日落照片~",
		ResponseMeta: &schema.ResponseMeta{
			FinishReason: "stop",
			Usage:        usage,
		},
	}, nil
}

func (m *tracedChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

func (m *tracedChatModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type memTraceSink struct {
	mu      sync.Mutex
	records []state.TraceRecord
}

func (s *memTraceSink) SaveTrace(_ context.Context, rec state.TraceRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, rec)
}

func TestPhotoAgent_TraceLogging(t *testing.T) {
	searchStub := &stubSearchTool{}
	llm := &tracedChatModel{}
	sink := &memTraceSink{}

	pa, err := NewPhotoAgent(
		context.Background(),
		llm,
		[]tool.BaseTool{searchStub},
		4,
		8,
		10*time.Second,
		WithTraceSink(sink),
	)
	if err != nil {
		t.Fatalf("NewPhotoAgent: %v", err)
	}

	var mu sync.Mutex
	var lines []string
	pa.logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, fmt.Sprintf(format, args...))
	}

	resp, err := pa.Chat(context.Background(), ChatRequest{
		ConvKey:     "dm:42",
		Scope:       mcpbridge.ScopeAdmin,
		UserMessage: "找两张日落",
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if len(resp.PhotoIDs) != 2 || resp.PhotoIDs[0] != 101 || resp.PhotoIDs[1] != 102 {
		t.Fatalf("PhotoIDs = %v, want [101 102]", resp.PhotoIDs)
	}

	joined := strings.Join(lines, "\n")
	wants := []string{
		"start conv=dm:42 scope=admin",
		"llm#1 start",
		"llm#1 done",
		"tokens(in=120 out=30 total=150)",
		"-> call search_photos(",
		"tool search_photos start",
		"tool search_photos done",
		"tool deliver_photos start",
		"tool deliver_photos done",
		"llm_calls=3 tool_calls=2 tokens(in=360 out=90 total=450) photos=[101 102]",
	}
	for _, want := range wants {
		if !strings.Contains(joined, want) {
			t.Fatalf("trace log missing %q;\nfull logs:\n%s", want, joined)
		}
	}

	if len(sink.records) != 1 {
		t.Fatalf("saved trace records = %d, want 1", len(sink.records))
	}
	rec := sink.records[0]
	if rec.Status != "ok" || rec.LLMCalls != 3 || rec.ToolCalls != 2 || rec.TotalTokens != 450 {
		t.Fatalf("unexpected trace record summary: %+v", rec)
	}
	if len(rec.Steps) != 5 {
		t.Fatalf("trace steps = %d, want 5", len(rec.Steps))
	}
	if rec.Steps[0].Kind != "llm" || rec.Steps[1].Kind != "tool" || rec.Steps[1].Name != "search_photos" {
		t.Fatalf("unexpected first two steps: %+v", rec.Steps[:2])
	}
}
