package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime settings for the ShutterSeek QQ bot agent service.
// Secrets are always injected from environment variables (or local .env.local in dev).
type Config struct {
	Port              int
	ShutterSeekURL    string
	PublicToken       string
	AdminToken        string
	LLMBaseURL        string
	LLMAPIKey         string
	LLMModel          string
	LLMTimeout        time.Duration
	MaxSteps          int
	PromptsFile       string
	OneBotToken       string
	AllowedGroups     map[int64]bool
	OwnerIDs          map[int64]bool
	AllowPublicDM     bool
	TriggerPrefix     string
	MaxPhotosPerReply int
	ForwardThreshold  int
	ProgressDelay     time.Duration
	RateLimitPerMin   int
	MediaMode         string
	MediaBaseURL      string
	MediaTTL          time.Duration
	RedisHost         string
	RedisPort         int
	RedisPassword     string
	RedisDB           int
	DebugToken        string
}

// Load parses configuration from environment variables (optionally reading .env.local
// when running locally outside Docker without overriding existing env vars).
func Load() (*Config, error) {
	loadDotEnv(".env.local")
	loadDotEnv("../.env.local")

	cfg := &Config{
		Port:              8090,
		ShutterSeekURL:    "http://shutterseek:8080",
		LLMBaseURL:        "https://api.deepseek.com",
		LLMModel:          "deepseek-chat",
		LLMTimeout:        60 * time.Second,
		MaxSteps:          16,
		AllowedGroups:     map[int64]bool{},
		OwnerIDs:          map[int64]bool{},
		MaxPhotosPerReply: 6,
		ForwardThreshold:  5,
		ProgressDelay:     12 * time.Second,
		RateLimitPerMin:   10,
		MediaMode:         "url",
		MediaBaseURL:      "http://shutterseek-qqbot:8090",
		MediaTTL:          90 * time.Second,
		RedisPort:         6379,
		RedisDB:           2,
	}

	if n, ok := envInt("QQBOT_PORT"); ok {
		if n <= 0 || n > 65535 {
			return nil, fmt.Errorf("invalid QQBOT_PORT: %d", n)
		}
		cfg.Port = n
	}
	if v := envStr("QQBOT_SHUTTERSEEK_URL"); v != "" {
		cfg.ShutterSeekURL = strings.TrimRight(v, "/")
	}
	cfg.PublicToken = envStr("SHUTTERSEEK_BOT_PUBLIC_TOKEN")
	cfg.AdminToken = envStr("SHUTTERSEEK_BOT_ADMIN_TOKEN")

	if v := envStr("QQBOT_LLM_BASE_URL"); v != "" {
		cfg.LLMBaseURL = strings.TrimRight(v, "/")
	}
	cfg.LLMAPIKey = envStr("QQBOT_LLM_API_KEY")
	if v := envStr("QQBOT_LLM_MODEL"); v != "" {
		cfg.LLMModel = v
	}
	if n, ok := envInt("QQBOT_LLM_TIMEOUT_SEC"); ok && n > 0 {
		cfg.LLMTimeout = time.Duration(n) * time.Second
	}
	if n, ok := envInt("QQBOT_MAX_STEPS"); ok && n > 0 {
		if n > 30 {
			n = 30
		}
		cfg.MaxSteps = n
	}

	cfg.PromptsFile = envStr("QQBOT_PROMPTS_FILE")
	cfg.OneBotToken = envStr("QQBOT_ONEBOT_TOKEN")
	groups, err := parseIDSet(envStr("QQBOT_ALLOWED_GROUPS"))
	if err != nil {
		return nil, fmt.Errorf("invalid QQBOT_ALLOWED_GROUPS: %w", err)
	}
	cfg.AllowedGroups = groups

	owners, err := parseIDSet(envStr("QQBOT_OWNER_IDS"))
	if err != nil {
		return nil, fmt.Errorf("invalid QQBOT_OWNER_IDS: %w", err)
	}
	cfg.OwnerIDs = owners

	cfg.AllowPublicDM = envBool("QQBOT_ALLOW_PUBLIC_DM")
	cfg.TriggerPrefix = envStr("QQBOT_TRIGGER_PREFIX")

	if n, ok := envInt("QQBOT_MAX_PHOTOS"); ok && n > 0 {
		if n < 1 {
			n = 1
		}
		if n > 10 {
			n = 10
		}
		cfg.MaxPhotosPerReply = n
	}
	if n, ok := envInt("QQBOT_FORWARD_THRESHOLD"); ok && n > 0 {
		cfg.ForwardThreshold = n
	}
	if n, ok := envInt("QQBOT_PROGRESS_DELAY_SEC"); ok && n >= 0 {
		cfg.ProgressDelay = time.Duration(n) * time.Second
	}
	if n, ok := envInt("QQBOT_RATE_LIMIT_PER_MIN"); ok && n >= 0 {
		cfg.RateLimitPerMin = n
	}

	if v := strings.ToLower(envStr("QQBOT_MEDIA_MODE")); v != "" {
		if v != "url" && v != "base64" {
			return nil, fmt.Errorf("invalid QQBOT_MEDIA_MODE: %q (want url or base64)", v)
		}
		cfg.MediaMode = v
	}
	if v := envStr("QQBOT_MEDIA_BASE_URL"); v != "" {
		cfg.MediaBaseURL = strings.TrimRight(v, "/")
	}
	if n, ok := envInt("QQBOT_MEDIA_TTL_SEC"); ok && n > 0 {
		cfg.MediaTTL = time.Duration(n) * time.Second
	}

	if v := envStrFallback("QQBOT_REDIS_HOST", "SHUTTERSEEK_REDIS_HOST"); v != "" {
		cfg.RedisHost = v
	}
	if n, ok := envIntFallback("QQBOT_REDIS_PORT", "SHUTTERSEEK_REDIS_PORT"); ok && n > 0 {
		cfg.RedisPort = n
	}
	if v := envStrFallback("QQBOT_REDIS_PASSWORD", "SHUTTERSEEK_REDIS_PASSWORD"); v != "" {
		cfg.RedisPassword = v
	}
	if n, ok := envIntFallback("QQBOT_REDIS_DB", "SHUTTERSEEK_REDIS_DB"); ok && n >= 0 {
		cfg.RedisDB = n
	}

	cfg.DebugToken = envStr("QQBOT_DEBUG_TOKEN")

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks required runtime secrets and structural invariants.
func (c *Config) Validate() error {
	if c.PublicToken == "" {
		return fmt.Errorf("SHUTTERSEEK_BOT_PUBLIC_TOKEN is required")
	}
	if c.LLMAPIKey == "" {
		return fmt.Errorf("QQBOT_LLM_API_KEY is required")
	}
	if c.ShutterSeekURL == "" {
		return fmt.Errorf("QQBOT_SHUTTERSEEK_URL is required")
	}
	if c.MediaMode == "url" && c.MediaBaseURL == "" {
		return fmt.Errorf("QQBOT_MEDIA_BASE_URL is required when QQBOT_MEDIA_MODE=url")
	}
	return nil
}

func envStr(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func envStrFallback(primary, fallback string) string {
	if v := envStr(primary); v != "" {
		return v
	}
	return envStr(fallback)
}

func envInt(key string) (int, bool) {
	raw := envStr(key)
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

func envIntFallback(primary, fallback string) (int, bool) {
	if n, ok := envInt(primary); ok {
		return n, true
	}
	return envInt(fallback)
}

func envBool(key string) bool {
	switch strings.ToLower(envStr(key)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func parseIDSet(raw string) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid id %q", p)
		}
		out[id] = true
	}
	return out, nil
}

func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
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
			_ = os.Setenv(key, val)
		}
	}
}
