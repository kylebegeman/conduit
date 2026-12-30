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
	"github.com/kylebegeman/conduit/internal/pool"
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

	appModels := []string{"gpt-6.2-sol", "gemini-4-neon-xhigh", "claude-forbidden"}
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
	if !strings.Contains(string(body), "gpt-6.2-sol") || !strings.Contains(string(body), "gemini-4-neon-xhigh") || strings.Contains(string(body), "claude-forbidden") {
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
	// A record is written after the client has its answer.
	for deadline := time.Now().Add(5 * time.Second); len(tel.Records()) < 7 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	recs := tel.Records()
	if len(recs) != 7 {
		t.Fatalf("expected 7 telemetry records, got %d", len(recs))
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

func TestDefaultClientNotBypassedSmallTokenBudgetCreditsPreserveAndStreamIdle(t *testing.T) {
	var seenGeminiKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"gpt-6-luna"},{"id":"claude-opus-5-5"}]}`)
		case strings.HasPrefix(r.URL.Path, "/v1beta/models/"):
			seenGeminiKey = r.Header.Get("x-goog-api-key")
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":50,"cachedContentTokenCount":20}}`)
		case r.URL.Path == "/v1/chat/completions":
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "stall-stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				if fl, ok := w.(http.Flusher); ok {
					_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
					fl.Flush()
				}
				<-r.Context().Done()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	// Mock CLIProxyAPI management returning a credit-only Codex account so gpt-6-luna is restricted.
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"codex-a.json","auth_index":"1","provider":"codex","email":"a@example.test"}]}`))
		case "/v8/management/credentials/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"gpt-6-luna"}]}`))
		case "/v8/management/requests/api-call":
			body := `{"plan_type":"pro","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":100,"reset_at":1999999999,"limit_window_seconds":18000},"secondary_window":{"used_percent":100,"reset_at":1999999999,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":25}}`
			resp, _ := json.Marshal(map[string]any{"status_code": 200, "body": body})
			_, _ = w.Write(resp)
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer mgmtSrv.Close()

	pnaOff := false
	fc := &config.FileConfig{
		Version:  1,
		StateDir: t.TempDir(),
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{
				Addr:          "127.0.0.1:0",
				RequireAuth:   false,
				DefaultClient: "local-user",
				CORS: config.CORSFileConfig{
					AllowedOrigins:      []string{"http://localhost:3000"},
					AllowPrivateNetwork: &pnaOff,
				},
			},
		},
		Timeouts: config.TimeoutsConfig{
			StreamIdle: config.Duration{Duration: 150 * time.Millisecond},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: upstream.URL, APIKey: "up-key-999"},
		},
		Clients: map[string]config.ClientConfig{
			"local-user": {
				Key:                  "local-secret",
				Interactive:          true,
				ForbidModelSubstring: []string{"claude"},
				Credits:              "preserve",
				TokensPerDay:         2000, // Small budget (< 100k) must still work!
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
	mgmt := pool.NewManagementClient(mgmtSrv.URL, "mgmt-k", mgmtSrv.Client())
	poolCtrl := pool.NewController(mgmt, pool.DefaultPolicySettings(), "", false, nil, nil)
	if err := poolCtrl.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore("")
	srv, err := NewGateway(GatewayOptions{
		Config:              fc,
		Router:              rtr,
		Policies:            mgr,
		Telemetry:           tel,
		Pool:                poolCtrl,
		AllowedOrigins:      fc.Listeners.Local.CORS.AllowedOrigins,
		AllowPrivateNetwork: fc.Listeners.Local.CORS.AllowPrivateNetwork,
		RequireAuth:         false,
	})
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(srv)
	defer gw.Close()

	// 1. Bogus bearer token MUST NOT bypass default_client's ForbidModelSubstring policy!
	req, _ := http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"claude-opus-5-5"}`))
	req.Header.Set("Authorization", "Bearer bogus-sdk-placeholder")
	resp, err := gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bogus bearer token bypassed default_client policy: got HTTP %d, want 403", resp.StatusCode)
	}

	// 2. /v1/models filters out ForbidModelSubstring matches for default_client
	req, _ = http.NewRequest(http.MethodGet, gw.URL+"/v1/models", nil)
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	modelsBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(modelsBody), "claude-opus-5-5") {
		t.Fatalf("forbidden model leaked in /v1/models: %s", modelsBody)
	}

	// 3. Credits="preserve" refuses credit-only pooled model gpt-6-luna with HTTP 429
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-6-luna"}`))
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(bodyBytes), "credits_preserve") {
		t.Fatalf("expected 429 credits_preserve for restricted model, got %d %s", resp.StatusCode, bodyBytes)
	}

	// 4. Small token budget (2000 tokens/day) succeeds on non-restricted model
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"other-model","messages":[]}`))
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("small token budget client failed on first request: HTTP %d", resp.StatusCode)
	}

	// 5. Gemini forwards x-goog-api-key and captures usageMetadata tokens
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1beta/models/gemini-4-flash:generateContent", strings.NewReader(`{}`))
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || seenGeminiKey != "up-key-999" {
		t.Fatalf("gemini status=%d key=%q", resp.StatusCode, seenGeminiKey)
	}

	// 6. AllowPrivateNetwork=false suppresses PNA header on preflight
	req, _ = http.NewRequest(http.MethodOptions, gw.URL+"/v1/chat/completions", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "" {
		t.Fatalf("expected PNA disabled, got header %q", got)
	}

	// 7. StreamIdle aborts stalled upstream SSE stream and releases concurrency lease
	req, _ = http.NewRequest(http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"model":"other-model","input":"stall-stream"}`))
	resp, err = gw.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr == nil {
		t.Fatal("expected read error on stalled stream aborted by StreamIdle")
	}
	deadline := time.Now().Add(time.Second)
	for mgr.ActiveRequests() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if mgr.ActiveRequests() != 0 {
		t.Fatalf("concurrency lease leaked after StreamIdle abort: active=%d", mgr.ActiveRequests())
	}
}

