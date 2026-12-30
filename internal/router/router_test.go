package router

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestMultiUpstreamRoutingAndURLBuilders(t *testing.T) {
	fc := &config.FileConfig{
		Version: 1,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:8317"},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
			"ollama":   {Kind: "ollama", URL: "http://127.0.0.1:11434/v1"},
		},
		Routes: []config.RouteRule{
			{Match: []string{"claude-*", "gpt-*", "gemini-*"}, Upstream: "cliproxy"},
			{Match: []string{"*"}, Upstream: "ollama"},
		},
	}
	fc.ApplyDefaults()

	r, err := New(context.Background(), fc, nil)
	if err != nil {
		t.Fatalf("New router: %v", err)
	}

	u1, err := r.Resolve("claude-opus-5-5")
	if err != nil || u1.Name != "cliproxy" {
		t.Fatalf("claude route = %v, %v", u1, err)
	}
	if got := u1.V1URL("/messages"); got != "http://127.0.0.1:8316/v1/messages" {
		t.Fatalf("cliproxy V1URL = %q", got)
	}
	if got := u1.WebSocketURL("/responses"); got != "ws://127.0.0.1:8316/v1/responses" {
		t.Fatalf("cliproxy WebSocketURL = %q", got)
	}
	if got := u1.RootURL("/v1beta/models/gemini-4-neon:generateContent"); got != "http://127.0.0.1:8316/v1beta/models/gemini-4-neon:generateContent" {
		t.Fatalf("cliproxy RootURL = %q", got)
	}

	u2, err := r.Resolve("qwen2.5-coder:32b")
	if err != nil || u2.Name != "ollama" {
		t.Fatalf("ollama route = %v, %v", u2, err)
	}
	if got := u2.V1URL("/chat/completions"); got != "http://127.0.0.1:11434/v1/chat/completions" {
		t.Fatalf("ollama V1URL = %q", got)
	}
	if got := u2.RootURL("/healthz"); got != "http://127.0.0.1:11434/healthz" {
		t.Fatalf("ollama RootURL = %q", got)
	}
}

// A slow answer gets ten minutes. A server that never finishes connecting does not.
func TestWaitForAnAnswerIsNotTheWaitToConnect(t *testing.T) {
	r, err := New(t.Context(), &config.FileConfig{Upstreams: map[string]config.UpstreamConfig{"ollama": {Kind: "ollama", URL: "http://127.0.0.1:1/v1"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	up, _ := r.Get("ollama")
	tr := up.Client.Transport.(*http.Transport)
	if tr.ResponseHeaderTimeout != 10*time.Minute || tr.TLSHandshakeTimeout <= 0 || tr.TLSHandshakeTimeout > 10*time.Second || tr.DialContext == nil {
		t.Fatalf("answer %s, handshake %s", tr.ResponseHeaderTimeout, tr.TLSHandshakeTimeout)
	}
	start := time.Now()
	if resp, err := up.Client.Get("http://127.0.0.1:1/v1/models"); err == nil {
		resp.Body.Close()
		t.Fatal("reached a server that is not there")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("a dead server took %s", took)
	}
}

func TestURLBuildersKeepEscapedPrefix(t *testing.T) {
	const prefix = "https://localhost/tenant%2Fwest%3F1"
	fc := &config.FileConfig{Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", URL: prefix + "/v1/"}}}
	r, err := New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	up := r.Default()
	if got := up.RootURL("/v1beta/models/sample:generateContent"); got != prefix+"/v1beta/models/sample:generateContent" {
		t.Fatalf("wrong Gemini base path: %s", got)
	}
	if got := up.V1URL("messages"); got != prefix+"/v1/messages" {
		t.Fatalf("wrong Messages base path: %s", got)
	}
}
