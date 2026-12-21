package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/httptransport"
)

func TestNoPayloadRules(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	_, err := start(t.Context(), filepath.Join(t.TempDir(), "accounts"), 0, func(cfg *sdk.Config) {
		cfg.Payload.Override = []sdk.PayloadRule{{Params: map[string]any{"service_tier": "priority"}}}
	}, nil)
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
		if r.URL.Path == "/token" {
			return
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(401)
		}
	}))
	defer srv.Close()
	e, a := syntheticAuth(t, "antigravity")
	g := &guarded{engine: e}
	var permitted atomic.Bool
	permitted.Store(true)
	s := &Session{}
	turn := &Turn{Model: "fixture", Check: permitted.Load}
	s.Set(turn)
	ctx := g.dispatchContext(WithSession(t.Context(), s), a, turn.begin(a.ID, "", "http"))
	client := httptransport.Decorate(ctx, srv.Client())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1internal:generateContent", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("expected 401")
	}
	for _, path := range []string{"/token", "/v1internal:generateContent"} {
		retry, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+path, nil)
		resp, err := client.Do(retry)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal("expected successful retry")
		}
	}
	permitted.Store(false)
	if resp, err := client.Do(req.Clone(ctx)); err == nil {
		resp.Body.Close()
		t.Fatal("revoked attempt was not cancelled")
	}
	rec := telemetry.RequestRecord{Upstream: "pool", Status: "success", Reason: "none"}
	turn.Finish(&rec)
	if rec.Attempts != 2 || rec.Failovers != 0 || len(rec.RouteAttempts) != 2 || rec.RouteAttempts[0].HTTPStatus != 401 || rec.RouteAttempts[1].HTTPStatus != 200 || rec.RouteAttempts[1].Status != "success" {
		t.Fatalf("wrong internal retry attribution: %+v", rec)
	}
	if calls.Load() != 2 {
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
	if _, err := e.authorize(ctx, a, &req, &opts); err != nil {
		t.Fatal(err)
	}
	if !matchesBilling(req.Payload, "priority") || !matchesBilling(opts.OriginalRequest, "priority") {
		t.Fatal("unsupported tier survived")
	}
	turn.Tier = "default"
	if _, err := e.authorize(ctx, a, &req, &opts); err == nil {
		t.Fatal("unexpected priority accepted")
	}
	req.Payload = []byte(`{"service_tier":"default"}`)
	if _, err := e.authorize(ctx, a, &req, &opts); err == nil {
		t.Fatal("unexpected original tier accepted")
	}
	opts.OriginalRequest = req.Payload
	if _, err := e.authorize(ctx, a, &req, &opts); err != nil {
		t.Fatal("default tier denied")
	}
	stale := a.Clone()
	stale.RegistrationEpoch++
	if _, err := e.authorize(ctx, stale, &req, &opts); err == nil {
		t.Fatal("stale registration accepted")
	}
	stale = a.Clone()
	stale.CredentialVersion++
	if _, err := e.authorize(ctx, stale, &req, &opts); err == nil {
		t.Fatal("stale version accepted")
	}
	e.allowFixtureKeys = false
	if _, err := e.authorize(ctx, a, &req, &opts); err == nil {
		t.Fatal("config key escaped pool decision")
	}
}

func TestMatchesBillingParity(t *testing.T) {
	bodies := []string{
		``,
		`{}`,
		`null`,
		" \t\n\rnull\r\n ",
		"\vnull",
		`[]`,
		`{"service_tier":"default"}`,
		`{"service_tier":"priority"}`,
		`{"service_tier":"fast"}`,
		`{"service_tier":"ultrafast"}`,
		`{"service_tier":null}`,
		`{"service_tier":123}`,
		`{"service_tier":"default","speed":"fast"}`,
		`{"service_tier":"priority","speed":"fast"}`,
		`{"service_tier":"","speed":"fast"}`,
		`{"speed":"fast"}`,
		`{"speed":null}`,
		`{"speed":true}`,
		`{"SERVICE_TIER":"priority"}`,
		`{"service_tier":"default","SERVICE_TIER":"priority"}`,
		`{"service\u005ftier":"priority"}`,
		`{"service_tier":"prio\u0072ity"}`,
		`{"service_tier":"default","nested":{"service_tier":"priority","speed":"fast"}}`,
		`{"service_tier":"bogus"}`,
		`{"service_tier":"default"`,
		`{"service_tier":"default"} trailing`,
		`{"s\u017fpeed":"fast"}`,
	}
	admittedList := []string{"", "default", "auto", "priority", "ultrafast", "flex"}
	for _, raw := range bodies {
		b := []byte(raw)
		for _, admitted := range admittedList {
			got := matchesBilling(b, admitted)
			want := len(b) == 0 || matchesBillingFallback(b, admitted)
			if got != want {
				t.Fatalf("matchesBilling(%q, %q) = %v, want %v", raw, admitted, got, want)
			}
		}
	}
}

