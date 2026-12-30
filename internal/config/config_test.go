package config

import (
	"testing"
	"time"
)

func TestLoadFromEnvDefaultsAndValidation(t *testing.T) {
	t.Setenv("CONDUIT_ADDR", "")
	t.Setenv("CONDUIT_UPSTREAM_URL", "")
	t.Setenv("CONDUIT_ALLOWED_ORIGINS", "")
	t.Setenv("CONDUIT_MODELS", "gpt-5.4, qwen2.5-coder:14b ")
	t.Setenv("CONDUIT_COOLDOWN_DEFAULT_SEC", "45")

	cfg := LoadFromEnv()
	if cfg.ListenAddr != "127.0.0.1:8317" {
		t.Fatalf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.UpstreamURL != "http://127.0.0.1:11434/v1" {
		t.Fatalf("UpstreamURL = %q", cfg.UpstreamURL)
	}
	if cfg.DefaultCooldown != 45*time.Second {
		t.Fatalf("DefaultCooldown = %v", cfg.DefaultCooldown)
	}
	if len(cfg.StaticModels) != 2 || cfg.StaticModels[0] != "gpt-5.4" || cfg.StaticModels[1] != "qwen2.5-coder:14b" {
		t.Fatalf("StaticModels = %#v", cfg.StaticModels)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate default config: %v", err)
	}

	bad := cfg
	bad.UpstreamURL = "ftp://invalid.example"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected Validate error for non-http upstream URL")
	}
}

func TestEnvSecondsRejectOverflow(t *testing.T) {
	t.Setenv("CONDUIT_COOLDOWN_DEFAULT_SEC", "9223372037")
	t.Setenv("CONDUIT_TIMEOUT_SEC", "18446744075")
	cfg := LoadFromEnv()
	if cfg.DefaultCooldown != 30*time.Second || cfg.RequestTimeout != DefaultResponseHeader {
		t.Fatalf("overflowed durations: %v, %v", cfg.DefaultCooldown, cfg.RequestTimeout)
	}
}

// A model may think, or load, for minutes before the first byte.
func TestAnswersMayTakeTenMinutesToStart(t *testing.T) {
	t.Setenv("CONDUIT_TIMEOUT_SEC", "")
	fc := &FileConfig{}
	fc.ApplyDefaults()
	for name, wait := range map[string]time.Duration{"file": fc.Timeouts.ResponseHeader.Duration, "environment": LoadFromEnv().RequestTimeout} {
		if wait != 10*time.Minute {
			t.Errorf("%s: %s", name, wait)
		}
	}
}

func TestGatewayAddressValidation(t *testing.T) {
	valid := Config{ListenAddr: "[::1]:0", UpstreamURL: "http://127.0.0.1:1234/v1"}
	for _, raw := range []string{"https://:443/v1", "http://localhost:65536", "http://localhost/v1?version=2", "http://localhost/v1#fragment"} {
		cfg := valid
		cfg.UpstreamURL = raw
		if cfg.Validate() == nil || FromSimpleConfig(cfg).Validate() == nil {
			t.Errorf("accepted unusable base URL %q", raw)
		}
	}
	for _, bad := range []string{"localhost", "127.0.0.1:", ":65536", "localhost:-1"} {
		cfg := valid
		cfg.ListenAddr = bad
		if cfg.Validate() == nil || FromSimpleConfig(cfg).Validate() == nil {
			t.Errorf("accepted invalid local address %q", bad)
		}
		fc := FromSimpleConfig(valid)
		fc.Listeners.Restricted = []RestrictedListenerConfig{{Name: "team", Addr: bad}}
		if fc.Validate() == nil {
			t.Errorf("accepted invalid restricted address %q", bad)
		}
	}
}
