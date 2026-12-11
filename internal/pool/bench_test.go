package pool

import (
	"fmt"
	"testing"
	"time"
)

func buildBenchAccounts(count int, now time.Time) []AccountStatus {
	usageAt := now.Add(-2 * time.Minute).UTC().Format(time.RFC3339)
	appliedAt := now.Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	resetSoon := now.Add(4 * time.Hour).UnixMilli()
	resetWeek := now.Add(48 * time.Hour).UnixMilli()
	bal := 50.0
	extraOff := false

	modelsByProv := map[Provider][]string{
		ProviderClaude:      {"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5", "claude-opus-4-5", "claude-sonnet-4-5", "claude-3-7-sonnet", "claude-3-5-sonnet", "claude-3-5-haiku"},
		ProviderCodex:       {"gpt-6.2-sol", "gpt-6-luna", "gpt-5.4", "gpt-5.3-codex", "o4-mini", "gpt-5-mini", "gpt-5-nano", "gpt-5.2"},
		ProviderAntigravity: {"gemini-4-neon", "gemini-4-flash", "gemini-3-pro", "gemini-3-flash", "gemini-2.5-pro", "gemini-2.5-flash", "gemini-2.5-lite", "gemini-2.0-flash"},
		ProviderXAI:         {"grok-4", "grok-4-fast", "grok-3", "grok-3-mini", "grok-code-fast", "grok-2", "grok-2-vision", "grok-2-mini"},
	}
	provs := []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderXAI}

	accounts := make([]AccountStatus, 0, count)
	for i := 0; i < count; i++ {
		prov := provs[i%len(provs)]
		models := modelsByProv[prov]
		state := StateReady
		prio := 100 - (i / 4)
		var excl []string
		var cds []ProxyCooldown
		if i%10 == 8 {
			state = StateCredits
			prio = -10
			excl = models[2:]
		} else if i%10 == 9 {
			state = StateExhausted
			prio = -100
		}
		if i%7 == 0 {
			cds = []ProxyCooldown{{Scope: "model", Model: models[0], RetryAt: now.Add(2 * time.Minute).UnixMilli(), Reason: "rate-limit"}}
		}
		uAt := usageAt
		accounts = append(accounts, AccountStatus{
			ID:             fmt.Sprintf("%s-%02d.json", prov, i),
			Name:           fmt.Sprintf("%s-%02d.json", prov, i),
			DisplayName:    fmt.Sprintf("%s #%d", prov, i+1),
			Provider:       prov,
			Email:          fmt.Sprintf("user%02d@example.test", i),
			State:          state,
			Priority:       prio,
			ExcludedModels: excl,
			Reason:         "weekly resets in 2d",
			Models:         models,
			UsageAt:        &uAt,
			Cooldowns:      cds,
			Applied: &AppliedPolicy{
				Priority:       prio,
				ExcludedModels: excl,
				AppliedAt:      appliedAt,
			},
			Usage: &Usage{
				Provider:          prov,
				ExtraUsageEnabled: &extraOff,
				Session:           &UsageWindow{UsedPercent: float64((i * 17) % 85), ResetsAt: &resetSoon},
				Weekly:            &UsageWindow{UsedPercent: float64((i * 23) % 95), ResetsAt: &resetWeek},
				Credits:           &CreditInfo{HasCredits: true, Balance: &bal},
			},
		})
	}
	return accounts
}

func BenchmarkComputeAvailability40Accounts(b *testing.B) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	accounts := buildBenchAccounts(40, now)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		avail := ComputeAvailability(accounts, now)
		if len(avail) != 32 {
			b.Fatalf("expected 32 models, got %d", len(avail))
		}
	}
}

func newBenchControllerWith20kHistory(b *testing.B, persistent bool) (*Controller, time.Time) {
	b.Helper()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	stateDir := ""
	if persistent {
		stateDir = b.TempDir()
	}
	ctrl := NewController(nil, DefaultPolicySettings(), stateDir, false, nil, func() time.Time { return now })
	ctrl.snapshot.Accounts = buildBenchAccounts(40, now)
	ctrl.snapshot.UpdatedAt = now.UTC().Format(time.RFC3339)
	ctrl.snapshotAt = now
	ctrl.rebuildAvailIndexLocked()

	start := now.Add(-6 * 24 * time.Hour)
	step := (6 * 24 * time.Hour) / maxHistoryPoints
	hist := make([]HistoryPoint, maxHistoryPoints)
	for i := 0; i < maxHistoryPoints; i++ {
		sess := float64(i % 100)
		week := float64((i / 3) % 100)
		acctIdx := i % 40
		prov := []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderXAI}[acctIdx%4]
		hist[i] = HistoryPoint{
			Account:     fmt.Sprintf("%s-%02d.json", prov, acctIdx),
			Provider:    prov,
			At:          start.Add(time.Duration(i) * step).UnixMilli(),
			SessionUsed: &sess,
			WeeklyUsed:  &week,
		}
	}
	ctrl.setHistoryLocked(hist)
	return ctrl, now
}

func BenchmarkControllerHistory20k(b *testing.B) {
	ctrl, _ := newBenchControllerWith20kHistory(b, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pts := ctrl.History("codex-01.json", 24)
		if len(pts) == 0 {
			b.Fatal("expected non-empty history")
		}
	}
}

func BenchmarkControllerAppendHistory20k(b *testing.B) {
	ctrl, now := newBenchControllerWith20kHistory(b, false)
	u := &Usage{
		Provider: ProviderCodex,
		Session:  &UsageWindow{UsedPercent: 42},
		Weekly:   &UsageWindow{UsedPercent: 55},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t := now.Add(time.Duration(i) * time.Second)
		ctrl.mu.Lock()
		ctrl.appendHistoryLocked("codex-01.json", ProviderCodex, u, t)
		ctrl.mu.Unlock()
	}
}

func BenchmarkControllerSetDisplayNameWith20kHistory(b *testing.B) {
	ctrl, _ := newBenchControllerWith20kHistory(b, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		label := fmt.Sprintf("Codex Work %d", i%10)
		if _, err := ctrl.SetDisplayName("codex-01.json", label); err != nil {
			b.Fatal(err)
		}
	}
}
