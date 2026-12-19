package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBurnOrderRankingHeadroomCreditsAndClaudeGuard(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	soon := now.Add(6 * time.Hour).UnixMilli()
	later := now.Add(48 * time.Hour).UnixMilli()
	sessReset := now.Add(2 * time.Hour).UnixMilli()
	bal := 120.0
	extraOff := false
	extraOn := true

	accounts := []AccountInput{
		// Codex A: resets later, plenty of 5h headroom -> should rank behind Codex B (resets sooner)
		{
			Name: "codex-later", Provider: ProviderCodex,
			Models: []string{"gpt-6-luna", "gpt-6.2-sol"},
			Usage:  &Usage{Provider: ProviderCodex, Session: &UsageWindow{UsedPercent: 30, ResetsAt: &sessReset}, Weekly: &UsageWindow{UsedPercent: 40, ResetsAt: &later}},
		},
		// Codex B: resets sooner, plenty of 5h headroom -> TOP priority (100)
		{
			Name: "codex-soon", Provider: ProviderCodex,
			Models: []string{"gpt-6-luna", "gpt-6.2-sol"},
			Usage:  &Usage{Provider: ProviderCodex, Session: &UsageWindow{UsedPercent: 25, ResetsAt: &sessReset}, Weekly: &UsageWindow{UsedPercent: 50, ResetsAt: &soon}},
		},
		// Codex C: resets soonest, BUT 5h window is 94% (>= 90%) -> demoted behind headroom accounts (98)
		{
			Name: "codex-nearly-full", Provider: ProviderCodex,
			Models: []string{"gpt-6-luna", "gpt-6.2-sol"},
			Usage:  &Usage{Provider: ProviderCodex, Session: &UsageWindow{UsedPercent: 94, ResetsAt: &sessReset}, Weekly: &UsageWindow{UsedPercent: 20, ResetsAt: &soon}},
		},
		// Codex D: weekly 100% -> on credits -> only gpt-6-luna allowed (-10)
		{
			Name: "codex-credits", Provider: ProviderCodex,
			Models: []string{"gpt-6-luna", "gpt-6.2-sol"},
			Usage: &Usage{
				Provider: ProviderCodex,
				Weekly:   &UsageWindow{UsedPercent: 100, ResetsAt: &later},
				Credits:  &CreditInfo{HasCredits: true, Balance: &bal},
			},
		},
		// Claude A: extraUsage disabled -> ready
		{
			Name: "claude-safe", Provider: ProviderClaude,
			Models:  []string{"claude-opus-5-5", "claude-sonnet-5-5"},
			UsageAt: &now,
			Usage:   &Usage{Provider: ProviderClaude, ExtraUsageEnabled: &extraOff, Session: &UsageWindow{UsedPercent: 15, ResetsAt: &sessReset}, Weekly: &UsageWindow{UsedPercent: 30, ResetsAt: &soon}},
		},
		// Claude B: extraUsage ENABLED -> blocked fail-closed (excludedModels: ["*"])
		{
			Name: "claude-paid-risk", Provider: ProviderClaude,
			Models:  []string{"claude-opus-5-5", "claude-sonnet-5-5"},
			UsageAt: &now,
			Usage:   &Usage{Provider: ProviderClaude, ExtraUsageEnabled: &extraOn, Session: &UsageWindow{UsedPercent: 10, ResetsAt: &sessReset}, Weekly: &UsageWindow{UsedPercent: 10, ResetsAt: &soon}},
		},
	}

	settings := DefaultPolicySettings()
	decisions := Decide(accounts, settings, now)
	byName := make(map[string]Decision)
	for _, d := range decisions {
		byName[d.Name] = d
	}

	if byName["codex-soon"].Priority != 100 || byName["codex-later"].Priority != 99 || byName["codex-nearly-full"].Priority != 98 {
		t.Fatalf("unexpected codex ready order: soon=%d later=%d nearlyFull=%d",
			byName["codex-soon"].Priority, byName["codex-later"].Priority, byName["codex-nearly-full"].Priority)
	}
	if byName["codex-credits"].State != StateCredits || len(byName["codex-credits"].ExcludedModels) != 1 || byName["codex-credits"].ExcludedModels[0] != "gpt-6.2-sol" {
		t.Fatalf("unexpected codex credit decision: %+v", byName["codex-credits"])
	}
	if len(byName["claude-safe"].ExcludedModels) != 0 {
		t.Fatalf("claude-safe should not exclude models: %+v", byName["claude-safe"])
	}
	if len(byName["claude-paid-risk"].ExcludedModels) != 1 || byName["claude-paid-risk"].ExcludedModels[0] != "*" {
		t.Fatalf("claude-paid-risk should fail closed with [*]: %+v", byName["claude-paid-risk"])
	}
}

