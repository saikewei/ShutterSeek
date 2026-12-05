package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/prompts"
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
	for _, leaked := range []string{"去年日本", "毕业照", "香港"} {
		if strings.Contains(prompt, leaked) {
			t.Fatalf("system prompt leaked private example %q", leaked)
		}
	}

	paVision := &PhotoAgent{maxPhotos: 6, hasVision: true, nowFunc: time.Now}
	visionPrompt := paVision.buildSystemPrompt(mcpbridge.ScopeAdmin, nil)
	if !strings.Contains(visionPrompt, "inspect_photos") {
		t.Fatalf("expected inspect_photos instructions when hasVision is true")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "prompts.yaml")
	if err := os.WriteFile(path, []byte("extra_instructions: |\n  额外语气可爱一点。\n"), 0644); err != nil {
		t.Fatal(err)
	}
	paCustom := &PhotoAgent{maxPhotos: 4, prompts: prompts.NewLoader(path), nowFunc: time.Now}
	customPrompt := paCustom.buildSystemPrompt(mcpbridge.ScopePublic, nil)
	if !strings.Contains(customPrompt, "额外语气可爱一点。") {
		t.Fatalf("expected extra_instructions in custom prompt:\n%s", customPrompt)
	}

	if err := os.WriteFile(path, []byte("system_prompt_override: \"日期={{DATE}} 年={{YEAR}} 上限={{MAX_PHOTOS}}\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, future, future)
	paOverride := &PhotoAgent{maxPhotos: 4, prompts: prompts.NewLoader(path), nowFunc: func() time.Time {
		return time.Date(2026, 12, 3, 12, 0, 0, 0, cstZone)
	}}
	ovPrompt := paOverride.buildSystemPrompt(mcpbridge.ScopePublic, nil)
	if !strings.Contains(ovPrompt, "日期=2026-12-03 年=2026 上限=4") {
		t.Fatalf("unexpected override prompt: %q", ovPrompt)
	}
	for _, want := range []string{"没那么短", "及颈或齐肩", "search_photos 的 query", "inspect_photos 的 criteria"} {
		if !strings.Contains(ovPrompt, want) {
			t.Fatalf("custom prompt missing follow-up rule %q", want)
		}
	}
}
