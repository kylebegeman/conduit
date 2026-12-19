package pool

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

func buildMixedBenchAccounts(count int, now time.Time) []AccountStatus {
	accts := buildBenchAccounts(count, now)
	resetWeek := now.Add(48 * time.Hour).UnixMilli()
	resetSoon := now.Add(4 * time.Hour).UnixMilli()
	for i := range accts {
		a := &accts[i]
		switch a.Provider {
		case ProviderAntigravity:
			a.Usage.SupportedModels = a.Models
			a.Usage.Scoped = make([]ScopedLimit, 0, len(a.Models))
			for j, m := range a.Models {
				a.Usage.Scoped = append(a.Usage.Scoped, ScopedLimit{
					Model:       m,
					UsedPercent: float64((i*13 + j*11) % 90),
					ResetsAt:    &resetWeek,
				})
			}
			a.Usage.Windows = []SubscriptionWindow{
				{ID: "gemini-shared-weekly", Label: "Weekly", Kind: "weekly", UsedPercent: 30, ResetsAt: &resetWeek},
				{ID: "gemini-shared-session", Label: "5-hour", Kind: "session", UsedPercent: 20, ResetsAt: &resetSoon},
			}
		case ProviderClaude:
			a.Usage.Scoped = []ScopedLimit{
				{Model: "Opus", UsedPercent: float64((i * 19) % 105), ResetsAt: &resetWeek},
				{Model: "Sonnet", UsedPercent: float64((i * 11) % 80), ResetsAt: &resetWeek},
			}
		case ProviderXAI:
			a.Usage.Windows = []SubscriptionWindow{
				{ID: "xai-weekly", Label: "Weekly", Kind: "weekly", UsedPercent: float64((i * 17) % 85), ResetsAt: &resetWeek},
			}
		}
	}
	return accts
}

func BenchmarkComputeAvailability64AccountsMixed(b *testing.B) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	accounts := buildMixedBenchAccounts(64, now)
	idx := buildAvailabilityIndex(accounts)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		avail := idx.computeAll(now)
		if len(avail) != 32 {
			b.Fatalf("expected 32 models, got %d", len(avail))
		}
	}
}

func BenchmarkAppendAvailabilityJSON64AccountsMixed(b *testing.B) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	accounts := buildMixedBenchAccounts(64, now)
	idx := buildAvailabilityIndex(accounts)
	buf := make([]byte, 0, 256<<10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf = idx.appendAvailabilityJSON(buf[:0], now)
		if len(buf) == 0 {
			b.Fatal("empty json")
		}
	}
}

func BenchmarkControllerRunPass40Accounts(b *testing.B) {
	now := time.Now()
	provs := []string{"claude", "codex", "antigravity", "xai"}
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			var files []string
			for i := 0; i < 40; i++ {
				prov := provs[i%4]
				files = append(files, fmt.Sprintf(`{"name":"%s-%02d.json","auth_index":"%d","provider":"%s","email":"u%02d@example.test"}`, prov, i, i, prov, i))
			}
			_, _ = io.WriteString(w, `{"files":[`+strings.Join(files, ",")+`]}`)
		case "/v8/management/credentials/models":
			q := r.URL.Query().Get("name")
			switch {
			case strings.HasPrefix(q, "codex-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gpt-6.2-sol"},{"id":"gpt-6-luna"},{"id":"gpt-5.4"}]}`)
			case strings.HasPrefix(q, "claude-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"claude-opus-4-6"},{"id":"claude-sonnet-4-6"}]}`)
			case strings.HasPrefix(q, "antigravity-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gemini-4-neon"},{"id":"gemini-4-flash"}]}`)
			default:
				_, _ = io.WriteString(w, `{"models":[{"id":"grok-4"},{"id":"grok-4-fast"}]}`)
			}
		case "/v8/management/requests/api-call":
			resetUnix := now.Add(48 * time.Hour).Unix()
			sessUnix := now.Add(3 * time.Hour).Unix()
			_, _ = fmt.Fprintf(w, `{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":25,"reset_at":%d,"limit_window_seconds":18000},"secondary_window":{"used_percent":35,"reset_at":%d,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":40},"five_hour":{"utilization":25,"resets_at":%q},"seven_day":{"utilization":35,"resets_at":%q},"extra_usage":{"is_enabled":false},"models":{"gemini-4-neon":{"quotaInfo":{"remainingFraction":0.6,"resetTime":%q}},"gemini-4-flash":{"quotaInfo":{"remainingFraction":0.8,"resetTime":%q}}},"remaining_quota":70,"quota_reset_at":%d}}`,
				sessUnix, resetUnix,
				now.Add(3*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				resetUnix)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	b.Cleanup(mgmtSrv.Close)

	client := mgmtSrv.Client()
	if tr, ok := client.Transport.(*http.Transport); ok {
		tr.MaxIdleConnsPerHost = 8
	}
	mgmt := NewManagementClient(mgmtSrv.URL, "k", client)
	ps := DefaultPolicySettings()
	ps.DryRun = true
	ctrl := NewController(mgmt, ps, "", false, nil, nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ctrl.RunPass(context.Background(), true); err != nil {
			b.Fatal(err)
		}
	}
}
