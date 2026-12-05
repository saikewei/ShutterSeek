package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

func TestReplyClosesWithinStepBudget(t *testing.T) {
	search := &stubSearchTool{}
	llm := &scriptChatModel{fn: func(step int, msgs []*schema.Message) (*schema.Message, error) {
		call := schema.ToolCall{ID: fmt.Sprint(step), Type: "function", Function: schema.FunctionCall{Name: "search_photos", Arguments: `{"query":"中短发女生"}`}}
		if step < 8 {
			return schema.AssistantMessage("", []schema.ToolCall{call}), nil
		}
		if step > 8 || !strings.Contains(msgs[0].Content, "直接提交最终 JSON") || !candidateIDs(msgs)[102] {
			t.Fatalf("final call %d lacked closing instruction or search results", step)
		}
		// Simulate a provider that still returns a tool call when asked to stop.
		return schema.AssistantMessage(`{"kind":"photos","reply":"这张最符合。","photo_ids":[102]}`, []schema.ToolCall{call}), nil
	}}
	pa, err := NewPhotoAgent(context.Background(), llm, []tool.BaseTool{search}, 2, 16, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pa.Chat(context.Background(), ChatRequest{UserMessage: "没那么短头发的女生照片"})
	if err != nil || !slices.Equal(resp.PhotoIDs, []int64{102}) || search.calls != 7 || !slices.Equal(llm.finalOnly, []bool{false, false, false, false, false, false, false, true}) {
		t.Fatalf("response=%+v err=%v searches=%d finalOnly=%v", resp, err, search.calls, llm.finalOnly)
	}
}

func TestReplySkipsCorrectionWhenNoStepsRemain(t *testing.T) {
	llm := &scriptChatModel{fn: func(_ int, _ []*schema.Message) (*schema.Message, error) {
		return schema.AssistantMessage("没有合适的照片", nil), nil
	}}
	pa, err := NewPhotoAgent(context.Background(), llm, []tool.BaseTool{&stubSearchTool{}}, 2, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pa.Chat(context.Background(), ChatRequest{UserMessage: "找两张合影"})
	if err != nil || !resp.SkipHistory || resp.Reply != guardFallbackReply || !slices.Equal(llm.finalOnly, []bool{true}) {
		t.Fatalf("response=%+v err=%v finalOnly=%v", resp, err, llm.finalOnly)
	}
}

func TestIncompletePhotoReplyKeepsToolResultsForCorrection(t *testing.T) {
	llm := &scriptChatModel{fn: func(step int, msgs []*schema.Message) (*schema.Message, error) {
		switch step {
		case 1:
			call := schema.ToolCall{ID: "lookup", Type: "function", Function: schema.FunctionCall{Name: "search_photos", Arguments: `{"query":"两人合影"}`}}
			return schema.AssistantMessage("", []schema.ToolCall{call}), nil
		case 2:
			return schema.AssistantMessage("挑出这几张：102 是操场上的合影，101 是教室里的合影。", nil), nil
		case 3:
			if !candidateIDs(msgs)[102] || msgs[len(msgs)-1].Role != schema.User {
				t.Fatal("correction lost the original search or corrective instruction")
			}
			return schema.AssistantMessage(`{"kind":"photos","reply":"这里有两张合影。","photo_ids":[102,101,102]}`, nil), nil
		default:
			t.Fatalf("unexpected extra model call %d", step)
			return nil, nil
		}
	}}
	pa, err := NewPhotoAgent(context.Background(), llm, []tool.BaseTool{&stubSearchTool{}}, 2, 8, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pa.Chat(context.Background(), ChatRequest{UserMessage: "有没有情侣的合影"})
	if err != nil || resp.SkipHistory || !slices.Equal(resp.PhotoIDs, []int64{102, 101}) || resp.Reply != "这里有两张合影。" || !slices.Equal(llm.finalOnly, []bool{false, false, true}) {
		t.Fatalf("response=%+v err=%v", resp, err)
	}
}

func TestInvalidReplyGetsOnlyOneCorrection(t *testing.T) {
	llm := &scriptChatModel{fn: func(_ int, _ []*schema.Message) (*schema.Message, error) {
		return schema.AssistantMessage(`{"kind":"photos","photo_ids":[1234567]}`, nil), nil
	}}
	pa, err := NewPhotoAgent(context.Background(), llm, []tool.BaseTool{&stubSearchTool{}}, 2, 8, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pa.Chat(context.Background(), ChatRequest{UserMessage: "换一批", SeenPhotoIDs: []int64{1234567}})
	if err != nil || !resp.SkipHistory || resp.Reply != guardFallbackReply || len(resp.PhotoIDs) != 0 || llm.step != 2 {
		t.Fatalf("response=%+v err=%v calls=%d", resp, err, llm.step)
	}
}

func TestResolveReplyUsesOnlyCurrentPhotoEvidence(t *testing.T) {
	turn := replyTurn{messages: []*schema.Message{
		schema.UserMessage("photo_id=301"),
		schema.ToolMessage(`{"items":[{"id":301}]}`, "albums", schema.WithToolName("list_albums")),
		schema.ToolMessage(`{"id":401}`, "get", schema.WithToolName("get_photo")),
		schema.ToolMessage(`{"inspected_ids":[402],"failed_ids":[403]}`, "inspect", schema.WithToolName("inspect_photos")),
		schema.ToolMessage(`{"error":"failed","inspected_ids":[404]}`, "error", schema.WithToolName("inspect_photos")),
	}}
	for _, tc := range []struct {
		body   string
		valid  bool
		photos int
	}{
		{`{"kind":"text","reply":"这 3 张照片都是夜景。","photo_ids":[]}`, true, 0},
		{`{"kind":"no_match","reply":"公开相册里没找到合适的照片。" ,"photo_ids":[]}`, true, 0},
		{`{"kind":"photos","photo_ids":[402,401]}`, true, 2},
		{`{"kind":"photos","photo_ids":[402,401,405]}`, false, 0},
		{`{"kind":"photos","photo_ids":[401,301]}`, false, 0},
		{`{"kind":"photos","photo_ids":[403]}`, false, 0},
		{`{"kind":"photos","photo_ids":[404]}`, false, 0},
		{`{"kind":"photos","photo_ids":[]}`, false, 0},
		{`{"kind":"text","reply":"这里","photo_ids":[402]}`, false, 0},
		{`{"kind":"text","reply":"这里"}`, false, 0},
	} {
		resp, err := turn.resolve(schema.AssistantMessage(tc.body, nil), 2)
		if (err == nil) != tc.valid || len(resp.PhotoIDs) != tc.photos {
			t.Errorf("%s: response=%+v err=%v", tc.body, resp, err)
		}
	}
}
