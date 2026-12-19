package alerts

import (
	"fmt"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func buildBenchAlertsFixture() (*Manager, pool.PoolSnapshot, []pool.HistoryPoint, []telemetry.RequestRecord, time.Time) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	usageAt := now.Add(-2 * time.Minute).UTC().Format(time.RFC3339)
	resetSoon := now.Add(3 * time.Hour).UnixMilli()
	resetWeek := now.Add(48 * time.Hour).UnixMilli()
	checkedAt := now.Add(-3 * time.Minute).UTC().Format(time.RFC3339)
	expiresAt := now.Add(36 * time.Hour).UTC().Format(time.RFC3339)

	modelsByProv := map[pool.Provider][]string{
		pool.ProviderClaude:      {"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5", "claude-opus-4-5"},
		pool.ProviderCodex:       {"gpt-6.2-sol", "gpt-6-luna", "gpt-5.4", "o4-mini"},
		pool.ProviderAntigravity: {"gemini-4-neon", "gemini-4-flash", "gemini-3-pro", "gemini-3-flash"},
		pool.ProviderXAI:         {"grok-4", "grok-4-fast", "grok-3", "grok-3-mini"},
	}
	provs := []pool.Provider{pool.ProviderClaude, pool.ProviderCodex, pool.ProviderAntigravity, pool.ProviderXAI}

	accounts := make([]pool.AccountStatus, 0, 64)
	for i := 0; i < 64; i++ {
		prov := provs[i%len(provs)]
		uAt := usageAt
		bal := float64(50 - (i % 15))
		acct := pool.AccountStatus{
			ID:       fmt.Sprintf("%s-%02d.json", prov, i),
			Name:     fmt.Sprintf("%s-%02d.json", prov, i),
			Provider: prov,
			State:    pool.StateReady,
			Priority: 100 - i,
			Models:   modelsByProv[prov],
			UsageAt:  &uAt,
			Usage: &pool.Usage{
				Provider:     prov,
				Session:      &pool.UsageWindow{UsedPercent: float64(20 + (i*7)%60), ResetsAt: &resetSoon},
				Weekly:       &pool.UsageWindow{UsedPercent: float64(30 + (i*11)%55), ResetsAt: &resetWeek},
				Credits:      &pool.CreditInfo{HasCredits: true, Balance: &bal},
				BankedResets: i % 2,
			},
			ResetCredits: &pool.ResetCreditsInfo{
				AvailableCount: i % 2,
				CheckedAt:      checkedAt,
				NextExpiresAt:  expiresAt,
			},
		}
		accounts = append(accounts, acct)
	}
	snap := pool.PoolSnapshot{
		UpdatedAt: now.Add(-1 * time.Minute).UTC().Format(time.RFC3339),
		Health:    pool.PoolHealth{Enabled: true},
		Accounts:  accounts,
	}

	const histCount = 20_000
	history := make([]pool.HistoryPoint, histCount)
	start := now.Add(-6 * 24 * time.Hour)
	step := (6 * 24 * time.Hour) / histCount
	for i := 0; i < histCount; i++ {
		acctIdx := i % 64
		prov := provs[acctIdx%len(provs)]
		at := start.Add(time.Duration(i) * step)
		if i >= histCount-64 {
			at = now.Add(-2 * time.Minute)
		}
		wk := float64(30 + (acctIdx*11)%55)
		ss := float64(20 + (acctIdx*7)%60)
		bal := float64(50 - (acctIdx % 15))
		if i < histCount-64 {
			bal += 2
		}
		history[i] = pool.HistoryPoint{
			Account:     accounts[acctIdx].Name,
			Provider:    prov,
			At:          at.UnixMilli(),
			SessionUsed: &ss,
			SessionRst:  &resetSoon,
			WeeklyUsed:  &wk,
			WeeklyRst:   &resetWeek,
			CreditBal:   &bal,
		}
	}

	traffic := make([]telemetry.RequestRecord, telemetry.MaxTrafficRecords)
	for i := 0; i < len(traffic); i++ {
		status := "success"
		if i%25 == 0 {
			status = "failed"
		}
		traffic[i] = telemetry.RequestRecord{
			CompletedAt: now.Add(-time.Duration(i) * time.Second).UTC().Format(time.RFC3339),
			Status:      status,
		}
	}

	mgr := NewDemo()
	cfg := Config{
		Revision: mgr.View(true).Revision,
		Webhooks: []Webhook{},
		Rules: []Rule{
			{ID: "r1", Name: "Weekly usage", Enabled: true, Kind: "weekly_usage", Threshold: 90, Desktop: true},
			{ID: "r2", Name: "Session usage", Enabled: true, Kind: "session_usage", Threshold: 90, Desktop: true},
			{ID: "r3", Name: "Low credits", Enabled: true, Kind: "low_credits", Threshold: 10, Desktop: true},
			{ID: "r4", Name: "Depletion", Enabled: true, Kind: "depletion", Threshold: 120, Desktop: true},
			{ID: "r5", Name: "Credit spend", Enabled: true, Kind: "credit_spend", Desktop: true},
			{ID: "r6", Name: "Reset confirmed", Enabled: true, Kind: "reset_confirmed", Desktop: true},
			{ID: "r7", Name: "Pool exhausted", Enabled: true, Kind: "pool_exhausted", Desktop: true},
			{ID: "r8", Name: "Error rate", Enabled: true, Kind: "error_rate", Threshold: 20, Desktop: true},
		},
	}
	if err := mgr.Save(cfg); err != nil {
		panic(err)
	}
	return mgr, snap, history, traffic, now
}

func BenchmarkAlertsObserve64Accounts20kHistory(b *testing.B) {
	mgr, snap, history, traffic, now := buildBenchAlertsFixture()
	// Warm once so steady-state periodic polling (unchanged incidents) is measured.
	if err := mgr.Observe(snap, history, traffic, now); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := mgr.Observe(snap, history, traffic, now); err != nil {
			b.Fatal(err)
		}
	}
}
