// This nested module characterizes the SDK independently of the production gateway.
package cliproxy_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

const (
	callerKey   = "synthetic-conduit-caller"
	engineKey   = "synthetic-engine-key"
	providerKey = "synthetic-provider-key"
)

// Wrap only the fixture executors. A production Codex wrapper also needs to
// forward optional interfaces for session close, disconnects and interrupts.
type observedExecutor struct {
	auth.ProviderExecutor
	check func(*auth.Auth, executor.Request) error
}

func (e *observedExecutor) Unwrap() auth.ProviderExecutor { return e.ProviderExecutor }

func (e *observedExecutor) ForAPIKey() auth.ProviderExecutor {
	if scoped, ok := e.ProviderExecutor.(auth.APIKeyConfigExecutor); ok {
		return &observedExecutor{scoped.ForAPIKey(), e.check}
	}
	return e
}

func (e *observedExecutor) Execute(ctx context.Context, a *auth.Auth, r executor.Request, opts executor.Options) (executor.Response, error) {
	if err := e.check(a, r); err != nil {
		return executor.Response{}, err
	}
	return e.ProviderExecutor.Execute(ctx, a, r, opts)
}

func (e *observedExecutor) ExecuteStream(ctx context.Context, a *auth.Auth, r executor.Request, opts executor.Options) (*executor.StreamResult, error) {
	if err := e.check(a, r); err != nil {
		return nil, err
	}
	return e.ProviderExecutor.ExecuteStream(ctx, a, r, opts)
}

func startEmbedded(t *testing.T, target string, attempts *atomic.Int32, codex []sdk.CodexKey) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("WRITABLE_PATH", dir)
	t.Setenv("MANAGEMENT_PASSWORD", "")
	// Service.Run starts catalog and version refreshers. Send background
	// requests to a local rejecting proxy. Only the fixture uses direct HTTP.
	sink := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(sink.Close)
	managementKey := rand.Text()
	hash, err := bcrypt.GenerateFromPassword([]byte(managementKey), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &sdk.Config{
		SDKConfig:      sdk.SDKConfig{APIKeys: []string{engineKey}, ProxyURL: sink.URL},
		Host:           "127.0.0.1",
		AuthDir:        filepath.Join(dir, "auth"),
		Models:         sdk.ModelCatalogs{Catalog: sink.URL, CodexCatalog: sink.URL, DevinCatalog: sink.URL},
		CodexKey:       codex,
		CommercialMode: true,
		WebsocketAuth:  true,
		// Deliberately change a billable field after the wrapper runs.
		// This tests a risk when allowing user-defined SDK payload rules.
		Payload: sdk.PayloadConfig{Override: []sdk.PayloadRule{{
			Models: []sdk.PayloadModelRule{{Name: "fixture-model"}},
			Params: map[string]any{"service_tier": "priority"},
		}}},
		RemoteManagement: sdk.RemoteManagement{
			SecretKey:              string(hash),
			DisableControlPanel:    true,
			DisableAutoUpdatePanel: true,
		},
		OpenAICompatibility: []sdk.OpenAICompatibility{{
			Name: "fixture", BaseURL: target + "/v1",
			APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: providerKey, ProxyURL: "direct"}},
			Models:        []sdk.OpenAICompatibilityModel{{Name: "fixture-model", Alias: "fixture-alias"}},
		}},
	}
	if err := os.Mkdir(cfg.AuthDir, 0700); err != nil {
		t.Fatal(err)
	}
	const account = `{"type":"codex","disabled":true,"priority":7,"websockets":true}`
	if err := os.WriteFile(filepath.Join(cfg.AuthDir, "disabled.json"), []byte(account), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	check := func(a *auth.Auth, r executor.Request) error {
		attempts.Add(1)
		if a == nil || a.ID == "" || r.Model != "fixture-model" {
			return errors.New("unapproved dispatch")
		}
		var body struct {
			Tier string `json:"service_tier"`
		}
		if err := json.Unmarshal(r.Payload, &body); err != nil {
			return err
		}
		if body.Tier != "" && body.Tier != "default" {
			return errors.New("unexpected tier at executor entry")
		}
		return nil
	}

	// Run opens a separate loopback listener. Gate its HTTP router with a
	// private context value set only by the test adapter below.
	type fromTest struct{}
	var engine *gin.Engine
	ready := make(chan struct{})
	svc, err := cliproxy.NewBuilder().WithConfig(cfg).WithConfigPath(path).
		WithServerOptions(api.WithEngineConfigurator(func(e *gin.Engine) {
			engine = e
			e.Use(func(c *gin.Context) {
				if c.Request.Context().Value(fromTest{}) != true {
					c.AbortWithStatus(http.StatusForbidden)
				}
			})
		})).
		WithExecutorWrapper(func(provider string, inner auth.ProviderExecutor) auth.ProviderExecutor {
			if provider == "openai-compatible-fixture" {
				return &observedExecutor{inner, check}
			}
			return inner
		}).
		WithHooks(cliproxy.Hooks{OnAfterStart: func(*cliproxy.Service) { close(ready) }}).
		Build()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- svc.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("engine did not stop")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("engine exited during startup: %v", err)
	case <-time.After(8 * time.Second):
		t.Fatal("engine startup timed out")
	}
	untrusted := httptest.NewRecorder()
	raw := httptest.NewRequest("GET", "/v1/models", nil)
	raw.Header.Set("Authorization", "Bearer "+engineKey)
	engine.ServeHTTP(untrusted, raw)
	if untrusted.Code != http.StatusForbidden {
		t.Fatalf("untrusted route returned %d", untrusted.Code)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models", "GET /v1/responses", "POST /v1/chat/completions", "GET /v8/management/credentials":
			engine.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), fromTest{}, true)))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	request(t, srv.URL, "/v8/management/credentials", engineKey, "", http.StatusUnauthorized)
	accounts, err := pool.NewManagementClient(srv.URL, managementKey, nil).Credentials(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 {
		t.Fatalf("got %d accounts, want one disabled fixture", len(accounts))
	}
	a := accounts[0]
	if a.Name != "disabled.json" || a.Provider != pool.ProviderCodex || !a.Disabled || a.Priority != 7 || !a.WebSockets {
		t.Fatal("management API did not preserve the disabled fixture's settings")
	}
	return srv.URL
}

