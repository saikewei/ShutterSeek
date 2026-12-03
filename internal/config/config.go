package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Database  DatabaseConfig  `yaml:"database"`
	Redis     RedisConfig     `yaml:"redis"`
	Thumbnail ThumbnailConfig `yaml:"thumbnail"`
	Embed     EmbedConfig     `yaml:"embed"`
	Upload    UploadConfig    `yaml:"upload"`
	Model     ModelConfig     `yaml:"model"`
	Bot       BotConfig       `yaml:"-"`
}

// BotConfig holds static bearer tokens for the read-only bot API and MCP server.
// Tokens must be supplied via environment variables and never stored in config.yaml.
type BotConfig struct {
	PublicToken string `yaml:"-"`
	AdminToken  string `yaml:"-"`
}

func (b BotConfig) Enabled() bool {
	return strings.TrimSpace(b.PublicToken) != "" || strings.TrimSpace(b.AdminToken) != ""
}

type EmbedConfig struct {
	URL            string `yaml:"url"`
	TimeoutMS      int    `yaml:"timeout_ms"`
	MaxText        int    `yaml:"max_text"`
	Token          string `yaml:"-"`
	LocalEnabled   *bool  `yaml:"local_enabled"`
	CloudURL       string `yaml:"cloud_url"`
	CloudKey       string `yaml:"-"`
	CloudModel     string `yaml:"cloud_model"`
	CloudTimeoutMS int    `yaml:"cloud_timeout_ms"`
}

func (e EmbedConfig) Timeout() time.Duration {
	return time.Duration(e.TimeoutMS) * time.Millisecond
}

func (e EmbedConfig) CloudTimeout() time.Duration {
	if e.CloudTimeoutMS <= 0 {
		return 5 * time.Second
	}
	return time.Duration(e.CloudTimeoutMS) * time.Millisecond
}

func (e EmbedConfig) CloudEnabled() bool {
	return strings.TrimSpace(e.CloudURL) != "" && strings.TrimSpace(e.CloudKey) != ""
}

// UseLocal reports whether the local ONNX sidecar should be wired.
// When cloud embedding is configured, local sidecar defaults to disabled unless
// SHUTTERSEEK_LOCAL_EMBED_ENABLED=true is explicitly set.
func (e EmbedConfig) UseLocal() bool {
	u := strings.ToLower(strings.TrimSpace(e.URL))
	if u == "" || u == "none" || u == "disabled" {
		return false
	}
	if e.LocalEnabled != nil {
		return *e.LocalEnabled
	}
	return !e.CloudEnabled()
}

type ServerConfig struct {
	Port int    `yaml:"port"`
	Mode string `yaml:"mode"`
}

type DatabaseConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	DBName   string `yaml:"dbname"`
	SSLMode  string `yaml:"sslmode"`
}

type RedisConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

type ThumbnailConfig struct {
	OutputDir string `yaml:"output_dir"`
	PhotosDir string `yaml:"photos_dir"`
}

type UploadConfig struct {
	UploadDir     string `yaml:"upload_dir"`
	Workers       int    `yaml:"workers"`
	BatchMaxFiles int    `yaml:"batch_max_files"`
	MaxBatchBytes int64  `yaml:"max_batch_bytes"`
}

type ModelConfig struct {
	Dir string `yaml:"dir"`
}