func TestWebSocketMultiTurnUsageAccumulationAndPolicyEnforcement(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		for i := 0; i < 2; i++ {
			typ, _, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, []byte(`{"type":"response.completed","response":{"usage":{"input_tokens":50,"output_tokens":20}}}`))
		}
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}))
	defer upstream.Close()

	allowed := []string{"gpt-5.4"}
	fc := &config.FileConfig{
		Version:  1,
		StateDir: t.TempDir(),
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{
				Addr:          "127.0.0.1:0",
				RequireAuth:   false,
				DefaultClient: "ws-user",
			},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: upstream.URL, APIKey: "k"},
		},
		Clients: map[string]config.ClientConfig{
			"ws-user": {
				Key:             "ws-key",
				AllowedModels:   &allowed,
				AllowWebSockets: true,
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
	tel := telemetry.NewStore("")
	srv, err := NewGateway(GatewayOptions{
		Config:      fc,
		Router:      rtr,
		Policies:    mgr,
		Telemetry:   tel,
		RequireAuth: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(srv)
	defer gw.Close()
	wsURL := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/responses"

	// 1. Multi-turn allowed WebSocket accumulates token usage and captures model
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4"}`)); err != nil {
			t.Fatalf("write turn %d: %v", i, err)
		}
		if _, _, err := c.Read(ctx); err != nil {
			t.Fatalf("read turn %d: %v", i, err)
		}
	}
	_, _, _ = c.Read(ctx) // observe server normal close
	_ = c.CloseNow()

	// 2. Disallowed model frame is rejected with StatusPolicyViolation
	c2, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws2: %v", err)
	}
	if err := c2.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"claude-opus-4-6"}`)); err != nil {
		t.Fatalf("write forbidden: %v", err)
	}
	_, _, readErr := c2.Read(ctx)
	_ = c2.CloseNow()
	if websocket.CloseStatus(readErr) != websocket.StatusPolicyViolation {
		t.Fatalf("expected StatusPolicyViolation on forbidden WS model, got err=%v (status=%v)", readErr, websocket.CloseStatus(readErr))
	}

	// Wait briefly for handler telemetry writes
	deadline := time.Now().Add(time.Second)
	for len(tel.Records()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	recs := tel.Records()
	if len(recs) < 2 {
		t.Fatalf("expected 2 websocket telemetry records, got %d", len(recs))
	}
	var sawSuccess, sawRefused bool
	for _, rec := range recs {
		if rec.Status == "success" {
			sawSuccess = true
			if rec.Model != "gpt-5.4" || rec.InputTokens == nil || *rec.InputTokens != 100 || rec.OutputTokens == nil || *rec.OutputTokens != 40 {
				t.Fatalf("unexpected multi-turn WS telemetry: %+v", rec)
			}
		}
		if rec.Status == "refused" && rec.Reason == "policy" {
			sawRefused = true
		}
	}
	if !sawSuccess || !sawRefused {
		t.Fatalf("expected both success and refused WS telemetry records, got %+v", recs)
	}
}

func TestExternalSocketSelectsRouteFromFirstFrame(t *testing.T) {
	wrong := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("contacted fallback before routing first frame")
		w.WriteHeader(400)
	}))
	defer wrong.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Session_id") != "" || r.Header.Get("Conversation_id") != "" {
			t.Error("passed session headers for a noninteractive client")
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		_, msg, err := c.Read(r.Context())
		if err != nil || !strings.Contains(string(msg), "local-test") {
			t.Errorf("first frame %s, %v", msg, err)
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed"}`))
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}))
	defer target.Close()
	fc := &config.FileConfig{StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{
		"default": {URL: wrong.URL}, "local": {URL: target.URL},
	}, Routes: []config.RouteRule{{Match: []string{"local-*"}, Upstream: "local"}, {Match: []string{"*"}, Upstream: "default"}},
		Clients: map[string]config.ClientConfig{"app": {Key: "fixture", AllowThreadHeader: true, AllowWebSockets: true}}}
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewGateway(GatewayOptions{Config: fc, Router: rt, Policies: pm, RequireAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(srv)
	defer gw.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(gw.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer fixture"}, "Session_id": {"session"}, "Conversation_id": {"conversation"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"local-test"}`)); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := conn.Read(ctx); err != nil || !strings.Contains(string(msg), "response.completed") {
		t.Fatalf("%s, %v", msg, err)
	}
}

func TestGeminiPolicyAndStreamSettlement(t *testing.T) {
	const failed = "event: error\r\ndata: {\"error\":{\"code\":400},\r\ndata: \"usageMetadata\":{\"promptTokenCount\":2,\"candidatesTokenCount\":3,\"totalTokenCount\":12}}\r\n\r\n"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, ":countTokens") {
			if string(data) != "{}" || r.URL.RawQuery != "" {
				t.Errorf("count request %s %s", r.URL, data)
			}
			_, _ = io.WriteString(w, `{"totalTokens":1}`)
			return
		}
		if r.URL.RawQuery != "alt=sse" || string(data) != `{"generationConfig":{"maxOutputTokens":5,"temperature":0.4}}` {
			t.Errorf("unexpected request %s %s", r.URL, data)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, failed)
	}))
	defer up.Close()
	fc := &config.FileConfig{StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{"default": {URL: up.URL}}, Clients: map[string]config.ClientConfig{"app": {Key: "fixture", TokensPerDay: 4000, MaxOutputTokens: 5}}}
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(fc.StateDir)
	srv, err := NewGateway(GatewayOptions{Config: fc, Router: rt, Policies: pm, Telemetry: tel, RequireAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	post := func(action, body string, duplicate bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1beta/models/gemini-local:"+action, strings.NewReader(body))
		req.Header.Set("X-Goog-Api-Key", "fixture")
		if duplicate {
			req.Header.Add("X-Goog-Api-Key", "fixture")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	const body = `{"generation_config":{"max_output_tokens":999,"temperature":0.4}}`
	w := post("streamGenerateContent?alt=sse&key=discard", body, false)
	if w.Code != 200 || w.Body.String() != failed {
		t.Fatalf("changed SSE %d %s", w.Code, w.Body)
	}
	rec := tel.Records()[0]
	_, _, ledger := pm.Snapshot()
	if rec.Status != "failed" || rec.OutputTokens == nil || *rec.OutputTokens != 10 || ledger.Clients["app"].Tokens != (&policy.Client{TokensPerDay: 4000, MaxOutputTokens: 5}).TokenReserve(len(`{"generationConfig":{"maxOutputTokens":5,"temperature":0.4}}`)) {
		t.Fatalf("incorrect failure settlement %+v %+v", rec, ledger)
	}
	if w = post("countTokens?key=discard", "{}", false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, bad := range []string{`{"generationConfig":{},"generation_config":{}}`, `{"generationConfig":{"maxOutputTokens":2,"max_output_tokens":900}}`, `{"model":"other"}`} {
		if w = post("generateContent", bad, false); w.Code != 400 {
			t.Fatalf("accepted %s", bad)
		}
	}
	if w = post("generateContent", body, true); w.Code != 401 {
		t.Fatal("accepted duplicate credentials")
	}
}

func TestEveryInferenceRouteChecksCredentialsBeforeDispatch(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("denied request reached upstream")
		w.WriteHeader(500)
	}))
	defer up.Close()
	fc := config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: up.URL, ClientAPIKey: "fixture"})
	rtr, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, restricted := range []bool{false, true} {
		srv, err := NewGateway(GatewayOptions{Config: fc, Router: rtr, Policies: mgr, RequireAuth: !restricted, Restricted: restricted})
		if err != nil {
			t.Fatal(err)
		}
		for _, route := range []string{
			"GET /v1/models", "GET /v1/responses", "POST /v1/responses", "POST /v1/chat/completions",
			"POST /v1/messages", "POST /v1/messages/count_tokens", "POST /v1beta/models/gemini-test:generateContent",
			"POST /v1beta/models/gemini-test:streamGenerateContent", "POST /v1beta/models/gemini-test:countTokens",
		} {
			method, path, _ := strings.Cut(route, " ")
			alt := "X-Api-Key"
			if strings.HasPrefix(path, "/v1beta/") {
				alt = "X-Goog-Api-Key"
			}
			for _, headers := range []http.Header{
				{}, {"Authorization": {"Bearer unknown"}},
				{"Authorization": {"Bearer fixture", "Bearer unknown"}},
				{alt: {"fixture", "unknown"}},
				{"Authorization": {"Bearer fixture"}, alt: {"unknown"}},
			} {
				req := httptest.NewRequest(method, path, strings.NewReader("{}"))
				req.Header = headers
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, req)
				if w.Code != http.StatusUnauthorized {
					t.Errorf("%s restricted=%v: got %d", route, restricted, w.Code)
				}
			}
		}
		for _, path := range []string{"/api/dashboard", "/api/v1/usage", "/v8/management/credentials"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Authorization", "Bearer fixture")
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Errorf("management route %s on inference listener", path)
			}
		}
	}
}
