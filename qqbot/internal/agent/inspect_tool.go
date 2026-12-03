package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	einojsonschema "github.com/eino-contrib/jsonschema"

	"shutterseek-qqbot/internal/mcpbridge"
)

const (
	defaultInspectLimit   = 6
	defaultInspectMaxEdge = 512
	inspectFetchWorkers   = 3
)

type visionCallKey struct{}

func withVisionCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, visionCallKey{}, true)
}

func isVisionCall(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(visionCallKey{}).(bool)
	return v
}

// ThumbnailFetcher downloads JPEG thumbnails scoped to the caller's visibility role.
type ThumbnailFetcher interface {
	FetchThumbnailBase64(ctx context.Context, photoID int64, scope string, maxEdge int) (string, error)
}

type inspectPhotosInput struct {
	PhotoIDs []int64 `json:"photo_ids" jsonschema:"description=Up to 6 positive numeric photo IDs from search results to inspect visually"`
	Criteria string  `json:"criteria" jsonschema:"description=What visual features, scene, composition, clarity, or subjects to evaluate"`
}

// inspectTool fetches low-res thumbnails for candidate photo IDs and invokes the
// multimodal model to visually verify match quality before delivery.
type inspectTool struct {
	chatModel  model.BaseChatModel
	thumbs     ThumbnailFetcher
	maxInspect int
	maxEdge    int
}

func (t *inspectTool) Info(context.Context) (*schema.ToolInfo, error) {
	js := einojsonschema.Reflect(&inspectPhotosInput{})
	if len(js.Required) == 0 {
		js.Required = []string{"photo_ids", "criteria"}
	}
	limit := t.maxInspect
	if limit <= 0 {
		limit = defaultInspectLimit
	}
	return &schema.ToolInfo{
		Name:        "inspect_photos",
		Desc:        fmt.Sprintf("Load JPEG thumbnails of up to %d candidate photo_ids and use multimodal vision to verify actual image content, clarity, framing, and match quality against criteria before calling deliver_photos.", limit),
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js),
	}, nil
}

type fetchedThumb struct {
	id  int64
	b64 string
	err error
}

func (t *inspectTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	if t.thumbs == nil || t.chatModel == nil {
		return `{"error":"multimodal inspection is not configured"}`, nil
	}

	var in inspectPhotosInput
	if err := json.Unmarshal([]byte(argumentsInJSON), &in); err != nil {
		return fmt.Sprintf(`{"error":"invalid JSON arguments: %s"}`, err.Error()), nil
	}

	limit := t.maxInspect
	if limit <= 0 {
		limit = defaultInspectLimit
	}
	ids := dedupPositiveIDs(in.PhotoIDs, limit)
	if len(ids) == 0 {
		return `{"error":"photo_ids must contain at least one positive ID"}`, nil
	}

	maxEdge := t.maxEdge
	if maxEdge <= 0 {
		maxEdge = defaultInspectMaxEdge
	}
	scope := mcpbridge.ScopeFromContext(ctx)

	results := make([]fetchedThumb, len(ids))
	sem := make(chan struct{}, inspectFetchWorkers)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(idx int, photoID int64) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b64, err := t.thumbs.FetchThumbnailBase64(ctx, photoID, scope, maxEdge)
			results[idx] = fetchedThumb{id: photoID, b64: b64, err: err}
		}(i, id)
	}
	wg.Wait()

	var inspectedIDs []int64
	var failedIDs []int64
	criteria := strings.TrimSpace(in.Criteria)
	if criteria == "" {
		criteria = "画面内容与清晰度、构图质量"
	}

	parts := make([]schema.MessageInputPart, 0, 1+len(ids)*2)
	parts = append(parts, schema.MessageInputPart{
		Type: schema.ChatMessagePartTypeText,
		Text: fmt.Sprintf("用户需求与核对标准：%s\n共提供 %d 张候选照片，请逐张查看画面后按要求输出 JSON：", criteria, len(ids)),
	})

	for _, item := range results {
		if item.err != nil || item.b64 == "" {
			failedIDs = append(failedIDs, item.id)
			continue
		}
		b64Copy := item.b64
		inspectedIDs = append(inspectedIDs, item.id)
		parts = append(parts,
			schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeText,
				Text: fmt.Sprintf("photo_id=%d：", item.id),
			},
			schema.MessageInputPart{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{
					MessagePartCommon: schema.MessagePartCommon{
						Base64Data: &b64Copy,
						MIMEType:   "image/jpeg",
					},
				},
			},
		)
	}

	if len(inspectedIDs) == 0 {
		out, _ := json.Marshal(map[string]any{
			"error":      "failed to fetch any candidate thumbnails",
			"failed_ids": failedIDs,
		})
		return string(out), nil
	}

	visionMsgs := []*schema.Message{
		schema.SystemMessage(
			"你是严格的视觉看图复核助手。请仅根据你亲眼看到的图片内容评估每张候选照片（photo_id）是否符合用户的需求。" +
				"不要编造画面中看不到的细节。请只输出合法的紧凑 JSON（不要加 markdown 代码块标记），结构如下：" +
				`{"items":[{"photo_id":123,"match":"high|medium|low","summary":"15-35字简短客观中文画面描述（含主体、场景、清晰度/构图）"}],"recommended_ids":[123]}` +
				" 其中 recommended_ids 按推荐度从高到低排列。",
		),
		{
			Role:                  schema.User,
			UserInputMultiContent: parts,
		},
	}

	outMsg, err := t.chatModel.Generate(withVisionCall(ctx), visionMsgs)
	if err != nil {
		out, _ := json.Marshal(map[string]any{
			"error":        fmt.Sprintf("vision inspection failed: %v", err),
			"inspected_ids": inspectedIDs,
			"failed_ids":   failedIDs,
		})
		return string(out), nil
	}

	analysis := ""
	if outMsg != nil {
		analysis = strings.TrimSpace(outMsg.Content)
	}

	payload := map[string]any{
		"inspected_ids": inspectedIDs,
		"analysis":      analysis,
	}
	if len(failedIDs) > 0 {
		payload["failed_ids"] = failedIDs
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Sprintf(`{"error":"marshal inspect result: %s"}`, err.Error()), nil
	}
	return string(encoded), nil
}

func dedupPositiveIDs(in []int64, limit int) []int64 {
	seen := make(map[int64]struct{}, len(in))
	out := make([]int64, 0, len(in))
	for _, id := range in {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}
