package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	einojsonschema "github.com/eino-contrib/jsonschema"
)

type deliverPhotosInput struct {
	PhotoIDs []int64 `json:"photo_ids" jsonschema:"description=List of positive numeric photo IDs selected from search results to deliver to the chat"`
	Caption  string  `json:"caption,omitempty" jsonschema:"description=Optional short caption describing the selected photos"`
}

// deliverTool is an Eino tool that queues photo IDs for out-of-band HTTP original delivery
// so full-resolution images never enter LLM JSON/base64 contexts.
type deliverTool struct {
	maxPhotos int
}

func (d *deliverTool) Info(context.Context) (*schema.ToolInfo, error) {
	js := einojsonschema.Reflect(&deliverPhotosInput{})
	if len(js.Required) == 0 {
		js.Required = []string{"photo_ids"}
	}
	return &schema.ToolInfo{
		Name:        "deliver_photos",
		Desc:        fmt.Sprintf("Queue selected photo_ids (up to %d per reply) for direct high-resolution HTTP delivery to the user. Always call this tool when sending photos instead of outputting URLs.", d.maxPhotos),
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js),
	}, nil
}

func (d *deliverTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	collector, ok := CollectorFromContext(ctx)
	if !ok {
		return "", errors.New("missing delivery collector in context")
	}

	var in deliverPhotosInput
	if err := json.Unmarshal([]byte(argumentsInJSON), &in); err != nil {
		return fmt.Sprintf(`{"error":"invalid JSON arguments: %s"}`, err.Error()), nil
	}
	if len(in.PhotoIDs) == 0 {
		return `{"error":"photo_ids must contain at least one positive ID"}`, nil
	}

	added := collector.Add(in.PhotoIDs)
	all := collector.PhotoIDs()
	if len(added) == 0 && len(all) == 0 {
		return `{"error":"no valid positive photo_ids provided"}`, nil
	}

	out, _ := json.Marshal(map[string]any{
		"queued_photo_ids": all,
		"added_this_call":  added,
		"count":            len(all),
		"max_per_reply":    d.maxPhotos,
		"caption":          in.Caption,
	})
	return string(out), nil
}
