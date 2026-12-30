package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/ops"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestSplitOverrideArgsOrderAgnostic(t *testing.T) {
	flags, rest := splitOverrideArgs(
		[]string{"gpt-5.4", "--client", "app", "--json", "--control=http://127.0.0.1:18318"},
		map[string]bool{"client": true, "control": true},
	)
	if len(rest) != 1 || rest[0] != "gpt-5.4" {
		t.Fatalf("unexpected rest: %+v", rest)
	}
	if len(flags) != 4 {
		t.Fatalf("unexpected flags: %+v", flags)
	}
	// End-of-flags "--" passes dash-prefixed positional args verbatim
	flags2, rest2 := splitOverrideArgs([]string{"--json", "--", "-literal-name", "-"}, map[string]bool{})
	if len(flags2) != 1 || len(rest2) != 2 || rest2[0] != "-literal-name" || rest2[1] != "-" {
		t.Fatalf("unexpected -- split: flags=%+v rest=%+v", flags2, rest2)
	}
}

func TestWriteExclusiveSnapshotRefusesOverwriteAndSets0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snap.json")
	if err := writeExclusiveSnapshot(path, []byte(`{"version":1}`+"\n")); err != nil {
		t.Fatalf("first write failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode, got %o", info.Mode().Perm())
	}
	if err := writeExclusiveSnapshot(path, []byte(`{"version":2}`)); err == nil {
		t.Fatal("expected overwrite refusal on existing file")
	}
}

func TestFilterTrafficRecords(t *testing.T) {
	recs := []telemetry.RequestRecord{
		{Client: "personal", Status: "success", Model: "gpt-5.4"},
		{Client: "app", Status: "refused", Model: "claude-opus-4-6"},
		{Client: "personal", Status: "failed", Model: "gpt-5.4-mini"},
	}
	got := filterTrafficRecords(recs, "personal", "", "gpt-5.4", 10)
	if len(got) != 2 {
		t.Fatalf("expected 2 records, got %d", len(got))
	}
	got = filterTrafficRecords(recs, "", "refused", "", 1)
	if len(got) != 1 || got[0].Client != "app" {
		t.Fatalf("unexpected filtered record: %+v", got)
	}
}

func TestTrafficTableDiagnostics(t *testing.T) {
	var out strings.Builder
	zero := int64(0)
	usage := usageReply{Accounts: []pool.AccountStatus{
		{AuthIndex: "one", DisplayName: "Codex · Pro Max"}, {AuthIndex: "two", DisplayName: "Codex · Pro #2"},
	}}
	writeTrafficTable(&out, []telemetry.RequestRecord{
		{
			Transport: "websocket", Status: "failed", LatencyMs: 42, Reason: "upstream",
			ErrorCode: "previous_response_not_found", Continuation: true, Recovery: "requested",
			RouteAttempts: []telemetry.RouteAttempt{{ErrorCode: "previous_response_not_found"}},
		},
		{
			Status: "success", HTTPStatus: 200, LatencyMs: 90, Reason: "none", Recovery: "succeeded", Account: "one",
			RouteAttempts: []telemetry.RouteAttempt{{Account: "one", Status: "failed", ErrorCode: "invalid_encrypted_content"}, {Account: "one", Status: "success"}},
		},
		{Status: "refused", HTTPStatus: 403, LatencyMs: 1, Reason: "policy"},
		{Status: "aborted", Reason: "aborted", ErrorCode: "interrupted", OutputTokens: &zero},
		{Status: "failed", HTTPStatus: 403, Reason: "authentication", Attempts: 1, InputTokens: &zero, Account: "gone"},
		{
			Status: "success", HTTPStatus: 200, LatencyMs: 2650, Reason: "none", Account: "two", Attempts: 2, Failovers: 1,
			RouteAttempts: []telemetry.RouteAttempt{{Account: "one", Status: "failed", Reason: "rate-limit", HTTPStatus: 429}, {Account: "two", Status: "success"}},
		},
		{Status: "success", HTTPStatus: 200, Upstream: "ollama"},
		{Status: "failed", HTTPStatus: 429, Reason: "rate-limit", Attempts: 1, Account: "one", ErrorCode: "rate_limit_exceeded", Continuation: true, Recovery: "requested"},
	}, usage, false)
	contains(t, "traffic", out.String(),
		"- failed 42 ms Unknown The provider returned an error (previous_response_not_found). Continued an earlier response. Conduit asked the client to send the full conversation again.",
		"Codex · Pro Max success 90 ms Unknown Codex · Pro Max failed (invalid_encrypted_content), then Codex · Pro Max answered. Sending the full conversation again succeeded.",
		"- refused 1 ms Unknown The client's rules do not allow it (HTTP 403). Nothing was sent to a provider.",
		"- aborted 0 ms ?/0 The tool stopped it before the answer was complete (interrupted).",
		"Unknown failed 0 ms 0/? The provider refused the sign-in (HTTP 403).",
		"Codex · Pro #2 success 2.6 s Unknown Codex · Pro Max was rate limited, then Codex · Pro #2 answered.",
		"ollama success 0 ms Unknown",
		"Codex · Pro Max failed 0 ms Unknown The provider limited the rate before it answered, and another account can take over (HTTP 429, rate_limit_exceeded). Continued an earlier response. Conduit asked the client to send the full conversation again.")
}

