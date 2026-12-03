package agent

import (
	"strings"
	"testing"
	"time"

	"shutterseek-qqbot/internal/mcpbridge"
)

func TestStripMarkdown(t *testing.T) {
	in := "### 推荐相册\n给你挑了两张照片 📸：\n\n- **毕业照**（`2026` 年 6 月）\n- *学生会合影*，查看 [详情](https://example.com/a)\n```json\n{\"id\":1}\n```\n"
	got := stripMarkdown(in)

	forbidden := []string{"**", "*", "`", "###", "[详情]", "https://", "```"}
	for _, tok := range forbidden {
		if strings.Contains(got, tok) {
			t.Fatalf("stripMarkdown still contains %q:\n%s", tok, got)
		}
	}

	wants := []string{"推荐相册", "毕业照", "2026 年 6 月", "· 学生会合影，查看 详情"}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Fatalf("stripMarkdown missing %q:\n%s", w, got)
		}
	}
}

func TestBuildSystemPrompt_PlainTextAndCountRules(t *testing.T) {
	pa := &PhotoAgent{maxPhotos: 6, nowFunc: time.Now}
	prompt := pa.buildSystemPrompt(mcpbridge.ScopeAdmin, nil)
	for _, want := range []string{"照片姬", "职责边界", "不要调用任何工具", "Markdown", "纯文本", "严格按指定数量", "未经识图查看的照片"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("system prompt missing %q", want)
		}
	}

	paVision := &PhotoAgent{maxPhotos: 6, hasVision: true, nowFunc: time.Now}
	visionPrompt := paVision.buildSystemPrompt(mcpbridge.ScopeAdmin, nil)
	if !strings.Contains(visionPrompt, "inspect_photos") {
		t.Fatalf("expected inspect_photos instructions when hasVision is true")
	}
}
