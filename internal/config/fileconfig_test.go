package config

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestLoadFileAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlText := `
version: 1
state_dir: ` + strconv.Quote(dir) + `
listeners:
  local:
    addr: "127.0.0.1:8317"
    cors:
      allowed_origins:
        - "http://localhost:3000"
  control:
    addr: "127.0.0.1:8318"
  restricted:
    - name: "tailnet"
      addr: "127.0.0.1:8321"
timeouts:
  response_header: 45s
  stream_idle: 10m
upstreams:
  cliproxy:
    kind: cliproxyapi
    url: "http://127.0.0.1:8316/v1"
  ollama:
    kind: ollama
    url: "http://127.0.0.1:11434/v1"
routes:
  - match: ["claude-*", "gpt-*"]
    upstream: cliproxy
  - match: ["*"]
    upstream: ollama
resources:
  max_concurrent: 10
  interactive_reserved: 3
clients:
  personal:
    key: "env:TEST_PERSONAL_KEY"
    interactive: true
    allow_websockets: true
  app-client:
    key: "env:TEST_APP_KEY"
    allow_websockets: false
    routes: ["models", "responses", "chat"]
    allowed_models: ["gpt-6.2-sol"]
    forbid_model_substrings: ["claude", "anthropic"]
    credits: preserve
    requests_per_day: 200
`
	if err := os.WriteFile(cfgPath, []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
	fc, err := LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if fc.Timeouts.ResponseHeader.Duration != 45*time.Second {
		t.Fatalf("ResponseHeader = %v", fc.Timeouts.ResponseHeader.Duration)
	}
	if fc.Timeouts.StreamIdle.Duration != 10*time.Minute {
		t.Fatalf("StreamIdle = %v", fc.Timeouts.StreamIdle.Duration)
	}
	if len(fc.Upstreams) != 2 || len(fc.Routes) != 2 || len(fc.Clients) != 2 {
		t.Fatalf("unexpected counts: upstreams=%d routes=%d clients=%d", len(fc.Upstreams), len(fc.Routes), len(fc.Clients))
	}
	if !fc.Listeners.Control.DashboardEnabled() {
		t.Fatal("expected dashboard enabled by default")
	}

	// Reject reserved > max_concurrent
	fc.Resources.InteractiveReserved = 12
	if err := fc.Validate(); err == nil {
		t.Fatal("expected error when interactive_reserved > max_concurrent")
	}
}

func TestPoolControllerFailClosedDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONDUIT_STATE_DIR", dir)
	cfgPath := filepath.Join(dir, "minimal.yaml")
	yamlText := `
version: 1
upstreams:
  cliproxy:
    kind: cliproxyapi
    url: "http://127.0.0.1:8316"
    pool_controller:
      enabled: true
      credit_models: []
`
	if err := os.WriteFile(cfgPath, []byte(yamlText), 0o600); err != nil {
		t.Fatal(err)
	}
	fc, err := LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if fc.StateDir != dir {
		t.Fatalf("expected StateDir default %q, got %q", dir, fc.StateDir)
	}
	pc := fc.Upstreams["cliproxy"].PoolController
	if !pc.RequireClaudeExtraUsageDisabled() {
		t.Fatal("omitted claude_require_extra_usage_disabled must default fail-closed (true)")
	}
	if !pc.ResetWindowAlerts() {
		t.Fatal("omitted reset_window_alerts must default true")
	}
	if pc.UseBankedResets {
		t.Fatal("omitted use_banked_resets must leave them to their owner")
	}
	for minutes, ok := range map[int]bool{0: true, 4: false, 5: true, 2880: true, 2881: false, -5: false} {
		pc.BankedResetLeadMinutes = minutes
		if err := fc.Validate(); (err == nil) != ok {
			t.Fatalf("banked_reset_lead_minutes %d: %v", minutes, err)
		}
	}
	pc.BankedResetLeadMinutes = 0
	if pc.CreditModels == nil || len(*pc.CreditModels) != 0 {
		t.Fatalf("explicit empty credit_models must be preserved, got %#v", pc.CreditModels)
	}

	// Duplicate restricted listener names rejected
	fc.Listeners.Restricted = []RestrictedListenerConfig{
		{Name: "dup", Addr: "127.0.0.1:8321"},
		{Name: "dup", Addr: "127.0.0.1:8322"},
	}
	if err := fc.Validate(); err == nil {
		t.Fatal("expected error for duplicate restricted listener name")
	}
}

