package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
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
	claude := newClaudeFixture(t)
	codex, seen := codexFixture(t, "gpt-5.4")
	limits, elsewhere, limitTurns := limitFixture(t)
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
		// Keep the general catalog on its official setting for Claude discovery.
		// The rejecting proxy above blocks the SDK's background downloads.
		cfg.Models = sdk.ModelCatalogs{CodexCatalog: sink.URL, DevinCatalog: sink.URL}
		cfg.OpenAICompatibility = []sdk.OpenAICompatibility{{
			Name: "fixture", BaseURL: backend.URL + "/v1", APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: providerKey, ProxyURL: "direct"}},
			Models: []sdk.OpenAICompatibilityModel{{Name: "fixture-model", Alias: "fixture-model"}},
		}}
		cfg.OpenAICompatibility = append(append(cfg.OpenAICompatibility, routes.config...), elsewhere)
		cfg.CodexKey = append(codex, limits...)
		if cfg.TLSHandshakeTimeoutSeconds <= 0 || cfg.TLSHandshakeTimeoutSeconds > 30 {
			t.Errorf("a provider that never finishes TLS would hold a request for %ds", cfg.TLSHandshakeTimeoutSeconds)
		}
	}, claude.wrap)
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
	// The rejecting proxy keeps this check from reaching anybody. The pool has to see that
	// in the SDK's own answer, or it would back off from a provider that was never asked.
	var down *pool.UnavailableError
	if _, err := e.Management.Usage(t.Context(), accounts[1]); !errors.As(err, &down) || !down.Unreached {
		t.Fatalf("usage check without a network: %v", err)
	}
	configFile := &config.FileConfig{
		StateDir:  t.TempDir(),
		Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", Embedded: true, PoolController: &config.PoolControllerConfig{Enabled: true}}},
		Clients: map[string]config.ClientConfig{
			"previews":   {Key: "preview-key", AllowWebSockets: true, CompressToolImages: true, MaxBodyBytes: 128 << 20, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"interrupt":  {Key: "interrupt-key", AllowWebSockets: true, RequestsPerDay: 6, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"continuity": {Key: "recovery-key", AllowWebSockets: true, RequestsPerDay: 12, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"limits":     {Key: "limit-key", AllowWebSockets: true, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"rotation":   {Key: "rotation-key", AllowWebSockets: true, RequestsPerDay: 5, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"caller":     {Key: callerKey, AllowThreadHeader: true, AllowWebSockets: true, MaxBodyBytes: 32 << 20, RequestsPerDay: 12, ProviderPins: map[string]string{"gpt-*": "codex/"}},
			"remote":     {Key: "remote-key", AllowWebSockets: true, Interactive: true, AllowDeviceHeader: true, AllowThreadHeader: true, TokensPerDay: 100_000, ProviderPins: map[string]string{"*": "openai-compatible-sample/"}},
			"ci":         {Key: "ci-key", Routes: []string{"messages"}, AllowedModels: &[]string{"ci-model"}, MaxOutputTokens: 24, CanonicalizeJSON: true},
			"blocked":    {Key: "restricted-key", ProviderPins: map[string]string{"*": "claude/"}},
		},
	}
	configFile.Upstreams["local"] = config.UpstreamConfig{Kind: "openai", URL: sink.URL + "/v1", StaticModels: []string{"local-model"}}
	configFile.Routes = []config.RouteRule{{Match: []string{"local-*"}, Upstream: "local"}, {Match: []string{"*"}, Upstream: "pool"}}
	configFile.Listeners.Local.MaxBodyBytes = 128 << 20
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
	var elapsed atomic.Int64
	now := time.Now()
	cooldowns := proxy.NewCooldownTracker(func() time.Time { return now.Add(time.Duration(elapsed.Load())) })
	logFile, err := os.CreateTemp(dir, "gateway-*.log")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { logFile.Close() })
	logger := slog.New(slog.NewTextHandler(logFile, nil))
	gw, err := proxy.NewGateway(proxy.GatewayOptions{Config: configFile, Router: rt, Policies: pm, MustMove: e.MustMove, RequireAuth: true, Restricted: true, Telemetry: traffic, Cooldowns: cooldowns, Logger: logger})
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
		if client := ledger.Clients["continuity"]; client.Requests != 12 || client.Active != 0 {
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
	t.Run("rotation", func(t *testing.T) {
		defer elapsed.Store(0)
		checkSocketRotation(t, front.URL, seen, traffic, func(d time.Duration) { elapsed.Store(int64(d)) })
		_, _, ledger := pm.Snapshot()
		if client := ledger.Clients["rotation"]; client.Requests != 5 || client.Active != 0 {
			t.Fatalf("rotation charged an unsent turn: %+v", client)
		}
	})
	t.Run("limits", func(t *testing.T) { checkLimits(t, front.URL, limitTurns, traffic, cooldowns) })
	t.Run("two-conversations", func(t *testing.T) { checkTwoConversations(t, front.URL, limitTurns, traffic) })
	t.Run("routes", func(t *testing.T) { routes.check(t, front.URL, traffic, pm, cooldowns) })
	t.Run("previews", func(t *testing.T) { checkPreviews(t, front.URL, seen) })
	t.Run("file-account", func(t *testing.T) {
		checkFileAccount(t, e, front.URL, accounts[1], catalog, pm, traffic, rt, configFile.Routes)
	})
	t.Run("ended-window", func(t *testing.T) {
		model := ""
		for _, id := range catalog {
			if strings.HasPrefix(id, "gpt-") && id != "gpt-5.4" {
				model = id
				break
			}
		}
		checkEndedWindow(t, e, accounts[1], model)
	})
	t.Run("claude", func(t *testing.T) {
		claude.check(t, e, front.URL, traffic)
	})
	t.Run("archive", func(t *testing.T) {
		// Seed the cached identity only. The real SDK manages the temporary
		// file and catalog, and no usage request leaves the fixture.
		state := t.TempDir()
		if err := os.Mkdir(filepath.Join(state, "state"), 0700); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(pool.PoolSnapshot{Accounts: []pool.AccountStatus{{
			ID: "free.json", Name: "free.json", Provider: pool.ProviderCodex, AuthIndex: accounts[1].AuthIndex,
		}}})
		if err := os.WriteFile(filepath.Join(state, "state", "status.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		c := pool.NewController(e.Management, pool.DefaultPolicySettings(), state, false, nil, nil)
		e.BindPool(c)
		for _, archive := range []bool{true, false} {
			if _, err := c.SetArchived(t.Context(), "free.json", archive); err != nil {
				t.Fatalf("archive=%t: %v", archive, err)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "free.json"))
			var stored struct {
				Disabled bool
				Token    string `json:"access_token"`
			}
			if err != nil || json.Unmarshal(raw, &stored) != nil || stored.Disabled != archive || stored.Token == "" {
				t.Fatalf("archive=%t did not preserve the sign-in and persist its status", archive)
			}
			if archive {
				if err := c.RunPass(t.Context(), true); err != nil {
					t.Fatal(err)
				}
				snap := c.Snapshot()
				if len(snap.Accounts) != 0 || len(snap.ArchivedAccounts) != 1 || snap.ArchivedAccounts[0].Name != "free.json" {
					t.Fatal("unrelated disabled credential was adopted or the archive was lost")
				}
			} else if models, err := e.Management.Models(t.Context(), "free.json"); err != nil || len(models) == 0 {
				t.Fatal("restored credential did not regain its model catalog")
			}
		}
		// An external controller must replace the old routing policy before
		// enabling a sign-in. Exercise that sequence on the actual v8 handlers.
		external := pool.NewController(e.Management, pool.DefaultPolicySettings(), state, false, nil, nil)
		for _, archive := range []bool{true, false} {
			if _, err := external.SetArchived(t.Context(), "free.json", archive); err != nil {
				t.Fatalf("external archive=%t: %v", archive, err)
			}
		}
		if models, err := e.Management.Models(t.Context(), "free.json"); err != nil || len(models) != 0 {
			t.Fatalf("restored credential not held before policy reconciliation: %d models, %v", len(models), err)
		}
		clear := []string{}
		if err := e.Management.Patch(t.Context(), pool.CredentialPatch{Name: "free.json", ExcludedModels: &clear}); err != nil {
			t.Fatal(err)
		}
		if models, err := e.Management.Models(t.Context(), "free.json"); err != nil || len(models) == 0 {
			t.Fatal("clearing restore exclusions did not republish the catalog")
		}
	})
	// A used up account stays on hold inside the SDK until the date its limit would have reset.
	// A banked reset ends that limit early, so the hold has to go with it.
	t.Run("a banked reset lifts the hold", func(t *testing.T) {
		account := func() pool.Credential {
			t.Helper()
			accounts, err := e.Management.Credentials(t.Context())
			i := slices.IndexFunc(accounts, func(c pool.Credential) bool { return c.Name == "free.json" })
			if err != nil || i < 0 {
				t.Fatalf("no account to hold: %v", err)
			}
			return accounts[i]
		}
		until := time.Now().UTC().Add(90 * time.Hour)
		limit := auth.QuotaState{Exceeded: true, Reason: "quota", NextRecoverAt: until}
		if _, ok, err := e.FixtureManager().Modify(auth.WithSkipPersist(t.Context()), "free.json", 0, func(a *auth.Auth) error {
			a.Status, a.Unavailable, a.NextRetryAfter, a.Quota = auth.StatusError, true, until, limit
			a.ModelStates = map[string]*auth.ModelState{catalog[0]: {Status: auth.StatusError, Unavailable: true, NextRetryAfter: until, Quota: limit}}
			return nil
		}); !ok || err != nil {
			t.Fatalf("could not hold the account: %v", err)
		}
		held := account()
		if len(held.Cooldowns) == 0 || !held.ProxyUnavailable {
			t.Fatalf("the limit left no hold: %+v", held)
		}
		if err := e.Management.ClearCooldown(t.Context(), held); err != nil {
			t.Fatal(err)
		}
		if still := account(); len(still.Cooldowns) != 0 || still.ProxyUnavailable {
			t.Errorf("still on hold: %+v", still)
		}
		if err := e.Management.ClearCooldown(t.Context(), pool.Credential{AuthIndex: "nobody"}); err == nil {
			t.Error("lifted the hold of an account that does not exist")
		}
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
