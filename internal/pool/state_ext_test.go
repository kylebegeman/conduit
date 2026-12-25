package pool

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	c2.EnableDesktopAlerts()
	var fired []WatchCompletion
	c2.OnWatchCompleted(func(wc WatchCompletion) {
		fired = append(fired, wc)
	})
	exhausted.Store(false)
	c2.SetWatchCooldownCheck(func(model string) bool { return model == "gpt-6-astra" })
	if err := c2.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 0 || len(c2.Watches()) != 1 {
		t.Fatal("watch fired while the gateway was still cooling down")
	}
	if _, err := c2.AddWatch("gpt-6-astra", false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.AddWatch("gpt-6-luna", false, ""); err == nil {
		t.Fatal("sibling inherited the cooldown")
	}
	c2.SetWatchCooldownCheck(nil)
	if err := c2.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(fired) != 1 || fired[0].Model != "gpt-6-astra" || fired[0].State != "available" {
		t.Fatalf("expected watch completion for gpt-6-astra, got %+v", fired)
	}
	if len(c2.Watches()) != 0 {
		t.Fatalf("completed watch should be removed, remaining: %+v", c2.Watches())
	}
	restart := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now.Add(3 * time.Minute) })
	if len(restart.RecentRecoveries()) != 0 {
		t.Fatal("notification history available without opt-in")
	}
	restart.EnableDesktopAlerts()
	if pending := restart.RecentRecoveries(); len(pending) != 1 || pending[0].Model != "gpt-6-astra" || pending[0].Note != "" {
		t.Fatal("completion was lost between polls")
	}
	later := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now.Add(time.Hour) })
	later.EnableDesktopAlerts()
	if len(later.RecentRecoveries()) != 0 {
		t.Fatal("expired watch replayed")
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

// Switching banked resets on saves that and nothing else. What config.yaml says about paid
// credits must not be frozen by it.
func TestSwitchingBankedResetsLeavesTheRestToConfig(t *testing.T) {
	dir := t.TempDir()
	start := func(models ...string) *Controller {
		config := DefaultPolicySettings()
		config.CodexCreditModels = append([]string{}, models...)
		return NewController(NewManagementClient("http://engine.invalid", "fixture", &http.Client{}), config, dir, false, nil, nil)
	}
	c := start("*")
	if err := c.SetBankedResets(true, 720); err != nil {
		t.Fatal(err)
	}
	c = start() // config.yaml now allows no paid credits.
	if got := c.Snapshot().Settings; len(got.CodexCreditModels) != 0 || !got.UseBankedResets || got.BankedResetLeadMinutes != 720 {
		t.Fatalf("after a change in config.yaml: %+v", got)
	}
	// Saved in the dashboard, the others count, and the switch leaves them alone.
	saved := c.Snapshot().Settings
	saved.CodexCreditModels = []string{"gpt-5"}
	if _, err := c.UpdateSettings(saved, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.SetBankedResets(false, 5); err != nil {
		t.Fatal(err)
	}
	if got := start("*").Snapshot().Settings; !slices.Equal(got.CodexCreditModels, []string{"gpt-5"}) || got.UseBankedResets || got.BankedResetLeadMinutes != 5 {
		t.Errorf("after saving in the dashboard: %+v", got)
	}
	for _, minutes := range []int{0, 4, 2881} {
		if c.SetBankedResets(true, minutes) == nil {
			t.Errorf("%d minutes were taken", minutes)
		}
	}
}

// A replay puts the accounts in the order the gateway did, and their banked resets are part of that.
func TestReplayCountsBankedResets(t *testing.T) {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	account := func(name string, resetsIn time.Duration, resets ...BankedReset) AccountStatus {
		usage := &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 60, ResetsAt: new(at.Add(resetsIn).UnixMilli())}, BankedResets: len(resets)}
		return AccountStatus{ID: name, Name: name, Provider: ProviderCodex, State: StateReady, UsageAt: new(at.Format(time.RFC3339)), Usage: usage,
			ResetCredits: &ResetCreditsInfo{CheckedAt: at.Format(time.RFC3339), AvailableCount: len(resets), Resets: resets}}
	}
	snap := ReplaySnapshot{Version: 1, At: at.Format(time.RFC3339), Settings: DefaultPolicySettings(), Accounts: []AccountStatus{
		account("sooner", 3*24*time.Hour), account("banked", 5*24*time.Hour, BankedReset{ID: "reset-1", ExpiresAt: at.Add(24 * time.Hour).Format(time.RFC3339)})}}
	for automatic, first := range map[bool]string{false: "sooner", true: "banked"} {
		settings := snap.Settings
		settings.UseBankedResets = automatic
		replayed, err := Replay(snap, &settings, nil)
		if err != nil {
			t.Fatal(err)
		}
		best := slices.MaxFunc(replayed.Decisions, func(a, b Decision) int { return a.Priority - b.Priority })
		if best.Name != first {
			t.Errorf("automatic %v: %s goes first, want %s", automatic, best.Name, first)
		}
	}
}

