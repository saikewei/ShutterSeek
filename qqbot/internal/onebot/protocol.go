package onebot

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Event represents an incoming OneBot v11 WebSocket frame (event or action echo).
type Event struct {
	Time        int64           `json:"time"`
	SelfID      int64           `json:"self_id"`
	PostType    string          `json:"post_type"`
	MetaEvent   string          `json:"meta_event_type"`
	MessageType string          `json:"message_type"`
	SubType     string          `json:"sub_type"`
	MessageID   int64           `json:"message_id"`
	UserID      int64           `json:"user_id"`
	GroupID     int64           `json:"group_id"`
	RawMessage  string          `json:"raw_message"`
	Message     json.RawMessage `json:"message"`

	// Action echo fields when NapCatQQ responds to an API call.
	Echo    string          `json:"echo"`
	Status  string          `json:"status"`
	RetCode int             `json:"retcode"`
	Data    json.RawMessage `json:"data"`
}

// Segment represents a single OneBot v11 message segment.
type Segment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

// TextSegment creates an OneBot text message segment.
func TextSegment(text string) Segment {
	return Segment{
		Type: "text",
		Data: map[string]any{"text": text},
	}
}

// ImageSegment creates an OneBot image message segment from a URL or base64:// URI.
func ImageSegment(file string) Segment {
	return Segment{
		Type: "image",
		Data: map[string]any{"file": file},
	}
}

// ForwardNode creates an OneBot custom forward message node.
func ForwardNode(userID, nickname string, content []Segment) Segment {
	return Segment{
		Type: "node",
		Data: map[string]any{
			"user_id":  userID,
			"nickname": nickname,
			"content":  content,
		},
	}
}

var cqTagPattern = regexp.MustCompile(`\[CQ:([^\]]+)\]`)

// ExtractPrompt extracts normalized plain text and reports whether the bot was @mentioned.
func ExtractPrompt(evt Event) (text string, mentioned bool) {
	selfStr := strconv.FormatInt(evt.SelfID, 10)

	if len(evt.Message) > 0 {
		trimmed := strings.TrimSpace(string(evt.Message))
		if strings.HasPrefix(trimmed, "[") {
			var segs []Segment
			if err := json.Unmarshal(evt.Message, &segs); err == nil {
				var b strings.Builder
				for _, seg := range segs {
					switch seg.Type {
					case "at":
						if qq, ok := seg.Data["qq"]; ok && strings.TrimSpace(stringValue(qq)) == selfStr {
							mentioned = true
						}
					case "text":
						if txt, ok := seg.Data["text"]; ok {
							b.WriteString(stringValue(txt))
						}
					}
				}
				return strings.TrimSpace(b.String()), mentioned
			}
		} else if strings.HasPrefix(trimmed, `"`) {
			var s string
			if err := json.Unmarshal(evt.Message, &s); err == nil {
				return parseCQText(s, selfStr)
			}
		}
	}

	if evt.RawMessage != "" {
		return parseCQText(evt.RawMessage, selfStr)
	}
	return "", false
}

func parseCQText(raw, selfStr string) (string, bool) {
	mentioned := false
	cleaned := cqTagPattern.ReplaceAllStringFunc(raw, func(tag string) string {
		inner := strings.TrimSuffix(strings.TrimPrefix(tag, "[CQ:"), "]")
		if strings.HasPrefix(inner, "at,") {
			for _, part := range strings.Split(inner[3:], ",") {
				if strings.HasPrefix(part, "qq=") && strings.TrimSpace(part[3:]) == selfStr {
					mentioned = true
					break
				}
			}
		}
		return ""
	})
	return strings.TrimSpace(cleaned), mentioned
}

func stringValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return ""
	}
}
