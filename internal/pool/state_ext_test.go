package pool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSettingsNamesAndWatchesSurviveRestart(t *testing.T) {
	var exhausted atomic.Bool
	exhausted.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{"name": "codex-main.json", "auth_index": "idx1", "provider": "codex", "email": "main@example.test"},
				},
			})
		case "/v8/management/credentials/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{{"id": "gpt-6-astra"}, {"id": "gpt-6-luna"}},
			})
		case "/v8/management/requests/api-call":
			weeklyUsed := 100.0
			if !exhausted.Load() {
				weeklyUsed = 20.0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body": map[string]any{
					"plan_type": "pro",
					"rate_limit": map[string]any{
						"primary_window":   map[string]any{"used_percent": 15.0, "reset_at": time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC).Unix(), "limit_window_seconds": 18000},
						"secondary_window": map[string]any{"used_percent": weeklyUsed, "reset_at": time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC).Unix(), "limit_window_seconds": 604800},
					},
					"credits": map[string]any{"has_credits": false},
				},
			})
		case "/v8/management/credentials/fields":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	mgmt := NewManagementClient(srv.URL, "k", srv.Client())

	c1 := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now })
	if err := c1.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}

	// Update settings, rename account, and add a model recovery watch.
	custom := DefaultPolicySettings()
	custom.IntervalSeconds = 300
	custom.CodexCreditModels = []string{} // preserve all credits
	if _, err := c1.UpdateSettings(custom, c1.Snapshot().SettingsRevision); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if _, err := c1.SetDisplayName("codex-main.json", "Work Codex"); err != nil {
		t.Fatalf("SetDisplayName: %v", err)
	}
	if _, err := c1.AddWatch("gpt-6-astra", false, "waiting for weekly reset"); err != nil {
		t.Fatalf("AddWatch: %v", err)
	}

	// Simulate process restart with fresh Controller initialized with default config settings.
	c2 := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now.Add(2 * time.Minute) })
	snap := c2.Snapshot()
	if snap.Settings.IntervalSeconds != 300 || len(snap.Settings.CodexCreditModels) != 0 {
		t.Fatalf("saved settings did not survive restart: %+v", snap.Settings)
	}
	if len(snap.Accounts) != 1 || snap.Accounts[0].DisplayName != "Work Codex" {
		t.Fatalf("displayName did not survive restart: %+v", snap.Accounts)
	}
	if len(c2.Watches()) != 1 || c2.Watches()[0].Model != "gpt-6-astra" {
		t.Fatalf("watches did not survive restart: %+v", c2.Watches())
	}

	// Now allowance recovers -> watch fires once and clears.
	var fired []WatchCompletion
	c2.OnWatchCompleted(func(wc WatchCompletion) {
		fired = append(fired, wc)
	})
	exhausted.Store(false)
	if err := c2.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].Model != "gpt-6-astra" || fired[0].State != "available" {
		t.Fatalf("expected watch completion for gpt-6-astra, got %+v", fired)
	}
	if len(c2.Watches()) != 0 {
		t.Fatalf("completed watch should be removed, remaining: %+v", c2.Watches())
	}
	if c2.Snapshot().Accounts[0].DisplayName != "Work Codex" {
		t.Fatalf("displayName lost after RunPass: %+v", c2.Snapshot().Accounts[0])
	}
}

func TestOfflineReplayAndStaleExpiration(t *testing.T) {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	usageAt := at.Add(-2 * time.Minute).UTC().Format(time.RFC3339)
	bal := 50.0
	reset := at.Add(48 * time.Hour).UnixMilli()

	snap := ReplaySnapshot{
		Version:  1,
		At:       at.UTC().Format(time.RFC3339),
		Settings: DefaultPolicySettings(), // allows gpt-6-luna on credits
		Accounts: []AccountStatus{
			{
				ID:             "codex-account-1",
				Name:           "codex-account-1",
				Provider:       ProviderCodex,
				State:          StateCredits,
				Priority:       -10,
				Models:         []string{"gpt-6-luna", "gpt-6.2-sol"},
				ExcludedModels: []string{"gpt-6.2-sol"},
				UsageAt:        &usageAt,
				Usage: &Usage{
					Provider: ProviderCodex,
					Weekly:   &UsageWindow{UsedPercent: 100, ResetsAt: &reset},
					Credits:  &CreditInfo{HasCredits: true, Balance: &bal},
				},
			},
		},
	}

	// Candidate switches to preserve-all credits (empty allowlist) -> excludes ["*"].
	cand := DefaultPolicySettings()
	cand.CodexCreditModels = []string{}
	comp, err := Replay(snap, &cand, nil)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if len(comp.VsRecorded) != 1 || len(comp.VsRecorded[0].After.ExcludedModels) != 1 || comp.VsRecorded[0].After.ExcludedModels[0] != "*" {
		t.Fatalf("expected preserve-all diff, got %+v", comp.VsRecorded)
	}

	// Replaying 2 hours later expires the 2m-old reading into unknown state.
	later := at.Add(2 * time.Hour)
	staleComp, err := Replay(snap, nil, &later)
	if err != nil {
		t.Fatalf("stale Replay: %v", err)
	}
	if len(staleComp.Decisions) != 1 || staleComp.Decisions[0].State != StateUnknown {
		t.Fatalf("expected stale reading to become unknown, got %+v", staleComp.Decisions)
	}
}
