package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudwego/eino/schema"
)

const replyProtocol = `
最终回复协议（包括自定义提示词在内的所有回复都适用）：
结束本轮时只输出一个 JSON 对象，字段为 kind、reply、photo_ids。reply 是用户可见的中文，勿在配文中列出内部编号。系统负责把 photo_ids 作为 QQ 图片附件发送。旧配置中提到的 deliver_photos 已由这个协议替代。
用户要看照片（包括“有没有某种合影”“换一批”）且已找到合适照片时，返回 {"kind":"photos","reply":"简短配文","photo_ids":[123]}（123 仅示范整数格式）。只能从本轮成功检索、获取或看图的结果中选择，按推荐顺序排列。单次选图数量遵守上限。
用户需要统计、看图总结、功能说明、澄清或其他纯文字答复时，返回 {"kind":"text","reply":"回答","photo_ids":[]}。需要展示具体照片时使用 photos。
找图后没有合适的照片时，返回 {"kind":"no_match","reply":"简短说明或建议","photo_ids":[]}。不得为凑数附图。
`

type replyTurnKey struct{}

type replyTurn struct {
	messages []*schema.Message
}

// ReAct calls this serially before each main model step. The last input includes
// all completed tool calls in this turn, even when the model ends with free text.
func captureTurnMessages(ctx context.Context, input []*schema.Message) []*schema.Message {
	if turn, ok := ctx.Value(replyTurnKey{}).(*replyTurn); ok {
		turn.messages = append([]*schema.Message(nil), input...)
	}
	return input
}

func candidateIDs(messages []*schema.Message) map[int64]bool {
	ids := make(map[int64]bool)
	for _, msg := range messages {
		if msg.Role != schema.Tool {
			continue
		}
		var result struct {
			Error string `json:"error"`
			ID    int64  `json:"id"`
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
			Inspected []int64 `json:"inspected_ids"`
		}
		if err := json.Unmarshal([]byte(msg.Content), &result); err != nil || result.Error != "" {
			continue
		}
		switch msg.ToolName {
		case "search_photos":
			for _, item := range result.Items {
				ids[item.ID] = true
			}
		case "get_photo":
			ids[result.ID] = true
		case "inspect_photos":
			for _, id := range result.Inspected {
				ids[id] = true
			}
		}
	}
	return ids
}

func (turn *replyTurn) resolve(out *schema.Message, limit int) (ChatResponse, error) {
	var selection struct {
		Kind     string  `json:"kind"`
		Reply    string  `json:"reply"`
		PhotoIDs []int64 `json:"photo_ids"`
	}
	if out == nil || json.Unmarshal([]byte(out.Content), &selection) != nil {
		return ChatResponse{}, errors.New("最终结果必须是 JSON 对象")
	}
	reply := stripMarkdown(selection.Reply)
	switch selection.Kind {
	case "photos":
		ids := dedupPositiveIDs(selection.PhotoIDs, 0)
		if len(ids) == 0 || len(ids) > limit {
			return ChatResponse{}, fmt.Errorf("请选出 1 到 %d 张照片", limit)
		}
		candidates := candidateIDs(turn.messages)
		for _, id := range selection.PhotoIDs {
			if id <= 0 || !candidates[id] {
				return ChatResponse{}, fmt.Errorf("照片 %d 不在本轮可用结果中", id)
			}
		}
		if reply == "" {
			reply = fmt.Sprintf("找到 %d 张相关照片。", len(ids))
		}
		return ChatResponse{Reply: reply, PhotoIDs: ids}, nil
	case "text", "no_match":
		if reply == "" || selection.PhotoIDs == nil || len(selection.PhotoIDs) != 0 {
			return ChatResponse{}, errors.New("文字答复必须填写 reply 并留空 photo_ids")
		}
		return ChatResponse{Reply: reply}, nil
	default:
		return ChatResponse{}, errors.New("缺少有效的回复类型 photos、text 或 no_match")
	}
}
