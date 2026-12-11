package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestMultiClientWebSocketClaudeGeminiAndTelemetry(t *testing.T) {
	var seenModel string
	var seenClaudeBeta string
	var seenGeminiPath string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.URL.Path == "/v1/responses" {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer func() { _ = c.CloseNow() }()
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, []byte(`{"type":"response.completed","echo":`+string(msg)+`,"response":{"usage":{"input_tokens":100,"output_tokens":40}}}`))
			_ = c.Close(websocket.StatusNormalClosure, "done")
			return
		}

		switch {
		case r.URL.Path == "/v1/messages/count_tokens":
			seenClaudeBeta = r.Header.Get("anthropic-beta")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"input_tokens":42}`)
		case strings.HasPrefix(r.URL.Path, "/v1beta/models/"):
			seenGeminiPath = r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`)
		case r.URL.Path == "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			var obj map[string]any
			_ = json.Unmarshal(body, &obj)
			seenModel, _ = obj["model"].(string)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":200,"completion_tokens":50,"prompt_tokens_details":{"cached_tokens":120}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	appModels := []string{"gpt-6.2-sol", "gemini-4-neon-xhigh"}
	fc := &config.FileConfig{
		Version:  1,
		StateDir: t.TempDir(),
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:0", RequireAuth: true},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: upstream.URL},
		},
		Routes: []config.RouteRule{
			{Match: []string{"*"}, Upstream: "cliproxy"},
		},
		Clients: map[string]config.ClientConfig{
			"personal": {
				Key:               "personal-key-001",
				Interactive:       true,
				AllowWebSockets:   true,
				AllowDeviceHeader: true,
				AllowThreadHeader: true,
			},
			"app": {
				Key:                  "app-key-002",
				Interactive:          false,
				AllowWebSockets:      false,
				Routes:               []string{"models", "responses", "chat"},
				AllowedModels:        &appModels,
				ForbidModelSubstring: []string{"claude", "anthropic"},
				ProviderPins:         map[string]string{"gpt-*": "switchboard-office-codex/"},
				CanonicalizeJSON:     true,
			},
		},
	}
	fc.ApplyDefaults()

	rtr, err := router.New(context.Background(), fc, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := policy.NewManager(context.Background(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(fc.StateDir)
	srv, err := NewGateway(GatewayOptions{
		Config:      fc,
		Router:      rtr,
		Policies:    mgr,
		Cooldowns:   NewPersistentCooldownTracker(fc.StateDir, nil),
		Telemetry:   tel,
		RequireAuth: true,
		Restricted:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	gw := httptest.NewServer(srv)
	defer gw.Close()

	// After a WebSocket client hangs up, its handler still settles the ledger and records
	// the request, and both are written to the state directory. Wait for that to finish,
	// so nothing is still writing there when the test's temp directory is removed.
	t.Cleanup(func() {
		settled := func() bool {
			if mgr.ActiveRequests() > 0 {
				return false
			}
			for _, rec := range tel.Records() {
				if rec.Transport == "websocket" && rec.Status != "refused" {
					return true
				}
			}
			return false
		}
		deadline := time.Now().Add(2 * time.Second)
		for !settled() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	})

	// 1. App client sees only its exact allowlist on /v1/models
	req, _ := http.NewRequest(http.MethodGet, gw.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer app-key-002")
	resp, err := gw.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("app models: status=%d err=%v", resp.StatusCode, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "gpt-6.2-sol") || !strings.Contains(string(body), "gemini-4-neon-xhigh") {
		t.Fatalf("unexpected app models: %s", body)
	}

	// 2. App client cannot hit /v1/messages (404) or Claude models (403)
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(`{"model":"claude-opus-5-5"}`))
	req.Header.Set("Authorization", "Bearer app-key-002")
	resp, _ = gw.Client().Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("app /v1/messages = %d, want 404", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"claude-opus-5-5"}`))
	req.Header.Set("Authorization", "Bearer app-key-002")
	resp, _ = gw.Client().Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("app claude model = %d, want 403", resp.StatusCode)
	}

	// 3. App client allowed model gets provider-pinned and records telemetry tokens
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-6.2-sol"}`))
	req.Header.Set("Authorization", "Bearer app-key-002")
	resp, err = gw.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("app allowed chat: %d %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if seenModel != "switchboard-office-codex/gpt-6.2-sol" {
		t.Fatalf("expected provider-pinned model, got %q", seenModel)
	}

	// 4. Personal client Claude count_tokens with ?beta=true and anthropic-beta header
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/messages/count_tokens?beta=true", strings.NewReader(`{"model":"claude-opus-5-5"}`))
	req.Header.Set("x-api-key", "personal-key-001")
	req.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	req.Header.Set("X-Loom-Thread-Id", "thread-123")
	req.Header.Set("X-Conduit-Device", "macbook-air")
	resp, err = gw.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("personal count_tokens: %d %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if seenClaudeBeta != "prompt-caching-2024-07-31" {
		t.Fatalf("anthropic-beta not forwarded: %q", seenClaudeBeta)
	}

	// 5. Personal client Gemini /v1beta route with x-goog-api-key
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse", strings.NewReader(`{}`))
	req.Header.Set("x-goog-api-key", "personal-key-001")
	resp, err = gw.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("personal gemini: %d %v", resp.StatusCode, err)
	}
	_ = resp.Body.Close()
	if seenGeminiPath != "/v1beta/models/gemini-4-neon:streamGenerateContent?alt=sse" {
		t.Fatalf("gemini path = %q", seenGeminiPath)
	}

	// 6. Personal client Responses WebSocket works; app client WebSocket gets 403
	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/responses"
	_, appWSResp, appWSErr := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer app-key-002"}},
	})
	if appWSErr == nil || appWSResp == nil || appWSResp.StatusCode != 403 {
		t.Fatalf("expected app WS 403, got resp=%v err=%v", appWSResp, appWSErr)
	}

	wsConn, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer personal-key-001"}},
	})
	if err != nil {
		t.Fatalf("personal WS dial: %v", err)
	}
	if err := wsConn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatal(err)
	}
	_, reply, err := wsConn.Read(context.Background())
	if err != nil || !strings.Contains(string(reply), `"type":"response.completed"`) {
		t.Fatalf("personal WS reply = %q err=%v", reply, err)
	}
	_ = wsConn.Close(websocket.StatusNormalClosure, "ok")

	// 7. Telemetry captured token usage, device, and hashed thread without raw thread ID
	recs := tel.Records()
	if len(recs) < 4 {
		t.Fatalf("expected >=4 telemetry records, got %d", len(recs))
	}
	foundPinned := false
	foundDevice := false
	for _, r := range recs {
		if r.Model == "gpt-6.2-sol" && r.InputTokens != nil && *r.InputTokens == 200 && r.CacheReadTokens != nil && *r.CacheReadTokens == 120 {
			foundPinned = true
		}
		if r.Device == "macbook-air" && strings.HasPrefix(r.ThreadKey, "th_") && !strings.Contains(r.ThreadKey, "thread-123") {
			foundDevice = true
		}
	}
	if !foundPinned {
		t.Fatalf("missing token-captured app request in telemetry: %+v", recs)
	}
	if !foundDevice {
		t.Fatalf("missing device/hashed thread attribution in telemetry: %+v", recs)
	}
}
