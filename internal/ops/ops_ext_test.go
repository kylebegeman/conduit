package ops

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestServiceTierEndToEndProxyToOps(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses":
			if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("data: {\"type\":\"response.created\",\"response\":{\"service_tier\":\"default\"}}\n\n"))
				_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_1","service_tier":"priority","usage":{"input_tokens":12,"output_tokens":8}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	fc := config.FromSimpleConfig(config.Config{
		ListenAddr:  "127.0.0.1:0",
		UpstreamURL: upstream.URL + "/v1",
	})
	rtr, err := router.New(context.Background(), fc, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore("")
	gw, err := proxy.NewGateway(proxy.GatewayOptions{
		Config:    fc,
		Router:    rtr,
		Telemetry: tel,
	})
	if err != nil {
		t.Fatal(err)
	}
	opsSrv := NewServer(ServerOptions{Config: fc, Telemetry: tel})

	// 1. JSON response with matching priority service_tier
	before := time.Now().UnixMilli()
	req := httptest.NewRequest(http.MethodPost, "http://localhost/v1/responses", strings.NewReader(`{"model":"gpt-5.4","service_tier":"priority","input":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("session_id", "codex-session-abc")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("proxy JSON = %d %s", rec.Code, rec.Body.String())
	}

	qReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/service-tier?session=codex-session-abc&since="+itoa64(before), nil)
	qRec := httptest.NewRecorder()
	opsSrv.ServeHTTP(qRec, qReq)
	if qRec.Code != 200 {
		t.Fatalf("service-tier = %d %s", qRec.Code, qRec.Body.String())
	}
	var stResp struct {
		Version  int                            `json:"version"`
		Decision *telemetry.ServiceTierDecision `json:"decision"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp.Decision == nil || stResp.Decision.MetadataStatus != "matched" || stResp.Decision.Requested != "priority" || stResp.Decision.Observed == nil || *stResp.Decision.Observed != "priority" {
		t.Fatalf("unexpected matched service-tier decision: %+v", stResp.Decision)
	}

	// 2. SSE response where upstream downgraded priority -> default (differed)
	sseReq := httptest.NewRequest(http.MethodPost, "http://localhost/v1/responses", strings.NewReader(`{"model":"gpt-5.4","service_tier":"priority","stream":true}`))
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Accept", "text/event-stream")
	sseReq.Header.Set("X-Loom-Thread-Id", "thread-xyz")
	sseRec := httptest.NewRecorder()
	gw.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != 200 {
		t.Fatalf("proxy SSE = %d", sseRec.Code)
	}

	qReq2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/service-tier?session=thread-xyz", nil)
	qRec2 := httptest.NewRecorder()
	opsSrv.ServeHTTP(qRec2, qReq2)
	var stResp2 struct {
		Decision *telemetry.ServiceTierDecision `json:"decision"`
	}
	_ = json.Unmarshal(qRec2.Body.Bytes(), &stResp2)
	if stResp2.Decision == nil || stResp2.Decision.MetadataStatus != "differed" || *stResp2.Decision.Observed != "default" {
		t.Fatalf("expected differed SSE decision, got %+v", stResp2.Decision)
	}

	// 3. Future 'since' filters out earlier decisions
	future := time.Now().Add(time.Hour).UnixMilli()
	qReq3 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/service-tier?session=thread-xyz&since="+itoa64(future), nil)
	qRec3 := httptest.NewRecorder()
	opsSrv.ServeHTTP(qRec3, qReq3)
	var stResp3 struct {
		Decision *telemetry.ServiceTierDecision `json:"decision"`
	}
	_ = json.Unmarshal(qRec3.Body.Bytes(), &stResp3)
	if stResp3.Decision != nil {
		t.Fatalf("expected nil decision for future since, got %+v", stResp3.Decision)
	}
}

func TestReadinessClientAwareAndCooldowns(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	allowed := []string{"gpt-5.4", "gpt-6-luna"}
	fc := &config.FileConfig{
		Version: 1,
		Clients: map[string]config.ClientConfig{
			"app": {
				Key:                  "app-key",
				AllowedModels:        &allowed,
				ForbidModelSubstring: []string{"opus"},
				Credits:              "preserve",
				RequestsPerDay:       1,
				MaxConcurrent:        2,
			},
			"denied": {Key: "empty", AllowedModels: &[]string{}},
			"pinned": {Key: "pinned", ProviderPins: map[string]string{"gpt-*": "claude/"}},
			"small":  {Key: "small", TokensPerDay: 100},
			"personal": {
				Key:         "pers-key",
				Interactive: true,
				Credits:     "inherit",
			},
		},
	}
	polMgr, err := policy.NewManager(context.Background(), fc, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	cd := proxy.NewCooldownTracker(func() time.Time { return now })

	// Set up mock CLIProxyAPI where codex account is exhausted with credits so gpt-6-luna is restricted (credit-only)
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"codex-a.json","auth_index":"1","provider":"codex","email":"a@example.test","priority":0}]}`))
		case "/v8/management/credentials/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4"},{"id":"gpt-6-luna"}]}`))
		case "/v8/management/requests/api-call":
			body := `{"plan_type":"pro","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":100,"reset_at":1780329600,"limit_window_seconds":18000},"secondary_window":{"used_percent":100,"reset_at":1780848000,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":25}}`
			resp, _ := json.Marshal(map[string]any{"status_code": 200, "body": body})
			_, _ = w.Write(resp)
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer mgmtSrv.Close()

	mgmt := pool.NewManagementClient(mgmtSrv.URL, "secret", mgmtSrv.Client())
	ctrl := pool.NewController(mgmt, pool.DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
	ctrl.RunPass(context.Background(), false)

	opsSrv := NewServer(ServerOptions{
		Config:    fc,
		Policies:  polMgr,
		Cooldowns: cd,
		Pool:      ctrl,
		NowFn:     func() time.Time { return now },
	})

	server := "" // where the last model asked about goes without an account
	check := func(query string) (bool, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/readiness?"+query, nil)
		rec := httptest.NewRecorder()
		opsSrv.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("readiness(%s) = %d %s", query, rec.Code, rec.Body.String())
		}
		var resp struct {
			Ready      bool   `json:"ready"`
			ReasonCode string `json:"reasonCode"`
			Upstream   string `json:"upstream"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		server = resp.Upstream
		return resp.Ready, resp.ReasonCode
	}

	if ready, code := check("client=missing&model=gpt-5.4"); ready || code != "unknown_client" {
		t.Fatalf("expected unknown_client, got ready=%v code=%s", ready, code)
	}
	if ready, code := check("client=app&model=claude-opus-4-6"); ready || code != "model_forbidden" {
		t.Fatalf("expected model_forbidden, got ready=%v code=%s", ready, code)
	}
	if ready, code := check("client=app&model=gpt-6-luna"); ready || code != "credits_preserve" {
		t.Fatalf("expected credits_preserve for app on credit-only model, got ready=%v code=%s", ready, code)
	}
	if ready, code := check("client=personal&model=gpt-6-luna"); !ready || code != "ready_credits" {
		t.Fatalf("expected ready_credits for personal on credit-only model, got ready=%v code=%s", ready, code)
	}
	if ready, code := check("client=personal&model=gpt-5.4"); ready || code != "pool_unavailable" {
		t.Fatalf("expected pool_unavailable for exhausted gpt-5.4, got ready=%v code=%s", ready, code)
	}

	if ready, code := check("client=denied&provider=codex"); ready || code != "provider_unavailable" {
		t.Fatalf("provider ignored empty allowlist %v %s", ready, code)
	}
	small, _ := polMgr.Authenticate("small")
	hold, refusal := polMgr.Admit(small, small.TokenReserve(0))
	if refusal != nil {
		t.Fatal(refusal)
	}
	used := int64(80)
	hold.Settle(&used, true)
	if ready, code := check("client=small"); ready || code != "tokens_budget" {
		t.Fatalf("readiness ignored minimum hold %v %s", ready, code)
	}

	fc.Upstreams = map[string]config.UpstreamConfig{
		"pool":  {Kind: "cliproxyapi", Embedded: true},
		"local": {Kind: "openai", URL: "http://127.0.0.1:1"},
	}
	fc.Routes = []config.RouteRule{{Match: []string{"gpt-5.4"}, Upstream: "local"}, {Match: []string{"*"}, Upstream: "pool"}}
	rt, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	opsSrv.router = rt
	if ready, code := check("client=personal&model=gpt-5.4"); !ready || code != "ready" {
		t.Fatalf("local route used exhausted pool %v %s", ready, code)
	}
	if server != "local" {
		t.Fatalf("a model that needs no account goes to %q", server)
	}
	if ready, code := check("client=pinned&model=gpt-6-luna"); ready || code != "model_not_found" {
		t.Fatalf("ignored embedded provider pin %v %s", ready, code)
	}
	if ready, code := check("client=pinned&provider=codex"); ready || code != "provider_unavailable" {
		t.Fatalf("ignored provider pin %v %s", ready, code)
	}
	opsSrv.pool = pool.NewController(mgmt, pool.DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
	if ready, code := check("model=gpt-6-luna"); ready || code != "model_not_found" {
		t.Fatalf("empty pool ready %v %s", ready, code)
	}
	if server != "" {
		t.Fatalf("a pooled model goes straight to %q", server)
	}
	opsSrv.pool = ctrl

	// Exhaust app's 1 request/day budget
	appClient, ok := polMgr.Authenticate("app-key")
	if !ok || appClient == nil {
		t.Fatal("failed to authenticate app client")
	}
	lease, rErr := polMgr.Admit(appClient, 0)
	if rErr != nil {
		t.Fatal(rErr)
	}
	lease.Settle(nil, true)
	if ready, code := check("client=app&model=gpt-6-luna"); ready || code != "requests_budget" {
		t.Fatalf("expected requests_budget, got ready=%v code=%s", ready, code)
	}

	// Cooldown overrides readiness
	cd.Record("gpt-6-luna", "60", time.Minute, "429")
	if ready, code := check("client=personal&model=gpt-6-luna"); ready || code != "cooldown" {
		t.Fatalf("expected cooldown, got ready=%v code=%s", ready, code)
	}

	if ready, code := check("client=personal&provider=codex"); ready || code != "provider_unavailable" {
		t.Fatalf("provider ignored cooldown %v %s", ready, code)
	}
	// Maintenance drain overrides everything
	polMgr.SetDraining(true)
	if ready, code := check("client=personal&model=gpt-6-luna"); ready || code != "maintenance" {
		t.Fatalf("expected maintenance, got ready=%v code=%s", ready, code)
	}
}

func TestWatchesNamingAndAccountConnectEndpoints(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var recovered atomic.Bool
	var removedName atomic.Value

	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			if r.Method == http.MethodDelete {
				removedName.Store(r.URL.Query().Get("name"))
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"files":[{"name":"claude-1a2b3c4d-main@example.test.json","auth_index":"1","provider":"claude","email":"main@example.test","priority":0}]}`))
		case "/v8/management/credentials/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"claude-opus-4-6"}]}`))
		case "/v8/management/requests/api-call":
			pct := 100.0
			if recovered.Load() {
				pct = 20.0
			}
			body, _ := json.Marshal(map[string]any{
				"five_hour":   map[string]any{"utilization": pct, "resets_at": "2026-06-01T15:00:00Z"},
				"seven_day":   map[string]any{"utilization": pct, "resets_at": "2026-06-07T00:00:00Z"},
				"extra_usage": map[string]any{"is_enabled": false},
			})
			resp, _ := json.Marshal(map[string]any{"status_code": 200, "body": string(body)})
			_, _ = w.Write(resp)
		case "/v8/management/oauth/auth-url":
			_, _ = w.Write([]byte(`{"url":"https://claude.ai/oauth/authorize?state=st-1","state":"st-1","user_code":"ABCD-1234"}`))
		case "/v8/management/oauth/status":
			_, _ = w.Write([]byte(`{"status":"completed","account":"claude-new.json"}`))
		case "/v8/management/oauth/callback":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v8/management/oauth/session":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer mgmtSrv.Close()

	stateDir := t.TempDir()
	tel := telemetry.NewStore(stateDir)
	mgmt := pool.NewManagementClient(mgmtSrv.URL, "secret", mgmtSrv.Client())
	ctrl := pool.NewController(mgmt, pool.DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now })
	ctrl.RunPass(context.Background(), false)

	srv := NewServer(ServerOptions{
		Pool:      ctrl,
		Telemetry: tel,
		NowFn:     func() time.Time { return now },
	})

	// Helper for CSRF-authenticated mutation
	doMut := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8318"+path, strings.NewReader(body))
		req.Header.Set("X-Conduit-CSRF", srv.csrfToken)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Add watch for unavailable model
	rec := doMut(http.MethodPost, "/api/v1/watches", `{"model":"claude-opus-4-6","note":"waiting for reset"}`)
	if rec.Code != 200 {
		t.Fatalf("add watch = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Rename account
	rec = doMut(http.MethodPost, "/api/accounts/name", `{"account":"claude-1a2b3c4d-main@example.test.json","displayName":"Claude Primary"}`)
	if rec.Code != 200 {
		t.Fatalf("rename account = %d %s", rec.Code, rec.Body.String())
	}
	if got := ctrl.Snapshot().Accounts[0].DisplayName; got != "Claude Primary" {
		t.Fatalf("expected displayName Claude Primary, got %q", got)
	}

	// 3. Model recovers -> watch completes and records activity event
	recovered.Store(true)
	ctrl.RunPass(context.Background(), true)
	if len(ctrl.Watches()) != 0 {
		t.Fatalf("expected watch to complete and clear, still have %+v", ctrl.Watches())
	}
	foundWatchActivity := false
	for _, ev := range tel.Activity() {
		if ev.Category == "watch" && ev.Model == "claude-opus-4-6" && strings.Contains(ev.Title, "can run again") {
			foundWatchActivity = true
			break
		}
	}
	if !foundWatchActivity {
		t.Fatalf("expected watch completion activity event, got %+v", tel.Activity())
	}

	// 4. Attempting to add watch for already-available model returns 409 Conflict
	rec = doMut(http.MethodPost, "/api/v1/watches", `{"model":"claude-opus-4-6"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for already available model, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. OAuth connect start/status/callback/cancel/remove
	rec = doMut(http.MethodPost, "/api/accounts/connect", `{"action":"start","provider":"claude","name":"work"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"st-1"`) {
		t.Fatalf("connect start = %d %s", rec.Code, rec.Body.String())
	}
	rec = doMut(http.MethodPost, "/api/accounts/connect", `{"action":"callback","provider":"claude","state":"st-1","callbackUrl":"http://localhost:8085/callback?state=st-1&code=abc"}`)
	if rec.Code != 200 {
		t.Fatalf("connect callback = %d %s", rec.Code, rec.Body.String())
	}
	rec = doMut(http.MethodPost, "/api/accounts/connect", `{"action":"status","state":"st-1"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"completed"`) {
		t.Fatalf("connect status = %d %s", rec.Code, rec.Body.String())
	}
	rec = doMut(http.MethodPost, "/api/accounts/connect", `{"action":"remove","account":"unknown.json"}`)
	if rec.Code != http.StatusBadRequest || removedName.Load() != nil {
		t.Fatal("unknown account reached management deletion")
	}
	rec = doMut(http.MethodPost, "/api/accounts/connect", `{"action":"remove","account":"Claude Primary"}`)
	if len(ctrl.Snapshot().Accounts) != 0 || len(ctrl.Availability(now)) != 0 {
		t.Fatal("removed account remained eligible")
	}
	if rec.Code != 200 {
		t.Fatalf("connect remove = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := removedName.Load().(string); got != "claude-1a2b3c4d-main@example.test.json" {
		t.Fatalf("removed %q", got)
	}
	// The log calls an account what the dashboard calls it, and never by its file.
	var titles []string
	for _, ev := range tel.Activity() {
		if ev.Category == "account" {
			titles = append(titles, ev.Title)
		}
	}
	slices.Sort(titles)
	if want := []string{"Claude Primary is back", "Claude Primary was removed", "Claude · main is now called Claude Primary"}; !slices.Equal(titles, want) {
		t.Fatalf("account activity = %q, want %q", titles, want)
	}
}

func TestSnapshotScrubsPIIInReasonLargeUICSSAndReadinessMissingProvider(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	srv := NewServer(ServerOptions{
		Demo:  true,
		NowFn: func() time.Time { return now },
	})

	// Pin an account so sidelined accounts carry the pinned account name in their Reason
	pinReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/v1/overrides",
		strings.NewReader(`{"op":"pin","account":"codex-promax.json"}`))
	pinReq.Header.Set("X-Conduit-CSRF", srv.csrfToken)
	pinRec := httptest.NewRecorder()
	srv.ServeHTTP(pinRec, pinReq)
	if pinRec.Code != 200 {
		t.Fatalf("pin failed: %d %s", pinRec.Code, pinRec.Body.String())
	}

	// Anonymized snapshot must not leak real filenames, emails, or display names in Reason/Error
	snapRec := httptest.NewRecorder()
	srv.ServeHTTP(snapRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/snapshot", nil))
	if snapRec.Code != 200 {
		t.Fatalf("snapshot = %d", snapRec.Code)
	}
	snapBody := snapRec.Body.String()
	leaks := []string{"codex-promax", "promax@example.test", "Codex · Pro Max"}
	var ends []string
	for _, a := range srv.demoFor(httptest.NewRequest(http.MethodGet, "/", nil)).Pool.Accounts {
		if a.ResetCredits != nil {
			for _, r := range a.ResetCredits.Resets {
				leaks, ends = append(leaks, r.ID), append(ends, r.ExpiresAt)
			}
		}
	}
	for _, leak := range leaks {
		if strings.Contains(snapBody, leak) {
			t.Fatalf("anonymized snapshot leaked %q:\n%s", leak, snapBody)
		}
	}
	// The burn order goes by when the banked resets end, so a replay needs that much.
	for _, end := range ends {
		if !strings.Contains(snapBody, end) {
			t.Fatalf("anonymized snapshot lacks the end of a banked reset: %s", end)
		}
	}
	if len(ends) < 2 {
		t.Fatal("the demo has no banked resets to look for")
	}

	// Non-demo dashboard with nil policies must encode empty objects (not null) for clientPolicy.clients & ledger.clients
	noPolSrv := NewServer(ServerOptions{NowFn: func() time.Time { return now }})
	dashRec := httptest.NewRecorder()
	noPolSrv.ServeHTTP(dashRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil))
	if dashRec.Code != 200 || strings.Contains(dashRec.Body.String(), `"clients":null`) {
		t.Fatalf("dashboard with nil policies leaked null clients map: %s", dashRec.Body.String())
	}

	// Readiness for a model absent from demo pool must return model_not_found (ready=false)
	rRec := httptest.NewRecorder()
	srv.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/readiness?model=nonexistent-model", nil))
	var rResp struct {
		Ready      bool   `json:"ready"`
		ReasonCode string `json:"reasonCode"`
	}
	_ = json.Unmarshal(rRec.Body.Bytes(), &rResp)
	if rResp.Ready || rResp.ReasonCode != "model_not_found" {
		t.Fatalf("expected model_not_found for missing pooled model, got %+v", rResp)
	}

	// Readiness for empty demo scenario + provider=claude must return provider_unavailable
	pRec := httptest.NewRecorder()
	srv.ServeHTTP(pRec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/readiness?scenario=empty&provider=claude", nil))
	var pResp struct {
		Ready      bool   `json:"ready"`
		ReasonCode string `json:"reasonCode"`
	}
	_ = json.Unmarshal(pRec.Body.Bytes(), &pResp)
	if pResp.Ready || pResp.ReasonCode != "provider_unavailable" {
		t.Fatalf("expected provider_unavailable for empty provider, got %+v", pResp)
	}
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestDashboardReadOnlyReflectsControlListener(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		cfg := &config.FileConfig{}
		cfg.Listeners.Control.ReadOnly = readOnly
		srv := NewServer(ServerOptions{Config: cfg})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8318/api/dashboard", nil))
		var result struct {
			ReadOnly *bool `json:"readOnly"`
		}
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.ReadOnly == nil || *result.ReadOnly != readOnly {
			t.Fatalf("dashboard read-only=%v: HTTP %d", readOnly, w.Code)
		}
	}
}

func TestSnapshotOmitsDiagnosticsCopiedIntoAccountReasons(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	const detail = "private diagnostic marker"
	raw, err := json.Marshal(pool.PoolSnapshot{Accounts: []pool.AccountStatus{{
		Name: "fixture.json", Provider: pool.ProviderCodex, State: pool.StateUnknown, Error: detail, Reason: detail,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state", "status.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	ctrl := pool.NewController(nil, pool.DefaultPolicySettings(), dir, false, nil, nil)
	s := NewServer(ServerOptions{Pool: ctrl})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/snapshot", nil))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), detail) {
		t.Fatal("snapshot retained upstream diagnostic")
	}
	snap, err := pool.ParseReplaySnapshot(rec.Body.Bytes())
	if err != nil || len(snap.Accounts) != 1 || snap.Accounts[0].State != pool.StateUnknown || snap.Accounts[0].Error == "" {
		t.Fatalf("missing replay status: %v", err)
	}
}

// After a failed check an account can go on with its last reading. Everyone who asks hears
// about the failure, and a client that may not spend credits hears that it cannot run.
func TestAFailedCheckShowsWhileTheAccountGoesOn(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	usage := `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"reset_at":1780329600,"limit_window_seconds":18000}},"credits":{"has_credits":true,"balance":25}}}`
	mgmt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_, _ = w.Write([]byte(`{"files":[{"name":"a.json","auth_index":"1","provider":"codex"}]}`))
		case "/v8/management/credentials/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4"},{"id":"gpt-6-luna"}]}`))
		default:
			_, _ = w.Write([]byte(usage))
		}
	}))
	defer mgmt.Close()
	clock := func() time.Time { return now }
	ctrl := pool.NewController(pool.NewManagementClient(mgmt.URL, "secret", mgmt.Client()), pool.DefaultPolicySettings(), "", false, nil, clock)
	ctrl.EnableEmbeddedDispatch()
	fc := &config.FileConfig{Clients: map[string]config.ClientConfig{"app": {Key: "app-key", Credits: "preserve"}, "personal": {Key: "pers-key"}}}
	policies, err := policy.NewManager(t.Context(), fc, clock)
	if err != nil {
		t.Fatal(err)
	}
	pass := func() {
		if err := ctrl.RunPass(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	now, usage = now.Add(3*time.Minute), `{"status_code":503}`
	pass()
	get := func(cfg *config.FileConfig, path string) string {
		w := httptest.NewRecorder()
		NewServer(ServerOptions{Config: cfg, Policies: policies, Pool: ctrl, NowFn: clock}).ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8318"+path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	compat := *fc
	compat.Compat.SwitchboardAPI = true
	for _, tc := range []struct {
		cfg         *config.FileConfig
		path, wants string
	}{
		{fc, "/api/v1/usage", `"checkError":"usage: upstream HTTP 503"`},
		{fc, "/status", `"checkError":"usage: upstream HTTP 503"`},
		{fc, "/api/snapshot", `"checkError":"unavailable"`},
		{&compat, "/api/v1/usage", `"error":"usage-unavailable"`},
		{&compat, "/api/v1/usage", `"reused":true`},
		{fc, "/api/v1/readiness?client=personal&model=gpt-6-luna", `"reasonCode":"ready"`},
		{fc, "/api/v1/readiness?client=app&model=gpt-6-luna", `"reasonCode":"credits_preserve"`},
		{fc, "/api/v1/readiness?client=personal&provider=codex", `"reasonCode":"ready"`},
		{fc, "/api/v1/readiness?client=app&provider=codex", `"reasonCode":"provider_unavailable"`},
	} {
		if body := get(tc.cfg, tc.path); !strings.Contains(body, tc.wants) {
			t.Errorf("%s: missing %s in %s", tc.path, tc.wants, body)
		}
	}
	if body := get(fc, "/api/v1/usage"); strings.Contains(body, `"error":`) {
		t.Error("the account is in use, and still carries the error that keeps one out")
	}
}

func TestControlRetryTiming(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 0, 0, 432100000, time.UTC)
	clock := func() time.Time { return now }
	cd := proxy.NewCooldownTracker(clock)
	_, deadline := cd.Record("gemini-neon-high", "54", time.Minute, "HTTP 429")
	ctrl := pool.NewController(nil, pool.DefaultPolicySettings(), "", false, nil, clock)
	s := NewServer(ServerOptions{NowFn: clock, Cooldowns: cd, Pool: ctrl})
	ctrl.RequestRefresh()
	now = now.Add(47001 * time.Millisecond)
	req := httptest.NewRequest("GET", "/api/v1/readiness?model=gemini-neon-high", nil)
	w := httptest.NewRecorder()
	s.handleV1Readiness(w, req)
	var response struct {
		RetryAfterSeconds int
		CooldownUntil     time.Time
	}
	if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.RetryAfterSeconds != 7 || !response.CooldownUntil.Equal(deadline) {
		t.Fatalf("readiness: %s", w.Body)
	}
	w = httptest.NewRecorder()
	s.handleV1Refresh(w, httptest.NewRequest("POST", "/api/v1/refresh", nil))
	if w.Code != 429 || w.Header().Get("Retry-After") != "13" || !strings.Contains(w.Body.String(), "14:01:00.4321Z") {
		t.Fatalf("refresh: %d %v %s", w.Code, w.Header(), w.Body)
	}
	demo := NewServer(ServerOptions{NowFn: clock, Demo: true})
	req = httptest.NewRequest("GET", "/?scenario=attention", nil)
	now = now.Add(3 * time.Minute)
	if got := demo.demoFor(req).Cooldowns; len(got) != 1 || got[0].RetryAfterSec != 60 || got[0].Until != now.Add(time.Minute).Format(time.RFC3339Nano) {
		t.Fatalf("demo countdown: %+v", got)
	}
	now = now.Add(time.Minute)
	if len(demo.demoFor(req).Cooldowns) != 0 {
		t.Fatal("demo cooldown remained after expiry")
	}
}
