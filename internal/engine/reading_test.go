package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type answeringProvider struct {
	auth.ProviderExecutor
	calls atomic.Int32
}

func (*answeringProvider) Identifier() string { return "codex" }
func (p *answeringProvider) Execute(context.Context, *auth.Auth, executor.Request, executor.Options) (executor.Response, error) {
	p.calls.Add(1)
	return executor.Response{Payload: []byte(`{"id":"private-response","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3}}`)}, nil
}

// A window ends while requests keep coming. They go through the gateway, the SDK's own
// account selection and the pool, and only the provider's answers are made up.
func checkEndedWindow(t *testing.T, e *engine.Engine, account pool.Credential, model string) {
	t.Helper()
	var reads atomic.Int32
	var down atomic.Bool
	first := time.Now().Add(2500 * time.Millisecond).Truncate(time.Second).Add(time.Second)
	mgmt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			fmt.Fprintf(w, `{"files":[{"name":%q,"provider":"codex","auth_index":%q}]}`, account.Name, account.AuthIndex)
		case "/v8/management/credentials/models":
			fmt.Fprintf(w, `{"models":[{"id":%q}]}`, model)
		default:
			reads.Add(1)
			reset := first
			if !time.Now().Before(first) {
				reset = first.Add(5 * time.Hour)
			}
			if down.Load() {
				fmt.Fprint(w, `{"status_code":503,"header":{"Retry-After":["20"]}}`)
				return
			}
			fmt.Fprintf(w, `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_at":%d}}}}`, reset.Unix())
		}
	}))
	defer mgmt.Close()
	collector := func() *pool.Controller {
		c := pool.NewController(pool.NewManagementClient(mgmt.URL, "fixture", mgmt.Client()), pool.DefaultPolicySettings(), t.TempDir(), false, nil, nil)
		e.BindPool(c)
		return c
	}
	c := collector()
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); c.Run(ctx) }()
	defer func() { cancel(); <-stopped }()

	p := &answeringProvider{}
	e.UseFileFixture(p)
	fc := &config.FileConfig{
		StateDir:  t.TempDir(),
		Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", Embedded: true, PoolController: &config.PoolControllerConfig{Enabled: true}}},
		Clients:   map[string]config.ClientConfig{"app": {Key: callerKey}},
	}
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt.Default().Client = e.Client()
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	traffic, cooldowns := telemetry.NewStore(""), proxy.NewCooldownTracker(nil)
	gateway := func(c *pool.Controller) *httptest.Server {
		gw, err := proxy.NewGateway(proxy.GatewayOptions{Config: fc, Router: rt, Policies: pm, Pool: c, Telemetry: traffic, Cooldowns: cooldowns, RequireAuth: true})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(gw)
		t.Cleanup(srv.Close)
		return srv
	}
	send := func(base string) (int, http.Header, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"messages":[]}`, model)))
		if err != nil {
			t.Error(err)
			return 0, nil, ""
		}
		req.Header.Set("Authorization", "Bearer "+callerKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return 0, nil, ""
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(data)
	}
	front := gateway(c)
	if status, _, body := send(front.URL); status != 200 || reads.Load() != 1 {
		t.Fatalf("before the reset: %d %s after %d reads", status, body, reads.Load())
	}
	time.Sleep(time.Until(first) + 10*time.Millisecond)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if status, _, body := send(front.URL); status != 200 {
				t.Errorf("at the reset: %d %s", status, body)
			}
		})
	}
	wg.Wait()
	if n := reads.Load(); n != 2 {
		t.Errorf("%d reads, want the first and one at the reset", n)
	}

	// Now the reading is gone and the provider does not give a new one. The first gateway
	// asks the pool before it sends. The second has none to ask, as when a window ends
	// right after that, so the SDK's selection has to give the same answer.
	down.Store(true)
	cancel()
	<-stopped
	c = collector()
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	sent := p.calls.Load()
	front = gateway(c)
	for name, base := range map[string]string{"admission": front.URL, "selection": gateway(nil).URL} {
		status, header, body := send(base)
		var got struct {
			Error struct{ Code, Message string }
		}
		retry, _ := strconv.Atoi(header.Get("Retry-After"))
		if err := json.Unmarshal([]byte(body), &got); err != nil || status != 503 || retry < 50 || retry > 60 || got.Error.Code != "usage_check_pending" ||
			!strings.HasPrefix(got.Error.Message, "Conduit is waiting for a usage check of the accounts behind this model. Retry after ") {
			t.Errorf("%s: %d, Retry-After %q: %s", name, status, header.Get("Retry-After"), body)
		}
		if r := traffic.Records()[0]; r.Status != "refused" || r.Attempts != 0 || r.HTTPStatus != 503 || r.Reason != "maintenance" || r.ErrorCode != "usage_check_pending" {
			t.Errorf("%s recorded %+v", name, r)
		}
	}
	if cooldowns.ActiveCount() != 0 || p.calls.Load() != sent {
		t.Errorf("%d models on hold and %d requests sent for a usage check", cooldowns.ActiveCount(), p.calls.Load()-sent)
	}
	// What the reader forbids is a refusal, whatever the reading says.
	c.SetOverrides([]pool.Override{{Kind: pool.OverridePause, Provider: pool.ProviderCodex, Account: account.Name}})
	if status, _, body := send(front.URL); status != 403 {
		t.Errorf("paused: %d %s", status, body)
	}
}