func TestControllerPassAgainstFakeCLIProxyAPI(t *testing.T) {
	var patched []CredentialPatch
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mgmt-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{"name": "claude-primary.json", "auth_index": "idx1", "provider": "claude", "email": "primary@example.test", "priority": 0},
				},
			})
		case "/v8/management/credentials/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{{"id": "claude-opus-5-5"}, {"id": "claude-sonnet-5-5"}},
			})
		case "/v8/management/requests/api-call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body": map[string]any{
					"five_hour":   map[string]any{"utilization": 22.0, "resets_at": "2026-12-11T15:00:00Z"},
					"seven_day":   map[string]any{"utilization": 45.0, "resets_at": "2026-12-14T00:00:00Z"},
					"extra_usage": map[string]any{"is_enabled": false},
				},
			})
		case "/v8/management/credentials/fields":
			var p CredentialPatch
			_ = json.NewDecoder(r.Body).Decode(&p)
			patched = append(patched, p)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	mgmt := NewManagementClient(srv.URL, "mgmt-test-key", srv.Client())
	ctrl := NewController(mgmt, DefaultPolicySettings(), t.TempDir(), false, nil, func() time.Time { return now })

	if err := ctrl.RunPass(context.Background(), true); err != nil {
		t.Fatalf("RunPass: %v", err)
	}
	if len(patched) != 1 || patched[0].Name != "claude-primary.json" || *patched[0].Priority != 100 {
		t.Fatalf("unexpected patches: %+v", patched)
	}
	snap := ctrl.Snapshot()
	if len(snap.Accounts) != 1 || snap.Accounts[0].State != StateReady {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	avail := ComputeAvailability(snap.Accounts, now)
	if len(avail) != 2 || avail[0].State != "available" {
		t.Fatalf("unexpected availability: %+v", avail)
	}
}

func TestCreditPreserveBlockedMatchesComputeAvailability(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	resetSoon := now.Add(90 * time.Minute).UnixMilli()
	resetLater := now.Add(6 * time.Hour).UnixMilli()
	usageAt := now.Add(-2 * time.Minute).UTC().Format(time.RFC3339)

	accounts := []AccountStatus{
		// Model "m-avail": ready account exists -> NOT blocked
		{
			Name: "codex-ready", Provider: ProviderCodex, State: StateReady, Priority: 100,
			Models: []string{"m-avail", "m-excl-ready"}, ExcludedModels: []string{"m-excl-ready"},
			UsageAt: &usageAt, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 30, ResetsAt: &resetLater}},
		},
		// Model "m-excl-ready": ready account excludes it, credit account serves it -> BLOCKED (restricted) with resetSoon
		{
			Name: "codex-credit", Provider: ProviderCodex, State: StateCredits, Priority: -10,
			Models: []string{"m-avail", "m-excl-ready", "m-only-credit"}, ExcludedModels: []string{},
			UsageAt: &usageAt, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 100, ResetsAt: &resetSoon}},
		},
		// Model "m-cooldown": credit account is on proxy cooldown -> unavailable (NOT restricted)
		{
			Name: "codex-cd", Provider: ProviderCodex, State: StateCredits, Priority: -11,
			Models:    []string{"m-cooldown"},
			Cooldowns: []ProxyCooldown{{Scope: "model", Model: "m-cooldown", RetryAt: resetSoon, Reason: "rate-limit"}},
			UsageAt:   &usageAt, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 100, ResetsAt: &resetLater}},
		},
	}

	idx := buildAvailabilityIndex(accounts)
	avail := ComputeAvailability(accounts, now)
	for _, m := range avail {
		wantBlocked := m.State == "restricted"
		wantRetry := 0
		if wantBlocked && m.NextResetAt != nil {
			if rem := time.UnixMilli(*m.NextResetAt).Sub(now); rem > 0 {
				wantRetry = int(math.Ceil(rem.Seconds()))
			}
		}
		gotBlocked, gotRetry := idx.creditPreserveBlocked(m.ID, now)
		if gotBlocked != wantBlocked || gotRetry != wantRetry {
			t.Errorf("model %q: got (%v, %d), want (%v, %d)", m.ID, gotBlocked, gotRetry, wantBlocked, wantRetry)
		}
	}
	if b, r := idx.creditPreserveBlocked("unknown-model", now); b || r != 0 {
		t.Errorf("unknown model got (%v, %d), want (false, 0)", b, r)
	}
}

