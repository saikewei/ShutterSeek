package config

import (
	"testing"
	"time"
)

func setRequiredBotEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN", "pub-tok")
	t.Setenv("QQBOT_LLM_API_KEY", "sk-test")
}

func TestConfigLoadDefaultsAndOverrides(t *testing.T) {
	setRequiredBotEnv(t)
	t.Setenv("QQBOT_PORT", "")
	t.Setenv("QQBOT_SHUTTERSEEK_URL", " http://127.0.0.1:8080/ ")
	t.Setenv("QQBOT_ALLOWED_GROUPS", "123456, 789012")
	t.Setenv("QQBOT_OWNER_IDS", "10001")
	t.Setenv("QQBOT_MAX_PHOTOS", "99")
	t.Setenv("QQBOT_FORWARD_THRESHOLD", "")
	t.Setenv("QQBOT_PROGRESS_DELAY_SEC", "")
	t.Setenv("QQBOT_RATE_LIMIT_PER_MIN", "15")
	t.Setenv("QQBOT_MEDIA_TTL_SEC", "120")
	t.Setenv("QQBOT_PROMPTS_FILE", "/app/config/prompts.yaml")
	t.Setenv("QQBOT_ALLOW_PUBLIC_DM", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 8090 || cfg.ShutterSeekURL != "http://127.0.0.1:8080" {
		t.Fatalf("unexpected server config: %+v", cfg)
	}
	if !cfg.AllowedGroups[123456] || !cfg.AllowedGroups[789012] || len(cfg.AllowedGroups) != 2 {
		t.Fatalf("unexpected groups: %+v", cfg.AllowedGroups)
	}
	if !cfg.OwnerIDs[10001] || !cfg.AllowPublicDM {
		t.Fatalf("unexpected owner/dm settings: %+v", cfg)
	}
	if cfg.MaxPhotosPerReply != 10 {
		t.Fatalf("MaxPhotosPerReply = %d, want clamped 10", cfg.MaxPhotosPerReply)
	}
	if cfg.ForwardThreshold != 5 {
		t.Fatalf("ForwardThreshold = %d, want default 5", cfg.ForwardThreshold)
	}
	if cfg.ProgressDelay != 12*time.Second {
		t.Fatalf("ProgressDelay = %v, want default 12s", cfg.ProgressDelay)
	}
	if cfg.RateLimitPerMin != 15 || cfg.MediaTTL != 120*time.Second || cfg.PromptsFile != "/app/config/prompts.yaml" {
		t.Fatalf("unexpected rate/ttl/prompts: %+v", cfg)
	}
}

func TestConfigLoadValidationErrors(t *testing.T) {
	t.Setenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN", "")
	t.Setenv("QQBOT_LLM_API_KEY", "sk-test")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when SHUTTERSEEK_BOT_PUBLIC_TOKEN is empty")
	}

	t.Setenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN", "pub-tok")
	t.Setenv("QQBOT_LLM_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when QQBOT_LLM_API_KEY is empty")
	}

	setRequiredBotEnv(t)
	t.Setenv("QQBOT_MEDIA_MODE", "ftp")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid QQBOT_MEDIA_MODE")
	}

	t.Setenv("QQBOT_MEDIA_MODE", "url")
	t.Setenv("QQBOT_ALLOWED_GROUPS", "abc")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for non-numeric group ID")
	}
}
