package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/httptransport"
)

func TestNoPayloadRules(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	_, err := start(t.Context(), t.TempDir(), 0, func(cfg *sdk.Config) {
		cfg.Payload.Override = []sdk.PayloadRule{{Params: map[string]any{"service_tier": "priority"}}}
	})
	if err == nil || !strings.Contains(err.Error(), "payload rules") {
		t.Fatalf("unexpected payload policy: %v", err)
	}
}

func TestUnsafeEnvironment(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "synthetic-marker")
	if err := CheckEnvironment(); err == nil || strings.Contains(err.Error(), "synthetic-marker") {
		t.Fatal("unsafe override allowed or disclosed")
	}
}

func syntheticAuth(t *testing.T, provider string) (*Engine, *auth.Auth) {
	t.Helper()
	e := &Engine{manager: auth.NewManager(nil, nil, nil), allowFixtureKeys: true}
	a, err := e.manager.Register(t.Context(), &auth.Auth{ID: "fixture", Provider: provider, Status: auth.StatusActive, Attributes: map[string]string{"source": "config:" + provider, "api_key": "synthetic"}})
	if err != nil {
		t.Fatal(err)
	}
	return e, a
}

func TestProviderInternalRetryChecksCurrentTurn(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(401)
	}))
	defer srv.Close()
	e, a := syntheticAuth(t, "antigravity")
	g := &guarded{engine: e}
	var permitted atomic.Bool
	permitted.Store(true)
	s := &Session{}
	s.Set(&Turn{Model: "fixture", Check: permitted.Load})
	ctx := g.dispatchContext(WithSession(t.Context(), s), a)
	client := httptransport.Decorate(ctx, srv.Client())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("expected 401")
	}
	permitted.Store(false)
	if resp, err := client.Do(req.Clone(ctx)); err == nil {
		resp.Body.Close()
		t.Fatal("revoked attempt was not cancelled")
	}
	if calls.Load() != 1 {
		t.Fatalf("provider received %d attempts", calls.Load())
	}
}

func TestExecutorTierAndCredentialChecks(t *testing.T) {
	e, a := syntheticAuth(t, "codex")
	s := &Session{}
	ctx := WithSession(context.Background(), s)
	turn := &Turn{Model: "gpt-6.3-astra", Tier: "ultrafast", Check: func() bool { return true }}
	s.Set(turn)
	body := []byte(`{"service_tier":"ultrafast"}`)
	req := executor.Request{Model: turn.Model, Payload: body}
	opts := executor.Options{OriginalRequest: body, Metadata: map[string]any{executor.SelectedAuthMetadataKey: a.ID}}
	if err := e.authorize(ctx, a, &req, &opts); err != nil {
		t.Fatal(err)
	}
	if !matchesBilling(req.Payload, "priority") || !matchesBilling(opts.OriginalRequest, "priority") {
		t.Fatal("unsupported tier survived")
	}
	turn.Tier = "default"
	if e.authorize(ctx, a, &req, &opts) == nil {
		t.Fatal("unexpected priority accepted")
	}
	req.Payload = []byte(`{"service_tier":"default"}`)
	if e.authorize(ctx, a, &req, &opts) == nil {
		t.Fatal("unexpected original tier accepted")
	}
	opts.OriginalRequest = req.Payload
	if e.authorize(ctx, a, &req, &opts) != nil {
		t.Fatal("default tier denied")
	}
	stale := a.Clone()
	stale.RegistrationEpoch++
	if e.authorize(ctx, stale, &req, &opts) == nil {
		t.Fatal("stale registration accepted")
	}
	stale = a.Clone()
	stale.CredentialVersion++
	if e.authorize(ctx, stale, &req, &opts) == nil {
		t.Fatal("stale version accepted")
	}
	e.allowFixtureKeys = false
	if e.authorize(ctx, a, &req, &opts) == nil {
		t.Fatal("config key escaped pool decision")
	}
}
