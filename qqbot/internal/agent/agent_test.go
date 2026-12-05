package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	einojsonschema "github.com/eino-contrib/jsonschema"

	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/state"
)

type stubSearchTool struct {
	seenScope string
	seenArgs  string
	calls     int
}

func (s *stubSearchTool) Info(context.Context) (*schema.ToolInfo, error) {
	js := &einojsonschema.Schema{Type: "object"}
	return &schema.ToolInfo{
		Name:        "search_photos",
		Desc:        "mock search",
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js),
	}, nil
}

func (s *stubSearchTool) InvokableRun(ctx context.Context, args string, _ ...tool.Option) (string, error) {
	s.calls++
	s.seenScope = mcpbridge.ScopeFromContext(ctx)
	s.seenArgs = args
	return `{"items":[{"id":101,"taken_at":"2020-07-18T18:00:00"},{"id":102},{"id":103}],"total":3}`, nil
}

type fakeChatModel struct {
	step              int
	seenSys           string
	seenUserMsgs      []string
	seenAssistantMsgs int
}

func (m *fakeChatModel) Generate(_ context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.step++
	if m.step == 1 {
		m.seenSys = input[0].Content
		for _, msg := range input {
			switch msg.Role {
			case schema.User:
				m.seenUserMsgs = append(m.seenUserMsgs, msg.Content)
			case schema.Assistant:
				m.seenAssistantMsgs++
			}
		}
		return &schema.Message{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{
					ID:   "call_1",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "search_photos",
						Arguments: `{"query":"sunset","exclude_ids":[55]}`,
					},
				},
			},
		}, nil
	}
	return schema.AssistantMessage(`{"kind":"photos","reply":"海边日落","photo_ids":[102,101]}`, nil), nil
}

func (m *fakeChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

func (m *fakeChatModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestPhotoAgent_ReActLoopScopeAndCap(t *testing.T) {
	searchStub := &stubSearchTool{}
	llm := &fakeChatModel{}

	pa, err := NewPhotoAgent(
		context.Background(),
		llm,
		[]tool.BaseTool{searchStub},
		2, // cap at 2 photos
		8,
		10*time.Second,
	)
	if err != nil {
		t.Fatalf("NewPhotoAgent: %v", err)
	}
	pa.nowFunc = func() time.Time { return time.Date(2026, 12, 3, 10, 0, 0, 0, cstZone) }

	resp, err := pa.Chat(context.Background(), ChatRequest{
		ConvKey:      "dm:10001",
		Scope:        mcpbridge.ScopeAdmin,
		UserMessage:  "再换一批日落",
		History:      []state.Turn{{User: "看看日落", Assistant: "给你发了几张"}},
		SeenPhotoIDs: []int64{55},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if searchStub.seenScope != mcpbridge.ScopeAdmin {
		t.Fatalf("tool saw scope %q, want admin", searchStub.seenScope)
	}
	if !strings.Contains(llm.seenSys, "admin") || !strings.Contains(llm.seenSys, "55") {
		t.Fatalf("system prompt missing scope/seen IDs: %s", llm.seenSys)
	}
	if len(resp.PhotoIDs) != 2 || resp.PhotoIDs[0] != 102 || resp.PhotoIDs[1] != 101 {
		t.Fatalf("PhotoIDs = %v, want [102 101]", resp.PhotoIDs)
	}
	if llm.seenAssistantMsgs != 0 {
		t.Fatalf("expected 0 assistant messages in initial input, got %d", llm.seenAssistantMsgs)
	}
	if len(llm.seenUserMsgs) != 1 || !strings.Contains(llm.seenUserMsgs[0], "看看日落") || !strings.Contains(llm.seenUserMsgs[0], "再换一批日落") {
		t.Fatalf("unexpected initial user msgs: %v", llm.seenUserMsgs)
	}
	if resp.Reply == "" {
		t.Fatal("expected non-empty reply")
	}
	_ = json.Valid([]byte(searchStub.seenArgs))
}

type scriptChatModel struct {
	step       int
	seenInputs [][]*schema.Message
	finalOnly  []bool
	fn         func(step int, input []*schema.Message) (*schema.Message, error)
}

func (m *scriptChatModel) Generate(_ context.Context, input []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	m.step++
	m.seenInputs = append(m.seenInputs, input)
	choice := model.GetCommonOptions(nil, opts...).ToolChoice
	m.finalOnly = append(m.finalOnly, choice != nil && *choice == schema.ToolChoiceForbidden)
	return m.fn(m.step, input)
}

func (m *scriptChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

func (m *scriptChatModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}