func TestCredentialPatchClearsExcludedModelsAndLoginRejectedSurvivesBackoffAndRestart(t *testing.T) {
	var mu sync.Mutex
	var rawPatches []string
	var apiStatus atomic.Int32
	apiStatus.Store(200)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{"name": "claude-a.json", "auth_index": "idx1", "provider": "claude", "email": "a@example.test"},
				},
			})
		case "/v8/management/credentials/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{{"id": "claude-opus-4.5"}, {"id": "claude-sonnet-4.5"}},
			})
		case "/v8/management/requests/api-call":
			code := int(apiStatus.Load())
			if code == 401 {
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 401, "body": `{"error":"unauthorized"}`})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body": map[string]any{
					"five_hour":   map[string]any{"utilization": 20.0, "resets_at": "2026-12-11T15:00:00Z"},
					"seven_day":   map[string]any{"utilization": 40.0, "resets_at": "2026-12-14T00:00:00Z"},
					"extra_usage": map[string]any{"is_enabled": false},
				},
			})
		case "/v8/management/credentials/fields":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			rawPatches = append(rawPatches, string(body))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	mgmt := NewManagementClient(srv.URL, "k", srv.Client())
	ctrl := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, clock)

	// Pass 1: healthy ready account
	if err := ctrl.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	// Pause -> excludes ["*"]
	ctrl.SetOverrides([]Override{{Kind: OverridePause, Account: "claude-a.json", Provider: ProviderClaude}})
	if err := ctrl.RunPass(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	// Resume -> MUST send explicit "excluded_models":[] to clear upstream exclusion!
	ctrl.SetOverrides(nil)
	if err := ctrl.RunPass(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	lastPatch := rawPatches[len(rawPatches)-1]
	mu.Unlock()
	if !strings.Contains(lastPatch, `"excluded_models":[]`) {
		t.Fatalf("expected explicit empty excluded_models array in PATCH body, got %s", lastPatch)
	}

	// Now provider rejects login (401) -> enters backoff pause as StateSignedOut
	apiStatus.Store(401)
	now = now.Add(2 * time.Minute)
	if err := ctrl.RunPass(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if st := ctrl.Snapshot().Accounts[0].State; st != StateSignedOut {
		t.Fatalf("expected signed-out after 401, got %s", st)
	}

	// 2 minutes later (still inside 10-minute backoff), another pass MUST keep StateSignedOut
	now = now.Add(2 * time.Minute)
	if err := ctrl.RunPass(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if a := ctrl.Snapshot().Accounts[0]; a.State != StateSignedOut || !a.LoginRejected {
		t.Fatalf("signed-out account bounced out of signed-out during backoff: %+v", a)
	}

	// Restart controller during backoff -> MUST still stay StateSignedOut
	ctrl2 := NewController(mgmt, DefaultPolicySettings(), stateDir, false, nil, clock)
	now = now.Add(1 * time.Minute)
	if err := ctrl2.RunPass(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if a := ctrl2.Snapshot().Accounts[0]; a.State != StateSignedOut || !a.LoginRejected {
		t.Fatalf("signed-out account lost state after restart during backoff: %+v", a)
	}
}

func TestAntigravityModelWindowsAvailabilityAndClaudeDotScope(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	u, err := ParseAntigravityUsage([]byte(`{
		"models": {
			"gemini-4-flash": {"quotaInfo": {"remainingFraction": 0.80, "resetTime": "2026-12-11T13:00:00Z"}},
			"gemini-4-neon-xhigh": {"quotaInfo": {"remainingFraction": 0.35, "resetTime": "2026-12-11T13:00:00Z"}}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseAntigravityUsage: %v", err)
	}
	if u.Weekly != nil || len(u.Windows) != 2 || u.Windows[1].Kind != "model" || u.Windows[1].UsedPercent != 65 {
		t.Fatalf("expected independent Google model windows without a weekly estimate, got %+v", u)
	}
	if len(u.SupportedModels) != 2 || u.SupportedModels[0] != "gemini-4-flash" {
		t.Fatalf("expected sorted SupportedModels, got %+v", u.SupportedModels)
	}

	// Each model gets a single notice when no shared summary is available.
	stamp := now.Format(time.RFC3339)
	notices := ComputeResetWindows([]AccountStatus{{
		ID: "ag-1", Name: "ag-1", Provider: ProviderAntigravity, State: StateReady, Usage: u, UsageAt: &stamp,
	}}, DefaultPolicySettings(), now)
	if len(notices) != 2 {
		t.Fatalf("expected two model notices, got %+v", notices)
	}
	for _, n := range notices {
		if n.Window == "weekly" {
			t.Fatalf("unexpected duplicate synthetic weekly notice for Antigravity: %+v", notices)
		}
	}

	// EvaluateAccountForModel: paused account with partial Applied.ExcludedModels must stay excluded,
	// and account lacking a model in its non-empty catalog is model-unsupported.
	avail := ComputeAvailability([]AccountStatus{
		{
			ID: "codex-a", Name: "codex-a", Provider: ProviderCodex, State: StateReady, Priority: 100,
			UsageAt: &stamp, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 10}},
			Models:         []string{"gpt-6-luna", "gpt-6.2-sol"},
			ExcludedModels: []string{"*"},
			Applied:        &AppliedPolicy{Priority: 100, ExcludedModels: []string{"gpt-6.2-sol"}},
			Reason:         "paused by you",
		},
		{
			ID: "codex-b", Name: "codex-b", Provider: ProviderCodex, State: StateReady, Priority: 99,
			UsageAt: &stamp, Usage: &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: 10}},
			Models: []string{"gpt-6-luna"},
		},
	}, now)
	for _, m := range avail {
		if m.ID == "gpt-6-luna" {
			if m.EligibleCount != 1 || m.PrimaryAccount != "codex-b" {
				t.Fatalf("paused codex-a should not be eligible for gpt-6-luna: %+v", m)
			}
		}
		if m.ID == "gpt-6.2-sol" {
			if m.EligibleCount != 0 {
				t.Fatalf("codex-b does not expose gpt-6.2-sol and codex-a is paused: %+v", m)
			}
		}
	}

	// Claude dot-version model matched by normalized scope token ("Opus 4.5" -> "opus-4-5")
	extraOff := false
	decs := Decide([]AccountInput{{
		Name: "claude-dot", Provider: ProviderClaude, Models: []string{"claude-opus-4.5", "claude-sonnet-4.5"},
		UsageAt: &now,
		Usage: &Usage{
			Provider:          ProviderClaude,
			ExtraUsageEnabled: &extraOff,
			Weekly:            &UsageWindow{UsedPercent: 30},
			Scoped:            []ScopedLimit{{Model: "Opus 4.5", UsedPercent: 100}},
		},
	}}, DefaultPolicySettings(), now)
	if len(decs) != 1 || len(decs[0].ExcludedModels) != 1 || decs[0].ExcludedModels[0] != "claude-opus-4.5" {
		t.Fatalf("expected claude-opus-4.5 excluded by Opus 4.5 scope, got %+v", decs)
	}
}

func TestHistoryRingWraparoundRetentionAndDirtyPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	cur := now
	ctrl := NewController(nil, DefaultPolicySettings(), dir, false, nil, func() time.Time { return cur })
	ctrl.snapshot.Accounts = []AccountStatus{{ID: "a1", Name: "a1", Provider: ProviderCodex}}
	ctrl.rebuildAvailIndexLocked()

	// Append > maxHistoryPoints monotonically across 2 accounts to force ring wraparound.
	total := maxHistoryPoints + 25
	start := now.Add(-48 * time.Hour)
	for i := 0; i < total; i++ {
		ts := start.Add(time.Duration(i) * time.Second)
		cur = ts
		acct := "a1"
		if i%2 == 1 {
			acct = "a2"
		}
		ctrl.mu.Lock()
		ctrl.appendHistoryLocked(acct, ProviderCodex, &Usage{
			Provider: ProviderCodex,
			Session:  &UsageWindow{UsedPercent: float64(i % 100)},
		}, ts)
		ctrl.mu.Unlock()
	}
	ctrl.mu.Lock()
	if ctrl.histCount != maxHistoryPoints {
		ctrl.mu.Unlock()
		t.Fatalf("expected histCount=%d, got %d", maxHistoryPoints, ctrl.histCount)
	}
	if ctrl.histHead == 0 {
		ctrl.mu.Unlock()
		t.Fatalf("expected wrapped ring with histHead>0, got 0")
	}
	ctrl.persistStateLocked()
	if ctrl.historyDirty {
		ctrl.mu.Unlock()
		t.Fatalf("expected historyDirty cleared after persistStateLocked")
	}
	ctrl.mu.Unlock()

	// Querying wrapped ring for all and single account should match monotonic order.
	all := ctrl.History("", 168)
	if len(all) != maxHistoryPoints {
		t.Fatalf("expected %d points from History('', 168), got %d", maxHistoryPoints, len(all))
	}
	for i := 1; i < len(all); i++ {
		if all[i].At < all[i-1].At {
			t.Fatalf("history out of order at %d: %d < %d", i, all[i].At, all[i-1].At)
		}
	}
	a1Only := ctrl.History("a1", 1)
	if len(a1Only) == 0 {
		t.Fatal("expected non-empty 1h history for a1")
	}
	cutoff1h := cur.Add(-time.Hour).UnixMilli()
	for _, pt := range a1Only {
		if pt.Account != "a1" || pt.At < cutoff1h {
			t.Fatalf("unexpected point in a1 1h history: %+v", pt)
		}
	}

	// Verify SetDisplayName does NOT rewrite history.json when history is clean.
	histPath := filepath.Join(dir, "state", "history.json")
	pastTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(histPath, pastTime, pastTime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if _, err := ctrl.SetDisplayName("a1", "Renamed A1"); err != nil {
		t.Fatalf("SetDisplayName: %v", err)
	}
	info, err := os.Stat(histPath)
	if err != nil {
		t.Fatalf("stat history.json: %v", err)
	}
	if !info.ModTime().Equal(pastTime) {
		t.Fatalf("SetDisplayName unexpectedly rewrote clean history.json (mtime=%v)", info.ModTime())
	}

	// Reload from disk and verify wrapped history persisted intact.
	ctrl2 := NewController(nil, DefaultPolicySettings(), dir, false, nil, func() time.Time { return cur })
	reloaded := ctrl2.History("", 168)
	if len(reloaded) != maxHistoryPoints {
		t.Fatalf("expected %d reloaded points, got %d", maxHistoryPoints, len(reloaded))
	}
	if reloaded[0].At != all[0].At || reloaded[len(reloaded)-1].At != all[len(all)-1].At {
		t.Fatalf("reloaded history range mismatch: got [%d..%d] want [%d..%d]",
			reloaded[0].At, reloaded[len(reloaded)-1].At, all[0].At, all[len(all)-1].At)
	}

	// Retention eviction: jump forward 8 days and append one point -> old points evicted.
	cur = cur.Add(8 * 24 * time.Hour)
	ctrl2.mu.Lock()
	ctrl2.appendHistoryLocked("a1", ProviderCodex, &Usage{Provider: ProviderCodex}, cur)
	gotCount := ctrl2.histCount
	ctrl2.mu.Unlock()
	if gotCount != 1 {
		t.Fatalf("expected 1 point after 8d retention eviction, got %d", gotCount)
	}

	// Backward clock jump fallback: append older timestamp and verify History still finds all valid points.
	older := cur.Add(-30 * time.Minute)
	ctrl2.mu.Lock()
	ctrl2.appendHistoryLocked("a2", ProviderCodex, &Usage{Provider: ProviderCodex}, older)
	ctrl2.mu.Unlock()
	both := ctrl2.History("", 2)
	if len(both) != 2 {
		t.Fatalf("expected 2 points after backward clock jump, got %d", len(both))
	}
}

func TestSettingsPersistenceFailureLeavesPreviousPolicy(t *testing.T) {
	dir := t.TempDir()
	c := NewController(nil, DefaultPolicySettings(), dir, false, nil, nil)
	snap := c.Snapshot()
	if err := os.MkdirAll(filepath.Join(dir, "state", "settings.json"), 0700); err != nil {
		t.Fatal(err)
	}
	candidate := snap.Settings
	candidate.ClaudeRequireExtraUsageDisabled = false
	if _, err := c.UpdateSettings(candidate, snap.SettingsRevision); err == nil {
		t.Fatal("settings save unexpectedly succeeded")
	}
	after := c.Snapshot()
	if after.SettingsRevision != snap.SettingsRevision || !after.Settings.ClaudeRequireExtraUsageDisabled {
		t.Fatal("policy changed on failed save")
	}
}

func TestDurableMutationsRejectFailedWritesAndStaleEdits(t *testing.T) {
	dir := t.TempDir()
	c := NewController(nil, DefaultPolicySettings(), dir, false, nil, nil)
	c.snapshot.Accounts = []AccountStatus{{Name: "test.json", Provider: ProviderCodex}}
	rule := Override{Account: "test.json", Kind: OverridePause, Provider: ProviderCodex}
	if err := c.CompareAndSetOverrides(nil, []Override{rule}); err != nil {
		t.Fatal(err)
	}
	if err := c.CompareAndSetOverrides(nil, nil); err != ErrOverridesChanged {
		t.Fatalf("stale edit: %v", err)
	}
	if _, err := c.AddWatch("existing", false, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "state"), filepath.Join(dir, "unavailable")); err != nil {
		t.Fatal(err)
	}
	if c.SetOverrides(nil) == nil || len(c.Overrides()) != 1 {
		t.Fatal("forgot unsaved pause")
	}
	if _, err := c.SetDisplayName("test.json", "unsaved"); err == nil || c.Snapshot().Accounts[0].DisplayName != "" {
		t.Fatal("accepted unsaved label")
	}
	if _, err := c.AddWatch("unsaved", false, ""); err == nil {
		t.Fatal("accepted unsaved watch")
	}
	if removed, err := c.RemoveWatch("existing"); err == nil || removed {
		t.Fatal("forgot unsaved watch")
	}
	if list := c.Watches(); len(list) != 1 || list[0].Model != "existing" {
		t.Fatalf("watches changed: %v", list)
	}
}

func TestReplayRequiresUsableTimestampsAndHonorsStaleFlag(t *testing.T) {
	at := time.Now().UTC().Format(time.RFC3339)
	for _, stamp := range []*string{nil, new("bad"), &at} {
		a := AccountStatus{Name: "test", Provider: ProviderCodex, Usage: &Usage{Provider: ProviderCodex}, UsageAt: stamp, Stale: stamp == &at, Applied: &AppliedPolicy{ExcludedModels: []string{"*"}}}
		got, err := Replay(ReplaySnapshot{At: at, Accounts: []AccountStatus{a}}, nil, nil)
		if err != nil || got.Decisions[0].State != StateUnknown || len(got.Decisions[0].ExcludedModels) != 1 || got.Decisions[0].ExcludedModels[0] != "*" {
			t.Fatalf("stale snapshot granted routing: %+v %v", got, err)
		}
	}
}

func TestManagementDoesNotReplayPrivateRequestsAtRedirects(t *testing.T) {
	var reached atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			reached.Store(true)
			return
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	m := NewManagementClient(srv.URL, "fixture", srv.Client())
	if err := m.RemoveCredential(t.Context(), "synthetic.json"); err == nil || reached.Load() || strings.Contains(err.Error(), "synthetic") {
		t.Fatalf("redirected private request: %v", err)
	}
	if srv.Client().CheckRedirect != nil {
		t.Fatal("mutated shared client")
	}
}

func TestDuplicateQuotaIdentityAndLongRetry(t *testing.T) {
	m := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: quotaTransport(func(*http.Request) string {
		return `{"files":[{"provider":"codex","name":"one","auth_index":"shared"},{"provider":"claude","name":"two","auth_index":"shared"}]}`
	})})
	if _, err := m.Credentials(t.Context()); err == nil {
		t.Fatal("ambiguous quota identity")
	}
	if got := extractRetryAfter(map[string]any{"retry-after": "9223372036854775807"}); got != maxBackoff {
		t.Fatalf("overflow: %v", got)
	}
}

func TestReplaySnapshotRequiresDistinctAccountNames(t *testing.T) {
	parse := func(accounts ...AccountStatus) error {
		raw, err := json.Marshal(ReplaySnapshot{Version: 1, At: "2030-01-01T00:00:00Z", Accounts: accounts})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParseReplaySnapshot(raw)
		return err
	}
	legacy := AccountStatus{ID: "one"}
	if err := parse(legacy, AccountStatus{Name: "two"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []AccountStatus{{}, {Name: " "}, {Name: "one"}, legacy} {
		if parse(legacy, a) == nil {
			t.Errorf("accepted ambiguous account %q/%q", a.ID, a.Name)
		}
	}
}

func TestAccountLabelValidationMatchesImportedLabels(t *testing.T) {
	for _, label := range []string{"Work\u0085Profile", "Work\u2066Profile", "\tWork"} {
		if _, err := ValidateDisplayName(label); err == nil {
			t.Error("accepted a control character in a display name")
		}
	}
	if got, err := ValidateDisplayName("  Équipe  "); err != nil || got != "Équipe" {
		t.Fatal("valid label rejected")
	}
}

func TestAppendHistoryJSONParity(t *testing.T) {
	now := time.Date(2030, 4, 1, 12, 0, 0, 0, time.UTC)
	c := NewController(nil, DefaultPolicySettings(), "", false, nil, func() time.Time { return now })

	f := func(v float64) *float64 { return &v }
	i64 := func(v int64) *int64 { return &v }
	pts := []HistoryPoint{
		{
			Account:     "codex-1.json",
			Provider:    ProviderCodex,
			At:          now.Add(-2 * time.Hour).UnixMilli(),
			SessionUsed: f(12.5),
			SessionRst:  i64(now.Add(2 * time.Hour).UnixMilli()),
			WeeklyUsed:  f(0.0000001),
			WeeklyRst:   i64(now.Add(48 * time.Hour).UnixMilli()),
			CreditBal:   f(42.75),
		},
		{
			Account:  "ag-\"<>&.json",
			Provider: ProviderAntigravity,
			At:       now.Add(-1 * time.Hour).UnixMilli(),
			Scoped: []ScopedLimit{
				{Model: "gemini-4-neon", UsedPercent: 33.33, ResetsAt: i64(now.Add(10 * time.Hour).UnixMilli())},
				{Model: "gemini-4-flash", UsedPercent: 0, ResetsAt: nil},
			},
			Windows: []SubscriptionWindow{
				{ID: "w1", Label: "5h <window>", Kind: "session", StartsAt: i64(now.Add(-3 * time.Hour).UnixMilli()), UsedPercent: 50, ResetsAt: i64(now.Add(2 * time.Hour).UnixMilli())},
				{ID: "w2", Label: "Weekly", Kind: "weekly", UsedPercent: 100, ResetsAt: nil},
			},
		},
		{
			Account:  "old.json",
			Provider: ProviderClaude,
			At:       now.Add(-20 * time.Hour).UnixMilli(),
		},
	}

	checkParity := func(label string, sorted bool, head int) {
		t.Helper()
		c.mu.Lock()
		c.histBuf = make([]HistoryPoint, 4)
		for idx, p := range pts {
			c.histBuf[(head+idx)%4] = p
		}
		c.histHead = head
		c.histCount = len(pts)
		c.histSorted = sorted
		c.mu.Unlock()

		for _, acct := range []string{"", "codex-1.json", "ag-\"<>&.json", "missing.json"} {
			for _, hrs := range []int{1, 6, 24} {
				want, err := json.Marshal(c.History(acct, hrs))
				if err != nil {
					t.Fatal(err)
				}
				got := c.AppendHistoryJSON(nil, acct, hrs)
				if string(got) != string(want) {
					t.Fatalf("%s acct=%q hrs=%d mismatch:\ngot:  %s\nwant: %s", label, acct, hrs, got, want)
				}
			}
		}
	}

	// Sorted ring without wrap and with wraparound, plus unsorted fallback.
	pts[0].At, pts[1].At, pts[2].At = now.Add(-20*time.Hour).UnixMilli(), now.Add(-2*time.Hour).UnixMilli(), now.Add(-1*time.Hour).UnixMilli()
	checkParity("sorted-linear", true, 0)
	checkParity("sorted-wrapped", true, 3)
	pts[0].At, pts[1].At, pts[2].At = now.Add(-1*time.Hour).UnixMilli(), now.Add(-20*time.Hour).UnixMilli(), now.Add(-2*time.Hour).UnixMilli()
	checkParity("unsorted-wrapped", false, 3)
}

func TestPoolRecoveryRejectsSharedState(t *testing.T) {
	for name, raw := range map[string]string{
		"settings.json":         `{"intervalSeconds":90,"codexCreditModels":["fixture"]}`,
		"overrides.json":        `[{"kind":"pin","account":"fixture","provider":"codex","allowCredits":true}]`,
		"account-metadata.json": `{"version":1,"displayNames":{"fixture":"test"}}`,
		"pool-runtime.json":     `{"version":1,"entries":{"fixture":{"rateLimited":true}}}`,
		"history.json":          `[{}]`,
		"status.json":           `{"version":1,"accounts":[{"name":"fixture"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "state"), 0700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "fixture")
			if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(file, filepath.Join(dir, "state", name)); err != nil {
				t.Skip("symlinks unavailable")
			}
			c := NewController(nil, DefaultPolicySettings(), dir, false, nil, nil)
			if c != nil {
				t.Error("allowed startup with linked pool state")
			}
		})
	}
}

func TestPoolRecoveryRefusesUnreadablePolicies(t *testing.T) {
	for _, name := range []string{"overrides.json", "account-metadata.json", "settings.json", "pool-runtime.json"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "state"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "state", name), []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			if NewController(nil, DefaultPolicySettings(), dir, false, nil, nil) != nil {
				t.Error("silently dropped saved policy")
			}
		})
	}
}
