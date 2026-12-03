package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeMinimalConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEmbedConfigDefaults(t *testing.T) {
	t.Setenv("SHUTTERSEEK_EMBED_URL", "")
	t.Setenv("SHUTTERSEEK_EMBED_TIMEOUT_MS", "")
	t.Setenv("SHUTTERSEEK_EMBED_MAX_TEXT", "")
	t.Setenv("SHUTTERSEEK_EMBED_TOKEN", "")
	cfg, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Embed.URL != "http://127.0.0.1:8000" {
		t.Fatalf("URL = %q", cfg.Embed.URL)
	}
	if cfg.Embed.TimeoutMS != 10000 {
		t.Fatalf("TimeoutMS = %d", cfg.Embed.TimeoutMS)
	}
	if cfg.Embed.MaxText != 200 {
		t.Fatalf("MaxText = %d", cfg.Embed.MaxText)
	}
	if cfg.Embed.Timeout() != 10*time.Second {
		t.Fatalf("Timeout() = %v", cfg.Embed.Timeout())
	}
}

func TestEmbedConfigFromEnv(t *testing.T) {
	t.Setenv("SHUTTERSEEK_EMBED_URL", "http://embedding:8000")
	t.Setenv("SHUTTERSEEK_EMBED_TIMEOUT_MS", "5000")
	t.Setenv("SHUTTERSEEK_EMBED_MAX_TEXT", "100")
	t.Setenv("SHUTTERSEEK_EMBED_TOKEN", "tok123")
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_URL", "")
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_KEY", "")
	t.Setenv("SHUTTERSEEK_LOCAL_EMBED_ENABLED", "")
	cfg, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Embed.URL != "http://embedding:8000" || cfg.Embed.TimeoutMS != 5000 ||
		cfg.Embed.MaxText != 100 || cfg.Embed.Token != "tok123" || !cfg.Embed.UseLocal() {
		t.Fatalf("unexpected embed config: %+v", cfg.Embed)
	}
}

func TestCloudEmbedConfigDisablesLocalByDefault(t *testing.T) {
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_URL", "https://api.siliconflow.cn/v1/embeddings")
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_KEY", "sk-test")
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_MODEL", "")
	t.Setenv("SHUTTERSEEK_CLOUD_EMBED_TIMEOUT_MS", "4000")
	t.Setenv("SHUTTERSEEK_LOCAL_EMBED_ENABLED", "")
	cfg, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Embed.CloudEnabled() {
		t.Fatal("expected CloudEnabled() == true")
	}
	if cfg.Embed.UseLocal() {
		t.Fatal("expected UseLocal() == false when cloud is configured and local is not explicitly enabled")
	}
	if cfg.Embed.CloudModel != "BAAI/bge-m3" || cfg.Embed.CloudTimeout() != 4*time.Second {
		t.Fatalf("unexpected cloud embed defaults: %+v", cfg.Embed)
	}

	t.Setenv("SHUTTERSEEK_LOCAL_EMBED_ENABLED", "true")
	cfg2, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg2.Embed.UseLocal() {
		t.Fatal("expected UseLocal() == true when explicitly enabled")
	}
}

func TestUploadAndModelDirsFromEnv(t *testing.T) {
	t.Setenv("SHUTTERSEEK_UPLOAD_DIR", "/tmp/ss_uploads")
	t.Setenv("SHUTTERSEEK_MODELS_DIR", "/tmp/ss_models")
	cfg, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Upload.UploadDir != "/tmp/ss_uploads" {
		t.Fatalf("upload dir = %q", cfg.Upload.UploadDir)
	}
	if cfg.Model.Dir != "/tmp/ss_models" {
		t.Fatalf("model dir = %q", cfg.Model.Dir)
	}
}

func TestBotConfigFromEnv(t *testing.T) {
	t.Setenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN", "")
	t.Setenv("SHUTTERSEEK_BOT_ADMIN_TOKEN", "")
	cfg, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Bot.Enabled() {
		t.Fatal("expected Bot.Enabled() == false by default")
	}

	t.Setenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN", " pub-secret ")
	t.Setenv("SHUTTERSEEK_BOT_ADMIN_TOKEN", " adm-secret ")
	cfg2, err := Load(writeMinimalConfig(t))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg2.Bot.Enabled() || cfg2.Bot.PublicToken != "pub-secret" || cfg2.Bot.AdminToken != "adm-secret" {
		t.Fatalf("unexpected bot config: %+v", cfg2.Bot)
	}
}