// The dashboard has the same test (web/test/words.test.mjs), so the two keep telling one story.
func TestTrafficSaysWhichSideEndedARequest(t *testing.T) {
	const mayRun = "The request may have run, so check for finished work before trying again"
	for _, tc := range []struct {
		status, reason string
		http           int
		code, want     string
	}{
		{"aborted", "aborted", 200, "upstream_interrupted", "The provider's connection broke off. " + mayRun},
		{"aborted", "aborted", 200, "client_disconnected", "The tool stopped it before the answer was complete"},
		{"aborted", "timeout", 101, "", "Nothing came through for too long, so Conduit closed the connection"},
		{"failed", "upstream", 0, "upstream_websocket_lost", "The provider's connection broke off. " + mayRun},
		{"failed", "upstream", 400, "upstream_websocket_expired", "The provider's connection reached its time limit. " + mayRun},
		{"failed", "upstream", 502, "upstream_unreachable", "The provider's connection broke off. " + mayRun},
		{"failed", "upstream", 502, "upstream_websocket_not_sent", "The provider's connection closed before the request was sent, so it never ran"},
		{"failed", "upstream", 500, "", "The provider returned an error"},
		{"failed", "upstream", 400, "model_not_found", "No connected account offers this model"},
		{"failed", "authentication", 401, "", "The provider refused the sign-in"},
		{"failed", "rate-limit", 429, "", "The provider limited the rate, and no other account could take over"},
		{"refused", "authentication", 401, "", "Conduit does not know the client key, or the request had none"},
		{"refused", "policy", 404, "", "The client's rules do not allow it"},
		{"refused", "policy", 403, "permission_denied", "No account could take it, or the client's rules do not allow it"},
		{"refused", "policy", 409, "previous_response_not_found", "The conversation's account could not go on, and another account can take over"},
		{"refused", "policy", 101, "", "Conduit refused it, most likely because of the client's rules"},
		{"refused", "policy", 429, "", "Only credits could have run it, and the client may not spend them"},
		{"refused", "policy", 400, "", "Conduit could not make sense of the request"},
		{"refused", "policy", 413, "", "The request was too large"},
		{"refused", "history", 409, "previous_response_not_found", "Conduit no longer had the start of this conversation"},
		{"refused", "maintenance", 503, "pool_starting", "Conduit had just started, and had not read its accounts yet"},
		{"refused", "maintenance", 503, "usage_check_pending", "Conduit was waiting for a usage check of the accounts that could take it"},
		{"refused", "maintenance", 503, "", "Conduit was finishing its last requests before a restart"},
		{"refused", "something-new", 418, "", "something-new"},
		{"failed", "none", 0, "", ""},
	} {
		if got := requestCause(telemetry.RequestRecord{Status: tc.status, Reason: tc.reason, HTTPStatus: tc.http, ErrorCode: tc.code}); got != tc.want {
			t.Errorf("%s %s %d %s\n got %q\nwant %q", tc.status, tc.reason, tc.http, tc.code, got, tc.want)
		}
	}
	account := func(index, upstream string) string { return firstNonEmpty(index, upstream) }
	if got := attemptsText([]telemetry.RouteAttempt{
		{Account: "Work", Status: "failed", Reason: "authentication", HTTPStatus: 401}, {Upstream: "ollama", Status: "failed", Reason: "authentication", HTTPStatus: 401}, {Account: "Studio", Status: "success"},
	}, account); got != "Work had its sign-in refused (HTTP 401), then ollama refused the sign-in (HTTP 401), then Studio answered." {
		t.Errorf("attempts read %q", got)
	}
}

