package config

import (
	"errors"
	"math"
	"net"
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

// DefaultResponseHeader is how long an upstream may take to start its answer.
// An answer that is not streamed only starts when it is finished, and a local
// model may load first. Connecting has its own short limit.
const DefaultResponseHeader = 10 * time.Minute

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
	return Config{
		ListenAddr:      listen,
		UpstreamURL:     strings.TrimRight(upstream, "/"),
		UpstreamAPIKey:  strings.TrimSpace(os.Getenv("CONDUIT_UPSTREAM_API_KEY")),
		ClientAPIKey:    strings.TrimSpace(os.Getenv("CONDUIT_API_KEY")),
		AllowedOrigins:  origins,
		StaticModels:    parseCSV(os.Getenv("CONDUIT_MODELS")),
		DefaultCooldown: envSeconds("CONDUIT_COOLDOWN_DEFAULT_SEC", 1, 30*time.Second),
		RequestTimeout:  envSeconds("CONDUIT_TIMEOUT_SEC", 5, DefaultResponseHeader),
		MaxBodyBytes:    16 << 20, // 16 MiB (accommodates image/multimodal payloads)
	}
}

// Validate checks that ListenAddr and UpstreamURL are syntactically valid.
func (c Config) Validate() error {
	if !validListener(c.ListenAddr) {
		return errors.New("listen address requires host:port")
	}
	_, err := ParseUpstreamURL(c.UpstreamURL)
	return err
}

// ParseUpstreamURL validates a base before route paths and queries are appended.
func ParseUpstreamURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("URL must be a valid http:// or https:// URL")
	}
	if u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return nil, errors.New("base URL cannot contain a query or fragment")
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil, errors.New("URL port is out of range")
		}
	}
	return u, nil
}

func validListener(addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	// net.Listen also accepts named TCP services.
	if strings.Trim(port, "0123456789") != "" {
		return port[0] != '-' && port[0] != '+'
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err == nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envSeconds(key string, minimum int64, fallback time.Duration) time.Duration {
	v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(key)), 10, 64)
	if err != nil || v < minimum || v > math.MaxInt64/int64(time.Second) {
		return fallback
	}
	return time.Duration(v) * time.Second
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