func TestAppendAvailabilityJSONParity(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	usageAt := now.Add(-90 * time.Second).UTC().Format(time.RFC3339)
	resetSoon := now.Add(30 * time.Minute).UnixMilli()
	resetLater := now.Add(4 * time.Hour).UnixMilli()
	bal := 25.0

	accounts := []AccountStatus{
		{
			ID: "c1", Name: "c1", DisplayName: "Codex <Main> & \"1\"\xff\ufffd", Provider: ProviderCodex, State: StateReady, Priority: 100,
			Models: []string{"m-avail", "m-ambig"}, UsageAt: &usageAt,
			Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 30, ResetsAt: &resetLater}},
		},
		{
			ID: "c2", Name: "c2", Provider: ProviderCodex, State: StateCredits, Priority: -10,
			Models: []string{"m-avail", "m-credit", "m-unavail"}, ExcludedModels: []string{"m-unavail"}, UsageAt: &usageAt,
			Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 100, ResetsAt: &resetSoon}, Credits: &CreditInfo{HasCredits: true, Balance: &bal}},
		},
		{
			ID: "c3", Name: "c3", Provider: ProviderCodex, State: StateExhausted, Priority: -100,
			Models:    []string{"m-credit", "m-unavail", "m-cd"},
			Cooldowns: []ProxyCooldown{{Scope: "model", Model: "m-cd", RetryAt: resetSoon, Reason: "rate-limit"}},
			UsageAt:   &usageAt, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 100, ResetsAt: &resetLater}},
		},
		{
			ID: "cl1", Name: "cl1", Provider: ProviderClaude, State: StateUnknown, Priority: 0,
			Models: []string{"m-ambig", "m-unk"}, Stale: true, Error: "timeout",
		},
	}

	all := ComputeAvailability(accounts, now)
	want, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	idx := buildAvailabilityIndex(accounts)
	got := idx.appendAvailabilityJSON(nil, now)
	if !bytes.Equal(got, want) {
		t.Fatalf("appendAvailabilityJSON mismatch:\ngot:  %s\nwant: %s", got, want)
	}
	for _, m := range all {
		one, ok := idx.computeOne(m.ID, now)
		if !ok {
			t.Fatalf("computeOne(%q) returned ok=false", m.ID)
		}
		gotOne, _ := json.Marshal(one)
		wantOne, _ := json.Marshal(m)
		if !bytes.Equal(gotOne, wantOne) {
			t.Fatalf("computeOne(%q) mismatch:\ngot:  %s\nwant: %s", m.ID, gotOne, wantOne)
		}
	}
	if _, ok := idx.computeOne("no-such-model", now); ok {
		t.Fatal("computeOne returned ok=true for missing model")
	}
}