func TestManualRulesSayWhatRemains(t *testing.T) {
	work := codexAccount("Work", 100, pool.StateReady, 0, 0)
	work.Provider, work.DisplayName, work.Name, work.ID = pool.ProviderClaude, "Claude · Work", "claude-work.json", "claude-work.json"
	spent := codexAccount("Spent", -100, pool.StateExhausted, 0, 100)
	usage := reply(work, spent, codexAccount("Pro", 100, pool.StateReady, 0, 0))
	pause := pool.Override{Kind: pool.OverridePause, Account: "claude-work.json", Provider: pool.ProviderClaude}
	pin := pool.Override{Kind: pool.OverridePin, Account: "Pro.json", Provider: pool.ProviderCodex, AllowCredits: true, Until: fixtureNow.Add(2 * time.Hour).Format(time.RFC3339)}
	for _, tc := range []struct {
		op, target string
		changed    bool
		rules      []pool.Override
		wants      []string
	}{
		{"unpin", "", false, []pool.Override{pause}, []string{"No pins to remove. In force now:", "Paused Claude · Work when you undo it conduit resume claude-work.json"}},
		{"unpin", "codex", false, nil, []string{"Codex has no pin to remove."}},
		{"unpin", "Pro.json", true, nil, []string{"Removed the Codex pin."}},
		{"pin", "codex · pro", true, []pool.Override{pin}, []string{"Codex now uses only Codex · Pro.", "Pinned Codex · Pro in 2h, ", "conduit unpin codex Every model may spend its credits."}},
		{"pin", "Spent", true, nil, []string{"Codex now uses only Codex · Spent. It cannot take requests yet: used up."}},
		{"pause", "claude-work.json", true, nil, []string{"Paused Claude · Work."}},
		{"resume", "claude-work.json", true, nil, []string{"Claude · Work is back in the burn order."}},
		{"clear", "", true, nil, []string{"Every provider is back to automatic."}},
		{"clear", "codex", false, nil, []string{"Codex was already automatic."}},
	} {
		var out strings.Builder
		writeOverrides(&out, tc.op, tc.target, overrideResult{Changed: tc.changed, Overrides: tc.rules}, usage, "")
		contains(t, tc.op+" "+tc.target, out.String(), tc.wants...)
		if len(tc.rules) == 0 && strings.Contains(out.String(), "In force") {
			t.Errorf("%s listed rules that do not exist", tc.op)
		}
	}
}

