package config

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultAllowedOrigins permits browser-direct connections from local
// development servers. Add hosted browser origins explicitly via
// CONDUIT_ALLOWED_ORIGINS or --allowed-origins.
var DefaultAllowedOrigins = []string{
	"http://localhost:3000",
	"http://127.0.0.1:3000",
}

// Config controls the local Conduit HTTP gateway.
type Config struct {
	ListenAddr      string
	UpstreamURL     string
	UpstreamAPIKey  string
	ClientAPIKey    string
	AllowedOrigins  []string
	StaticModels    []string
	DefaultCooldown time.Duration
	RequestTimeout  time.Duration
	MaxBodyBytes    int64
}

// LoadFromEnv loads configuration from CONDUIT_* environment variables
// with safe loopback-only defaults.
func LoadFromEnv() Config {
	listen := envOr("CONDUIT_ADDR", "127.0.0.1:8317")
	upstream := envOr("CONDUIT_UPSTREAM_URL", "http://127.0.0.1:11434/v1")
	origins := parseCSV(os.Getenv("CONDUIT_ALLOWED_ORIGINS"))
	if len(origins) == 0 {
		origins = append([]string(nil), DefaultAllowedOrigins...)
	}
	cooldownSec := envInt("CONDUIT_COOLDOWN_DEFAULT_SEC", 30)
	if cooldownSec < 1 {
		cooldownSec = 30
	}
	timeoutSec := envInt("CONDUIT_TIMEOUT_SEC", 300)
	if timeoutSec < 5 {
		timeoutSec = 300
	}
	return Config{
		ListenAddr:      listen,
		UpstreamURL:     strings.TrimRight(upstream, "/"),
		UpstreamAPIKey:  strings.TrimSpace(os.Getenv("CONDUIT_UPSTREAM_API_KEY")),
		ClientAPIKey:    strings.TrimSpace(os.Getenv("CONDUIT_API_KEY")),
		AllowedOrigins:  origins,
		StaticModels:    parseCSV(os.Getenv("CONDUIT_MODELS")),
		DefaultCooldown: time.Duration(cooldownSec) * time.Second,
		RequestTimeout:  time.Duration(timeoutSec) * time.Second,
		MaxBodyBytes:    16 << 20, // 16 MiB (accommodates image/multimodal payloads)
	}
}

// Validate checks that ListenAddr and UpstreamURL are syntactically valid.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return errors.New("listen address is required")
	}
	if strings.TrimSpace(c.UpstreamURL) == "" {
		return errors.New("upstream URL is required")
	}
	parsed, err := url.Parse(c.UpstreamURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("upstream URL must be a valid http:// or https:// URL")
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func parseCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
