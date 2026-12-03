package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"shutterseek-qqbot/internal/mcpbridge"
)

type stubThumbFetcher struct {
	mu      sync.Mutex
	calls   []string
	failIDs map[int64]bool
}

func (f *stubThumbFetcher) FetchThumbnailBase64(_ context.Context, photoID int64, scope string, maxEdge int) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%d:%s:%d", photoID, scope, maxEdge))
	f.mu.Unlock()
	if f.failIDs[photoID] {
		return "", errors.New("forbidden")
	}
	return fmt.Sprintf("B64_%d", photoID), nil
}

type stubVisionModel struct {
	seenMsgs []*schema.Message
}

func (m *stubVisionModel) Generate(_ context.Context, input []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.seenMsgs = input
	return &schema.Message{
		Role:    schema.Assistant,
		Content: `{"items":[{"photo_id":101,"match":"high","summary":"清晰的晚霞海面，无遮挡"}],"recommended_ids":[101]}`,
	}, nil
}

func (m *stubVisionModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

func TestInspectTool_MultimodalScopeCapAndPartialFailure(t *testing.T) {
	fetcher := &stubThumbFetcher{
		failIDs: map[int64]bool{202: true},
	}
	vm := &stubVisionModel{}
	tl := &inspectTool{
		chatModel:  vm,
		thumbs:     fetcher,
		maxInspect: 6,
		maxEdge:    512,
	}

	ctx := mcpbridge.WithScope(context.Background(), mcpbridge.ScopePublic)
	args := `{"photo_ids":[101,202,101,-5,303,404,505,606,707],"criteria":"清晰且有晚霞"}`
	res, err := tl.InvokableRun(ctx, args)
	if err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}

	var parsed struct {
		InspectedIDs []int64 `json:"inspected_ids"`
		FailedIDs    []int64 `json:"failed_ids"`
		Analysis     string  `json:"analysis"`
	}
	if err := json.Unmarshal([]byte(res), &parsed); err != nil {
		t.Fatalf("unmarshal result: %v (%s)", err, res)
	}

	// 101, 202(fail), 303, 404, 505, 606 -> capped at 6 unique positive IDs (707 dropped).
	if len(parsed.FailedIDs) != 1 || parsed.FailedIDs[0] != 202 {
		t.Fatalf("FailedIDs = %v, want [202]", parsed.FailedIDs)
	}
	if len(parsed.InspectedIDs) != 5 {
		t.Fatalf("InspectedIDs = %v, want 5 succeeded out of 6", parsed.InspectedIDs)
	}
	if !strings.Contains(parsed.Analysis, `"recommended_ids":[101]`) {
		t.Fatalf("unexpected analysis: %s", parsed.Analysis)
	}

	// Verify scope propagation to every thumbnail fetch.
	for _, call := range fetcher.calls {
		if !strings.Contains(call, ":public:512") {
			t.Fatalf("expected public scope and 512 edge, got call %q", call)
		}
	}

	// Verify multimodal message structure.
	if len(vm.seenMsgs) != 2 {
		t.Fatalf("vision msgs = %d, want 2", len(vm.seenMsgs))
	}
	userMsg := vm.seenMsgs[1]
	imageCount := 0
	for _, p := range userMsg.UserInputMultiContent {
		if p.Type == schema.ChatMessagePartTypeImageURL {
			imageCount++
			if p.Image == nil || p.Image.Base64Data == nil || p.Image.MIMEType != "image/jpeg" {
				t.Fatalf("invalid image part: %+v", p.Image)
			}
		}
	}
	if imageCount != 5 {
		t.Fatalf("image parts = %d, want 5", imageCount)
	}
}