func TestPinsAndPausesSayWhatTheyStop(t *testing.T) {
	models := func(states ...string) []pool.ModelAvailability {
		list := []pool.ModelAvailability{{ID: "claude-one", Provider: pool.ProviderClaude, State: "available"}}
		for i, state := range states {
			list = append(list, pool.ModelAvailability{ID: fmt.Sprintf("gpt-%d", i+1), Provider: pool.ProviderCodex, State: state})
		}
		return list
	}
	all := models("available", "restricted", "available", "available", "unavailable")
	for _, tc := range []struct {
		name  string
		after []pool.ModelAvailability
		want  string
	}{
		{"nothing", all, ""},
		{"a model that could not run before", models("available", "available", "available", "available", "unknown"), ""},
		{"one model", models("available", "restricted", "available", "unavailable", "unavailable"), "gpt-4 cannot run while this lasts."},
		{"two models", models("available", "restricted", "unknown", "unavailable", "unavailable"), "gpt-3 and gpt-4 cannot run while this lasts."},
		{"four models", append(models("unavailable", "unavailable", "unavailable", "unavailable"), pool.ModelAvailability{ID: "new", Provider: pool.ProviderCodex, State: "available"}), "4 models cannot run while this lasts."},
		{"the provider", models("unavailable", "unavailable", "unavailable", "unavailable"), "Codex can take no requests while this lasts."},
		{"a reading that failed", nil, ""},
	} {
		if got := whatStops(pool.ProviderCodex, "Codex", all, tc.after); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	spent, pro := codexAccount("Spent", -100, pool.StateExhausted, 0, 100), codexAccount("Pro", 100, pool.StateReady, 0, 0)
	pause := []pool.Override{{Kind: pool.OverridePause, Account: "Pro.json", Provider: pool.ProviderCodex}}
	var out strings.Builder
	writeOverrides(&out, "pause", "Pro", overrideResult{Changed: true, Overrides: pause}, reply(pro, spent), "Codex can take no requests while this lasts.")
	contains(t, "pause", out.String(), "Paused Codex · Pro. Codex can take no requests while this lasts. In force now:", "conduit resume Pro.json")
	out.Reset()
	writeOverrides(&out, "pin", "Spent", overrideResult{Changed: true}, reply(pro, spent), "Codex can take no requests while this lasts.")
	if got := out.String(); got != "Codex now uses only Codex · Spent.\nIt cannot take requests yet: used up.\n" {
		t.Errorf("a pin on an empty account says %q", got)
	}
}

func TestClientsUseTheSameNumbersAsTheDashboard(t *testing.T) {
	models, none := []string{"gpt-6.2-sol", "gemini-4-neon-xhigh"}, []string{}
	var out strings.Builder
	writeClients(&out, []policy.ClientSummary{
		{Name: "app", Credits: "preserve", AllowedModels: &models, MaxConcurrent: 4, RequestsPerDay: 500, TokensPerDay: 5000000},
		{Name: "personal", Interactive: true, Credits: "inherit"},
		{Name: "off", Credits: "inherit", AllowedModels: &none},
	}, policy.MutablePoliciesFile{MaxConcurrent: 16, InteractiveReserved: 4}, policy.LedgerSnapshot{Day: "2026-12-24", Clients: map[string]policy.ClientCounter{
		"app": {Requests: 34, Tokens: 412000}, "personal": {Requests: 48, Tokens: 1420000, Active: 1},
	}})
	contains(t, "clients", out.String(), "app no preserve 0 of 4 34 of 500 412K of 5M Only gpt-6.2-sol, gemini-4-neon-xhigh", "personal yes inherit 1 48 1.42M",
		"May use no models.", "Up to 16 requests at once, 4 of them kept for interactive clients.")
	assertWidth(t, "clients", out.String())
}

func TestDiffClientPolicies(t *testing.T) {
	m1 := []string{"gpt-5.4"}
	m2 := []string{"gpt-5.4", "gpt-6-luna"}
	cur := policy.MutablePoliciesFile{
		Version:             1,
		MaxConcurrent:       16,
		InteractiveReserved: 4,
		Clients: map[string]policy.MutableClientPolicy{
			"app": {AllowedModels: &m1, Credits: "preserve", MaxConcurrent: 2, RequestsPerDay: 50},
		},
	}
	cand := policy.MutablePoliciesFile{
		Version:             1,
		MaxConcurrent:       20,
		InteractiveReserved: 4,
		Clients: map[string]policy.MutableClientPolicy{
			"app": {AllowedModels: &m2, Credits: "preserve", MaxConcurrent: 2, RequestsPerDay: 100},
		},
	}
	diffs := diffClientPolicies(cur, cand)
	if len(diffs) != 3 {
		t.Fatalf("expected 3 diffs (maxConcurrent, allowedModels, requestsPerDay), got %+v", diffs)
	}
}

func TestOfflinePreflightAndReplayFromDemoSnapshot(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	opsSrv := ops.NewServer(ops.ServerOptions{
		Demo:  true,
		NowFn: func() time.Time { return now },
	})
	ts := httptest.NewServer(opsSrv)
	defer ts.Close()

	// Pull /api/snapshot using httpGET helper
	raw, status, err := httpGET(ts.URL+"/api/snapshot", 10*time.Second)
	if err != nil || status != http.StatusOK {
		t.Fatalf("GET /api/snapshot = %d %v", status, err)
	}

	// Offline replay succeeds with zero network dependency
	snap, err := pool.ParseReplaySnapshot(raw)
	if err != nil {
		t.Fatalf("ParseReplaySnapshot: %v", err)
	}
	comp, err := pool.Replay(snap, nil, nil)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(comp.Decisions) == 0 {
		t.Fatal("expected non-empty replay decisions")
	}

	// Offline preflight on a model present in demo snapshot
	firstModel := ""
	for _, a := range snap.Accounts {
		if len(a.Models) > 0 {
			firstModel = a.Models[0]
			break
		}
	}
	if firstModel == "" {
		t.Fatal("demo snapshot has no models")
	}
	pf, err := evaluateOfflinePreflight(raw, firstModel, "")
	if err != nil {
		t.Fatalf("evaluateOfflinePreflight: %v", err)
	}
	if pf.Model != firstModel || pf.ReasonCode == "" {
		t.Fatalf("unexpected preflight result: %+v", pf)
	}

	if missing, err := evaluateOfflinePreflight(raw, "", "missing"); err != nil || missing.Ready || missing.ReasonCode != "provider_unavailable" {
		t.Fatalf("offline readiness for absent provider: %+v %v", missing, err)
	}

	// Verify control mutation helper works with CSRF against demo watches endpoint
	out, code, err := doControlMutation(http.MethodPost, ts.URL, "/api/v1/watches", map[string]any{
		"model": "gpt-unavailable-test",
		"note":  "unit test",
	})
	if err != nil || code != http.StatusOK {
		t.Fatalf("add watch mutation = %d %v %s", code, err, string(out))
	}
	var watchResp struct {
		Accepted bool              `json:"accepted"`
		Watches  []pool.ModelWatch `json:"watches"`
	}
	if err := json.Unmarshal(out, &watchResp); err != nil || !watchResp.Accepted || len(watchResp.Watches) != 1 {
		t.Fatalf("unexpected watch response: %s", string(out))
	}
}

func TestCLIOriginsAndControlRedirects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := `version: 1
listeners:
  local:
    addr: "[::1]:18317"
  control:
    addr: "127.0.0.1:18318"
    tls:
      cert_file: "fixture.crt"
      key_file: "fixture.key"
upstreams:
  test:
    kind: openai
    url: "http://127.0.0.1:1"
`
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONDUIT_CONFIG", path)
	t.Setenv("CONDUIT_CONTROL_URL", "")
	t.Setenv("CONDUIT_URL", "")
	if defaultControlURL() != "https://127.0.0.1:18318" || defaultGatewayURL() != "http://[::1]:18317" {
		t.Fatalf("configured CLI origins %q %q", defaultControlURL(), defaultGatewayURL())
	}
	t.Setenv("CONDUIT_CONTROL_URL", "http://localhost:9/")
	t.Setenv("CONDUIT_URL", "http://localhost:8/")
	if defaultControlURL() != "http://localhost:9" || defaultGatewayURL() != "http://localhost:8" {
		t.Fatal("ignored environment overrides")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dashboard":
			_, _ = w.Write([]byte(`{"csrfToken":"fixture"}`))
		case "/change":
			http.Redirect(w, r, "/destination", http.StatusTemporaryRedirect)
		default:
			t.Error("followed control redirect")
		}
	}))
	defer srv.Close()
	if _, code, err := doControlMutation("POST", srv.URL, "/change", map[string]string{"name": "test"}); err != nil || code != 307 {
		t.Fatalf("redirect: %d %v", code, err)
	}
}

func TestControlResponsesStayBoundedAndPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dashboard":
			w.Write([]byte(`{"csrfToken":"fixture"}`))
		case "/save":
			http.Error(w, "fixture-private-details", 503)
		case "/conflict":
			w.WriteHeader(409)
			w.Write([]byte(`{"error":"revision conflict","details":"fixture-private-details"}`))
		case "/large":
			w.Write([]byte(strings.Repeat(" ", 4<<20) + "{}"))
		}
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/save": "HTTP 503", "/conflict": "revision conflict"} {
		raw, _, err := doControlMutation("POST", srv.URL, path, nil)
		if err != nil || !json.Valid(raw) || !strings.Contains(string(raw), want) || strings.Contains(string(raw), "fixture-private") {
			t.Errorf("%s returned an unexpected diagnostic", path)
		}
	}
	if b, _, err := httpGET(srv.URL+"/large", 10*time.Second); err == nil || b != nil {
		t.Error("returned a truncated control response")
	}
}