func Load(path string) (*Config, error) {
	// Try .env.local next to config file first, then in cwd
	configDir := filepath.Dir(path)
	loadDotEnv(filepath.Join(configDir, ".env.local"))
	loadDotEnv(".env.local")

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg := &Config{
		Server: ServerConfig{Port: 8080, Mode: "debug"},
		Database: DatabaseConfig{
			Host: "postgres-main", Port: 5432, SSLMode: "disable",
		},
		Redis: RedisConfig{
			Host: "redis", Port: 6379, DB: 2,
		},
		Thumbnail: ThumbnailConfig{
			OutputDir: "/thumbnails/.thumbnails_1080",
			PhotosDir: "/photos",
		},
		Embed: EmbedConfig{
			URL:            "http://127.0.0.1:8000",
			TimeoutMS:      10000,
			MaxText:        200,
			CloudModel:     "BAAI/bge-m3",
			CloudTimeoutMS: 5000,
		},
		Upload: UploadConfig{
			UploadDir: "/photos_uploads",
			// 重活（exiftool/cwebp）进程级闸门：NAS 4 核且与其他服务共享
			Workers:       2,
			BatchMaxFiles: 8,
			MaxBatchBytes: 512 << 20,
		},
		Model: ModelConfig{Dir: "/models_vision"},
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	applyEnv(cfg)
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("SHUTTERSEEK_SERVER_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Server.Port = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_SERVER_MODE"); v != "" {
		cfg.Server.Mode = v
	}
	if v := os.Getenv("SHUTTERSEEK_DB_HOST"); v != "" {
		cfg.Database.Host = v
	}
	if v := os.Getenv("SHUTTERSEEK_DB_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Database.Port = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_DB_USER"); v != "" {
		cfg.Database.User = v
	}
	if v := os.Getenv("SHUTTERSEEK_DB_PASSWORD"); v != "" {
		cfg.Database.Password = v
	}
	if v := os.Getenv("SHUTTERSEEK_DB_NAME"); v != "" {
		cfg.Database.DBName = v
	}
	if v := os.Getenv("SHUTTERSEEK_DB_SSLMODE"); v != "" {
		cfg.Database.SSLMode = v
	}
	if v := os.Getenv("SHUTTERSEEK_REDIS_HOST"); v != "" {
		cfg.Redis.Host = v
	}
	if v := os.Getenv("SHUTTERSEEK_REDIS_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Redis.Port = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_REDIS_PASSWORD"); v != "" {
		cfg.Redis.Password = v
	}
	if v := os.Getenv("SHUTTERSEEK_REDIS_DB"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Redis.DB = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_THUMBNAILS_DIR"); v != "" {
		cfg.Thumbnail.OutputDir = v
	}
	if v := os.Getenv("SHUTTERSEEK_EMBED_URL"); v != "" {
		cfg.Embed.URL = v
	}
	if v := os.Getenv("SHUTTERSEEK_EMBED_TIMEOUT_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Embed.TimeoutMS = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_EMBED_MAX_TEXT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.Embed.MaxText = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_EMBED_TOKEN"); v != "" {
		cfg.Embed.Token = v
	}
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("SHUTTERSEEK_LOCAL_EMBED_ENABLED"))); v != "" {
		enabled := v == "true" || v == "1" || v == "yes"
		cfg.Embed.LocalEnabled = &enabled
	}
	if v := os.Getenv("SHUTTERSEEK_CLOUD_EMBED_URL"); v != "" {
		cfg.Embed.CloudURL = strings.TrimSpace(v)
	}
	if v := os.Getenv("SHUTTERSEEK_CLOUD_EMBED_KEY"); v != "" {
		cfg.Embed.CloudKey = strings.TrimSpace(v)
	}
	if v := os.Getenv("SHUTTERSEEK_CLOUD_EMBED_MODEL"); v != "" {
		cfg.Embed.CloudModel = strings.TrimSpace(v)
	}
	if v := os.Getenv("SHUTTERSEEK_CLOUD_EMBED_TIMEOUT_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Embed.CloudTimeoutMS = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_UPLOAD_DIR"); v != "" {
		cfg.Upload.UploadDir = v
	}
	if v := os.Getenv("SHUTTERSEEK_UPLOAD_WORKERS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Upload.Workers = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_UPLOAD_BATCH_MAX"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Upload.BatchMaxFiles = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_UPLOAD_MAX_BATCH_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.Upload.MaxBatchBytes = n
		}
	}
	if v := os.Getenv("SHUTTERSEEK_MODELS_DIR"); v != "" {
		cfg.Model.Dir = v
	}
	if v := os.Getenv("SHUTTERSEEK_BOT_PUBLIC_TOKEN"); v != "" {
		cfg.Bot.PublicToken = strings.TrimSpace(v)
	}
	if v := os.Getenv("SHUTTERSEEK_BOT_ADMIN_TOKEN"); v != "" {
		cfg.Bot.AdminToken = strings.TrimSpace(v)
	}
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return // file doesn't exist, skip
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if os.Getenv(key) == "" {
			os.Setenv(key, val)
		}
	}
}

func (d DatabaseConfig) DSN() string {
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=%s",
		d.User, d.Password, d.Host, d.Port, d.DBName, d.SSLMode)
}
