package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const callerKey = "synthetic-caller"
const providerKey = "synthetic-provider"

func request(t *testing.T, base, path, key, body string, want int, headers ...http.Header) []byte {
	t.Helper()
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	for _, h := range headers {
		for k := range h {
			req.Header.Set(k, h.Get(k))
		}
	}
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d: %.300s", method, path, resp.StatusCode, want, data)
	}
	return data
}

func TestEmbeddedGateway(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+providerKey {
			t.Error("unexpected route or provider credential")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var req struct {
			Model  string
			Stream bool
			Tier   string `json:"service_tier"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "fixture-model" {
			t.Errorf("expected resolved provider model, got %q, err %v", req.Model, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Tier == "priority" {
			t.Errorf("tier was unexpectedly upgraded to %q", req.Tier)
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: "+`{"id":"chatcmpl-test","object":"chat.completion.chunk","model":"fixture-model","choices":[{"index":0,"delta":{"role":"assistant","content":"fixture-answer"},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, "data: "+`{"id":"chatcmpl-test","object":"chat.completion.chunk","model":"fixture-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"chatcmpl-test","object":"chat.completion","model":"fixture-model","choices":[{"index":0,"message":{"role":"assistant","content":"fixture-answer"},"finish_reason":"stop"}]}`)
	}))
	t.Cleanup(backend.Close)
	routes := newRouteFixture(t)
	codex, seen := codexFixture(t, "gpt-5.4")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MANAGEMENT_PASSWORD", "")
	t.Setenv("HOME", dir)
	t.Setenv("WRITABLE_PATH", dir)
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "disabled.json"), []byte(`{"type":"codex","disabled":true,"priority":7,"websockets":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "free.json"), []byte(`{"type":"codex","plan_type":"free","access_token":"synthetic-file-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	sink := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(sink.Close)
	e, err := engine.StartFixture(t.Context(), dir, 8*time.Second, func(cfg *sdk.Config) {
		cfg.ProxyURL = sink.URL
		cfg.Models = sdk.ModelCatalogs{Catalog: sink.URL, CodexCatalog: sink.URL, DevinCatalog: sink.URL}
		cfg.OpenAICompatibility = []sdk.OpenAICompatibility{{
			Name: "fixture", BaseURL: backend.URL + "/v1", APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: providerKey, ProxyURL: "direct"}},
			Models: []sdk.OpenAICompatibilityModel{{Name: "fixture-model", Alias: "fixture-model"}},
		}}
		cfg.OpenAICompatibility = append(cfg.OpenAICompatibility, routes.config...)
		cfg.CodexKey = codex
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	accounts, err := e.Management.Credentials(t.Context())
	if err != nil || len(accounts) != 2 || accounts[0].Name != "disabled.json" || !accounts[0].Disabled || !accounts[0].WebSockets || accounts[0].Priority != 7 {
		t.Fatalf("unexpected management result: %d accounts, %v", len(accounts), err)
	}
	catalog, err := e.Management.Models(t.Context(), "free.json")
	if err != nil || len(catalog) == 0 || slices.Contains(catalog, "gpt-6.3-astra") {
		t.Fatalf("unexpected Free catalog: %v %v", catalog, err)
	}
	configFile := &config.FileConfig{
		StateDir:  t.TempDir(),
		Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", Embedded: true, PoolController: &config.PoolControllerConfig{Enabled: true}}},
		Clients: map[string]config.ClientConfig{
			"interrupt":  {Key: "interrupt-key", AllowWebSockets: true, RequestsPerDay: 6, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"continuity": {Key: "recovery-key", AllowWebSockets: true, RequestsPerDay: 12, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"caller":     {Key: callerKey, AllowThreadHeader: true, AllowWebSockets: true, MaxBodyBytes: 32 << 20, RequestsPerDay: 12, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"remote":     {Key: "remote-key", AllowWebSockets: true, Interactive: true, AllowDeviceHeader: true, AllowThreadHeader: true, TokensPerDay: 100_000, ProviderPins: map[string]string{"*": "openai-compatible-sample/"}},
			"ci":         {Key: "ci-key", Routes: []string{"messages"}, AllowedModels: &[]string{"ci-model"}, MaxOutputTokens: 24, CanonicalizeJSON: true},
			"blocked":    {Key: "restricted-key", ProviderPins: map[string]string{"*": "claude/"}},
		},
	}
	configFile.Upstreams["local"] = config.UpstreamConfig{Kind: "openai", URL: sink.URL + "/v1", StaticModels: []string{"local-model"}}
	configFile.Routes = []config.RouteRule{{Match: []string{"local-*"}, Upstream: "local"}, {Match: []string{"*"}, Upstream: "pool"}}
	configFile.Listeners.Local.MaxBodyBytes = 32 << 20
	configFile.ApplyDefaults()
	if err := configFile.Validate(); err != nil {
		t.Fatal(err)
	}
	rt, err := router.New(t.Context(), configFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.Default().Client = e.Client()
	pm, err := policy.NewManager(t.Context(), configFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	traffic := telemetry.NewStore(dir)
	cooldowns := proxy.NewCooldownTracker(nil)
	logFile, err := os.CreateTemp(dir, "gateway-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logFile.Close() })
	logger := slog.New(slog.NewTextHandler(logFile, nil))
	gw, err := proxy.NewGateway(proxy.GatewayOptions{Config: configFile, Router: rt, Policies: pm, RequireAuth: true, Restricted: true, Telemetry: traffic, Cooldowns: cooldowns, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(gw)
	t.Cleanup(front.Close)
	request(t, front.URL, "/v1/models", "invalid", "", 401)
	request(t, front.URL, "/v1/chat/completions", "restricted-key", `{"model":"fixture-model","messages":[]}`, 403)
	if rec := traffic.Records()[0]; rec.Status != "refused" || rec.Reason != "policy" || rec.Attempts != 0 || rec.Failovers != 0 || len(rec.RouteAttempts) != 0 {
		t.Fatalf("ineligible provider recorded a phantom attempt: %+v", rec)
	}
	if !bytes.Contains(request(t, front.URL, "/v1/models", callerKey, "", 200), []byte("fixture-model")) {
		t.Fatal("fixture model not registered")
	}
	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"fixture-model","messages":[{"role":"user","content":"fixture"}],"service_tier":"default","stream":%t}`, stream)
		out := request(t, front.URL, "/v1/chat/completions", callerKey, body, 200)
		if !bytes.Contains(out, []byte("fixture-answer")) || stream != bytes.Contains(out, []byte("[DONE]")) {
			t.Fatalf("unexpected response stream=%t: %.300s", stream, out)
		}
	}
	before := len(traffic.Records())
	ws := responsesSocket(t, front.URL)
	completed := sendTurn(t, ws, []byte(`{"type":"response.create","model":"fixture-model","input":[{"role":"user","content":"fixture"}]}`))
	if !bytes.Contains(completed, []byte("fixture-answer")) {
		t.Fatalf("missing answer: %.300s", completed)
	}
	awaitRecords(t, traffic, before+1)
	if calls.Load() != 3 {
		t.Fatalf("unexpected provider calls %d", calls.Load())
	}
	t.Run("transport", func(t *testing.T) {
		checkHistory(t, front.URL, "gpt-5.4", seen, traffic)
		_, _, ledger := pm.Snapshot()
		if got := ledger.Clients["caller"].Requests; got != 7 {
			t.Fatalf("got %d requests, want seven distinct turns", got)
		}
	})
	t.Run("continuation", func(t *testing.T) {
		checkContinuation(t, front.URL, seen, traffic)
		logs, err := os.ReadFile(logFile.Name())
		if err != nil || !bytes.Contains(logs, []byte("responses_invalid_request field=input code_source=other continuation=true prior_event=false output_seen=false")) {
			t.Fatalf("missing redacted continuation diagnostics: %v", err)
		}
		_, _, ledger := pm.Snapshot()
		if client := ledger.Clients["continuity"]; client.Requests != 10 || client.Active != 0 {
			t.Fatalf("unexpected recovery accounting %+v", client)
		}
	})
	t.Run("interrupt", func(t *testing.T) {
		checkInterrupts(t, front.URL, seen, traffic)
		_, _, ledger := pm.Snapshot()
		if client := ledger.Clients["interrupt"]; client.Requests != 6 || client.Active != 0 {
			t.Fatalf("unexpected interrupt accounting %+v", client)
		}
	})
	t.Run("routes", func(t *testing.T) { routes.check(t, front.URL, traffic, pm, cooldowns) })
	t.Run("file-account", func(t *testing.T) {
		checkFileAccount(t, e, front.URL, accounts[1], catalog, pm, traffic, rt, configFile.Routes)
	})
	if err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		for _, marker := range []string{"secret-provider-marker", "synthetic-private-prompt", "first-answer", "history-end", "fixture-answer", "fixture-attempt", "private-response", "raw-session", "resp_test", "msg_test", "unauthorized detail", callerKey} {
			if bytes.Contains(raw, []byte(marker)) {
				t.Errorf("private content persisted in %s", entry.Name())
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
func responsesSocket(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	return dialSocket(t, base, callerKey, "raw-session")
}

func dialSocket(t *testing.T, base, key, session string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/responses", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + key}, "X-Loom-Thread-Id": {session}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func sendTurn(t *testing.T, ws *websocket.Conn, payload []byte) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var event struct{ Type string }
		if err = json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "error" || event.Type == "response.failed" {
			t.Fatalf("response failed: %.300s", data)
		}
		if event.Type == "response.completed" {
			return data
		}
	}
}