func request(t *testing.T, base, path, key, body string, want int) []byte {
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
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d: %.300s", method, path, resp.StatusCode, want, data)
	}
	return data
}

func TestEmbeddedGateway(t *testing.T) {
	var calls, attempts atomic.Int32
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
		if req.Tier != "priority" {
			t.Errorf("expected configured post-wrapper tier, got %q", req.Tier)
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
	native, nativeRequests := codexFixture(t, "native", true)
	replay, replayRequests := codexFixture(t, "replay", false)
	engine := startEmbedded(t, backend.URL, &attempts, []sdk.CodexKey{native, replay})
	gw, err := proxy.NewServer(config.Config{
		ListenAddr:     "127.0.0.1:0",
		UpstreamURL:    engine + "/v1",
		UpstreamAPIKey: engineKey,
		ClientAPIKey:   callerKey,
		MaxBodyBytes:   32 << 20, // Match the subscription starter for the 17 MiB histories.
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewServer(gw)
	t.Cleanup(front.Close)
	request(t, engine, "/v1/models", callerKey, "", 401)
	request(t, front.URL, "/v1/models", engineKey, "", 401)
	if !bytes.Contains(request(t, front.URL, "/v1/models", callerKey, "", 200), []byte("fixture-alias")) {
		t.Fatal("fixture model not registered")
	}
	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"fixture-alias","messages":[{"role":"user","content":"fixture"}],"service_tier":"default","stream":%t}`, stream)
		out := request(t, front.URL, "/v1/chat/completions", callerKey, body, 200)
		if !bytes.Contains(out, []byte("fixture-answer")) || stream != bytes.Contains(out, []byte("[DONE]")) {
			t.Fatalf("unexpected response stream=%t: %.300s", stream, out)
		}
	}
	ws := responsesSocket(t, front.URL)
	completed := sendTurn(t, ws, []byte(`{"type":"response.create","model":"fixture-alias","input":[{"role":"user","content":"fixture"}]}`))
	if !bytes.Contains(completed, []byte("fixture-answer")) {
		t.Fatalf("missing answer: %.300s", completed)
	}
	if calls.Load() != 3 || attempts.Load() != 3 {
		t.Fatalf("provider calls %d, wrapped attempts %d, want 3 of each", calls.Load(), attempts.Load())
	}

	t.Run("large-native", func(t *testing.T) { checkHistory(t, front.URL, "native", nativeRequests, true) })
	t.Run("large-replay", func(t *testing.T) { checkHistory(t, front.URL, "replay", replayRequests, false) })
}

func responsesSocket(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/responses", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + callerKey}},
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
