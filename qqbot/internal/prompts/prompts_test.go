package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultConfig_NeutralExamples(t *testing.T) {
	cfg := DefaultConfig()
	joined := strings.Join([]string{cfg.Persona, cfg.ScopeRules, cfg.AlbumExamples, cfg.VisualExamples}, "\n")
	for _, leaked := range []string{"去年日本", "毕业照", "香港"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("DefaultConfig should not contain private example %q", leaked)
		}
	}
	if cfg.BotName != "照片姬" {
		t.Fatalf("BotName = %q, want 照片姬", cfg.BotName)
	}
}

func TestLoader_MissingFilePartialOverrideHotReloadAndInvalidFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prompts.yaml")

	// 1) Missing file returns defaults gracefully.
	loader := NewLoader(path)
	loader.checkInterval = 0
	if got := loader.Current(); got.BotName != "照片姬" {
		t.Fatalf("missing file BotName = %q, want 照片姬", got.BotName)
	}

	// 2) Write partial YAML override and verify merge preserves unspecified defaults.
	tmp := filepath.Join(dir, "prompts.yaml.tmp")
	if err := os.WriteFile(tmp, []byte("bot_name: 相册小助手\nextra_instructions: |\n  回复控制在两句以内。\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}

	cfg := loader.Current()
	if cfg.BotName != "相册小助手" {
		t.Fatalf("reloaded BotName = %q, want 相册小助手", cfg.BotName)
	}
	if cfg.ExtraInstructions != "回复控制在两句以内。" {
		t.Fatalf("ExtraInstructions = %q", cfg.ExtraInstructions)
	}
	if cfg.AlbumExamples != DefaultConfig().AlbumExamples {
		t.Fatalf("unspecified AlbumExamples = %q, want default preserved", cfg.AlbumExamples)
	}

	// 3) Invalid YAML keeps last-known-good config rather than crashing or resetting.
	badTmp := filepath.Join(dir, "prompts.yaml.bad")
	if err := os.WriteFile(badTmp, []byte("bot_name: [\nunclosed"), 0644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(badTmp, future, future)
	if err := os.Rename(badTmp, path); err != nil {
		t.Fatal(err)
	}

	kept := loader.Current()
	if kept.BotName != "相册小助手" {
		t.Fatalf("invalid YAML should keep previous BotName=相册小助手, got %q", kept.BotName)
	}
}