func TestEmbeddedConfig(t *testing.T) {
	dir := t.TempDir()
	embedded := UpstreamConfig{Kind: "cliproxyapi", Embedded: true, PoolController: &PoolControllerConfig{Enabled: true}}
	newConfig := func() *FileConfig {
		fc := &FileConfig{StateDir: dir, Upstreams: map[string]UpstreamConfig{"pool": embedded}}
		fc.ApplyDefaults()
		return fc
	}
	fc := newConfig()
	if err := fc.Validate(); err != nil || fc.Upstreams["pool"].AuthDir != filepath.Join(dir, "accounts") {
		t.Fatalf("bad defaults: %v", err)
	}
	for _, change := range []func(*UpstreamConfig){
		func(u *UpstreamConfig) { u.Managed = true },
		func(u *UpstreamConfig) { u.Config = "engine.yaml" },
		func(u *UpstreamConfig) { u.Kind = "openai" },
		func(u *UpstreamConfig) { u.APIKey = "dummy" },
		func(u *UpstreamConfig) { u.ManagementKey = "dummy" },
		func(u *UpstreamConfig) { u.URL = "http://127.0.0.1:8316" },
		func(u *UpstreamConfig) { u.PoolController = nil },
		func(u *UpstreamConfig) { u.Args = []string{"--config=other"} },
	} {
		fc := newConfig()
		u := fc.Upstreams["pool"]
		change(&u)
		fc.Upstreams["pool"] = u
		if fc.Validate() == nil {
			t.Errorf("unexpected embedded settings accepted: %+v", u)
		}
	}
	fc.Upstreams["second"] = fc.Upstreams["pool"]
	if fc.Validate() == nil {
		t.Fatal("multiple engines accepted")
	}
	fc = newConfig()
	fc.Listeners.Local.Addr = ":8317"
	if fc.Validate() == nil {
		t.Fatal("unauthenticated public gateway accepted")
	}
	fc.Listeners.Local.RequireAuth = true
	if err := fc.Validate(); err != nil {
		t.Fatal(err)
	}
	fc.Listeners.Control.Addr = "0.0.0.0:8318"
	if fc.Validate() == nil {
		t.Fatal("unprotected remote control accepted")
	}
}

func TestRejectIgnoredPoolControllers(t *testing.T) {
	up := UpstreamConfig{Kind: "cliproxyapi", URL: "http://localhost:8316", PoolController: &PoolControllerConfig{Enabled: true}}
	fc := FileConfig{Upstreams: map[string]UpstreamConfig{"one": up, "two": up}}
	fc.ApplyDefaults()
	if fc.Validate() == nil {
		t.Fatal("second controller would be silently ignored")
	}
	delete(fc.Upstreams, "two")
	up.Kind = "openai"
	fc.Upstreams["one"] = up
	if fc.Validate() == nil {
		t.Fatal("controller on unsupported upstream would be silently ignored")
	}
}

func TestIntegerTimeoutsAndBodyLimitValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	load := func(extra string) (*FileConfig, error) {
		text := "upstreams: {fixture: {kind: openai, url: 'http://127.0.0.1:1'}}\n" + extra + "\n"
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadFile(path)
	}
	if cfg, err := load("timeouts: {stream_idle: 45}"); err != nil || cfg.Timeouts.StreamIdle.Duration != 45*time.Second {
		t.Errorf("integer duration: %v", err)
	}
	for _, bad := range []string{"timeouts: {stream_idle: 9223372036854775807}", "listeners: {local: {max_body_bytes: -1}}", "clients: {app: {max_body_bytes: -1}}"} {
		if _, err := load(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