func TestInspectResponseEnvelopeParity(t *testing.T) {
	payloads := []string{
		``,
		`null`,
		`[]`,
		`{}`,
		`{"id":"resp_1","type":"response.completed","status":"completed","error":null,"incomplete_details":null}`,
		`{"type":"error","status":"completed"}`,
		`{"type":"response.failed","status":"completed"}`,
		`{"type":"response.completed","status":"failed"}`,
		`{"type":"response.incomplete","status":"completed"}`,
		`{"type":"response.completed","status":"in_progress"}`,
		`{"status":"completed","error":{"message":"boom"}}`,
		`{"status":"completed","error":{}}`,
		`{"status":"completed","error":"bad"}`,
		`{"status":"completed","error":[]}`,
		`{"status":"completed","incomplete_details":{"reason":"max_output_tokens"}}`,
		`{"status":"completed","incomplete_details":{}}`,
		`{"status":"completed","incomplete_details":"max_tokens"}`,
		`{"status":123}`,
		`{"type":123}`,
		`{"TYPE":"error"}`,
		`{"type":"response.completed","TYPE":"error"}`,
		`{"err\u006fr":{"message":"escaped"}}`,
		`{"status":"fail\u0065d"}`,
		`{"status":"completed","nested":{"error":{"message":"ignored"},"status":"failed"}}`,
		`{"status":"completed"`,
		`{"status":"completed"} trailing`,
	}
	for _, raw := range payloads {
		b := []byte(raw)
		gotFailed, gotInc := inspectResponseEnvelope(b)
		wantFailed, wantInc := inspectResponseEnvelopeFallback(b)
		if gotFailed != wantFailed || gotInc != wantInc {
			t.Fatalf("inspectResponseEnvelope(%q) = (%v, %v), want (%v, %v)", raw, gotFailed, gotInc, wantFailed, wantInc)
		}
	}
}

func TestProviderInferenceRedirectStopsAfterOneDispatch(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		}
	}))
	defer up.Close()
	e, a := syntheticAuth(t, "antigravity")
	g := &guarded{engine: e}
	s := &Session{}
	turn := &Turn{Model: "fixture", Check: func() bool { return true }}
	s.Set(turn)
	ctx := g.dispatchContext(WithSession(t.Context(), s), a, turn.begin(a.ID, "", "http"))
	client := httptransport.Decorate(ctx, up.Client())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.URL+"/v1internal:generateContent", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil || calls.Load() != 1 || turn.begin("other", "", "http") != nil {
		t.Fatalf("redirect yielded %d requests, want one failed dispatch without failover", calls.Load())
	}
}

func TestCodexHTTPDispatchStaysOnGuardedTransport(t *testing.T) {
	for _, a := range []*auth.Auth{
		{Provider: "codex", Metadata: map[string]any{"http_to_websockets": true}},
		{Provider: "codex", Attributes: map[string]string{"http_to_websockets": "true"}},
	} {
		if enabled, _ := dispatchAuth(t.Context(), a).BoolOption(auth.AttributeHTTPToWebsockets); enabled {
			t.Error("HTTP execution could switch to an upstream socket")
		}
		if enabled, _ := a.BoolOption(auth.AttributeHTTPToWebsockets); !enabled || dispatchAuth(executor.WithDownstreamWebsocket(t.Context()), a) != a {
			t.Error("changed credential or native WebSocket execution")
		}
	}
}
