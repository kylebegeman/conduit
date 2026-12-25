package pool

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var quotaNow = time.Date(2030, 4, 1, 12, 0, 0, 0, time.UTC)

func quotaFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestQuotaProviderWindows(t *testing.T) {
	now := quotaNow
	claude, err := ParseClaudeUsage(quotaFixture(t, "claude-usage"))
	if err != nil || claude.ExtraUsageEnabled == nil || *claude.ExtraUsageEnabled ||
		claude.Session.UsedPercent != 42.5 || *claude.Session.ResetsAt != now.Add(time.Hour+123*time.Millisecond).UnixMilli() ||
		claude.Weekly.UsedPercent != 25 || len(claude.Scoped) != 1 || claude.Scoped[0].UsedPercent != 100 {
		t.Fatalf("Claude windows = %+v, %v", claude, err)
	}
	in := AccountInput{Name: "test", Provider: ProviderClaude, Models: []string{"claude-opus-4.5", "claude-sonnet"}, UsageAt: &now, Usage: claude}
	d := Decide([]AccountInput{in}, DefaultPolicySettings(), now)[0]
	if d.State != StateReady || !slices.Equal(d.ExcludedModels, []string{"claude-opus-4.5"}) {
		t.Fatalf("Claude scoped restriction = %+v", d)
	}
	for _, extra := range []string{`null`, `{}`, `{"is_enabled":"false"}`, `{"is_enabled":true}`} {
		u, err := ParseClaudeUsage([]byte(`{"five_hour":null,"seven_day":null,"extra_usage":` + extra + `}`))
		if err != nil || u.Weekly != nil || u.Session != nil {
			t.Fatalf("unstarted windows = %+v, %v", u, err)
		}
		in.Usage = u
		if got := Decide([]AccountInput{in}, DefaultPolicySettings(), now)[0]; !slices.Equal(got.ExcludedModels, []string{"*"}) {
			t.Fatalf("extra usage %s permitted routing: %+v", extra, got)
		}
	}
	codex, err := ParseCodexUsage(quotaFixture(t, "codex-usage"))
	if err != nil || codex.Weekly.UsedPercent != 100 || codex.Session.UsedPercent != 17 || *codex.Session.ResetsAt != now.Add(2*time.Hour).UnixMilli() ||
		!codex.LimitReached || codex.BankedResets != 2 || *codex.Credits.Balance != 12.5 || ClassifyState(AccountInput{Usage: codex}) != StateCredits {
		t.Fatalf("Codex windows = %+v, %v", codex, err)
	}
	codex.Credits.OverageLimitReached = true
	if got := ClassifyState(AccountInput{Usage: codex}); got != StateExhausted {
		t.Fatalf("capped credit account = %s", got)
	}
	u, err := ParseCodexUsage([]byte(`{"rate_limit":{"allowed":true,"primary_window":null},"rate_limit_reset_credits":{"available_count":3}}`))
	if err != nil || u.BankedResets != 3 || u.Weekly != nil || u.Session != nil || u.LimitReached {
		t.Fatalf("Codex explicit permission = %+v, %v", u, err)
	}
}

func TestQuotaMalformedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parse  func([]byte) (*Usage, error)
		inputs []string
	}{
		{"claude", ParseClaudeUsage, []string{
			`{"five_hour":null}`, `{"five_hour":{},"seven_day":null}`,
			`{"five_hour":{"utilization":-1},"seven_day":null}`,
			`{"five_hour":null,"seven_day":{"utilization":0,"resets_at":"2030-02-30T00:00:00Z"}}`,
			`{"five_hour":null,"seven_day":null,"limits":[{"kind":"weekly_scoped","percent":-1,"scope":{"model":{"display_name":"Opus"}}}]}`,
			`{"five_hour":null,"seven_day":null,"limits":[{"kind":"weekly_scoped","percent":1}]}`,
		}},
		{"codex", ParseCodexUsage, []string{
			`{"rate_limit":{}}`, `{"rate_limit":{"allowed":"false"}}`,
			`{"rate_limit":{"primary_window":null,"secondary_window":null}}`,
			`{"rate_limit":{"primary_window":{"used_percent":-1,"limit_window_seconds":18000}}}`,
			`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":0}}}`,
			`{"rate_limit":{"allowed":true,"primary_window":{"used_percent":0}}}`,
			`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":1e20}}}`,
			`{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000},"secondary_window":{"used_percent":100,"limit_window_seconds":18000}}}`,
			`{"rate_limit":{"limit_reached":true},"credits":{"has_credits":true,"balance":"NaN"}}`,
			`{"rate_limit":{"limit_reached":true},"credits":{"has_credits":true,"balance":-1}}`,
			`{"rate_limit":{"limit_reached":true},"credits":{"unlimited":null}}`,
			`{"rate_limit":{"limit_reached":true},"credits":{"has_credits":"true"}}`,
			`{"rate_limit":{"limit_reached":true},"credits":{"overage_limit_reached":1}}`,
			`{"rate_limit":{"allowed":true},"rate_limit_reset_credits":{"applicable_available_count":3,"available_count":1.5}}`,
			`{"rate_limit":{"allowed":true},"rate_limit_reset_credits":{"available_count":-1}}`,
		}},
		{"google", ParseAntigravityUsage, []string{
			`{"models":{"gemini-x":{},"gemini-y-disabled":{"quotaInfo":{"remainingFraction":1}}}}`,
			`{"models":{"gemini-x":{"quotaInfo":{}}}}`,
			`{"models":{"gemini-x":{"quotaInfo":{"remainingFraction":1.1}}}}`,
			`{"models":{"gemini-x":{"quotaInfo":{"remainingFraction":-0.1}}}}`,
			`{"models":{"gemini-x":{"quotaInfo":{"resetTime":"invalid"}}}}`,
		}},
		{"xai", ParseXAIUsage, []string{
			`{"config":{}}`, `{"config":null,"period":"weekly","used_percent":0,"resets_at":"2030-04-02T00:00:00Z"}`,
			`{"config":{"creditUsagePercent":3,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2030-04-02T00:00:00Z","end":"2030-04-01T00:00:00Z"}}}`,
			`{"config":{"currentPeriod":{"type":"other","start":"2030-04-01T00:00:00Z","end":"2030-04-02T00:00:00Z"}}}`,
			`{"config":{"creditUsagePercent":null,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_MONTHLY","start":"2030-04-01T00:00:00Z","end":"2030-05-01T00:00:00Z"}}}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i, raw := range append(tc.inputs, "null", "{}", `{"private":`) {
				if u, err := tc.parse([]byte(raw)); u != nil || err == nil || strings.Contains(err.Error(), "private") {
					t.Errorf("case %d = %+v, %v", i, u, err)
				}
			}
		})
	}
}

func TestQuotaXAIRealPeriodsAndLegacy(t *testing.T) {
	now := quotaNow
	for _, tc := range []struct {
		kind string
		body string
		used float64
	}{
		{"monthly", string(quotaFixture(t, "xai-monthly")), 12.5},
		{"weekly", `{"config":{"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2030-03-25T13:00:00Z","end":"2030-04-01T13:00:00Z"}}}`, 0},
		{"weekly", `{"config":{"creditUsagePercent":"72","currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY","start":"2030-03-25T13:00:00Z","end":"2030-04-01T13:00:00Z"}}}`, 72},
		{"monthly", `{"used_percent":29,"period":"monthly","resets_at":"2030-04-01T13:00:00Z"}`, 29},
		{"monthly", `{"used_percent":101,"period":"monthly","resets_at":"2030-04-01T13:00:00Z"}`, 100},
	} {
		t.Run(fmt.Sprintf("%s-%g", tc.kind, tc.used), func(t *testing.T) {
			u, err := ParseXAIUsage([]byte(tc.body))
			if err != nil || len(u.Windows) != 1 || u.Windows[0].Kind != tc.kind || u.Windows[0].UsedPercent != tc.used || (u.Weekly != nil) != (tc.kind == "weekly") {
				t.Fatalf("usage = %+v, %v", u, err)
			}
			input := AccountInput{Provider: ProviderXAI, Name: "xai", Usage: u, UsageAt: &now}
			d := Decide([]AccountInput{input}, DefaultPolicySettings(), now)[0]
			if !strings.Contains(d.Reason, tc.kind) || (d.State == StateExhausted) != (tc.used == 100) {
				t.Fatalf("decision = %+v", d)
			}
			stamp := now.Format(time.RFC3339)
			accounts := []AccountStatus{{Name: input.Name, Provider: ProviderXAI, Models: []string{"grok"}, Usage: u, UsageAt: &stamp, State: d.State}}
			avail := ComputeAvailability(accounts, now)[0]
			if avail.NextResetAt == nil || *avail.NextResetAt != now.Add(time.Hour).UnixMilli() || (avail.EligibleCount == 1) != (tc.used < 100) {
				t.Fatalf("availability = %+v", avail)
			}
			notices := ComputeResetWindows(accounts, DefaultPolicySettings(), now)
			if tc.used < 100 && (len(notices) != 1 || notices[0].Window != tc.kind) || tc.used == 100 && len(notices) != 0 {
				t.Fatalf("notices = %+v", notices)
			}
			c := NewController(nil, DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
			c.appendHistoryLocked(input.Name, ProviderXAI, u, now)
			p := c.History("", 1)[0]
			if len(p.Windows) != 1 || p.Windows[0].Kind != tc.kind || (p.WeeklyUsed != nil) != (tc.kind == "weekly") || (tc.kind == "monthly" && (len(p.Scoped) != 1 || p.Scoped[0].Model != "Monthly")) {
				t.Fatalf("history = %+v", p)
			}
		})
	}
}

// A 5-hour window about to reset is no loss when nobody could have spent it.
func TestResetWindowsSkipAccountsThatCannotSpend(t *testing.T) {
	now := time.Date(2026, 12, 24, 11, 20, 0, 0, time.UTC)
	stamp := now.Add(-time.Minute).Format(time.RFC3339)
	soon, later := now.Add(40*time.Minute).UnixMilli(), now.Add(50*time.Hour).UnixMilli()
	account := func(name string, state AccountState, weekly float64, manual *ManualRule) AccountStatus {
		return AccountStatus{
			ID: name, Name: name, Provider: ProviderCodex, State: state, Manual: manual, UsageAt: &stamp,
			Usage: &Usage{Provider: ProviderCodex, Session: &UsageWindow{UsedPercent: 12, ResetsAt: &soon}, Weekly: &UsageWindow{UsedPercent: weekly, ResetsAt: &later}},
		}
	}
	notices := ComputeResetWindows([]AccountStatus{
		account("ready", StateReady, 40, nil),
		account("pinned", StateReady, 40, &ManualRule{Kind: "pinned"}),
		account("used-up", StateExhausted, 100, nil),
		account("on-credits", StateCredits, 100, nil),
		account("paused", StateReady, 40, &ManualRule{Kind: "paused"}),
		account("set-aside", StateReady, 40, &ManualRule{Kind: "sidelined", By: "pinned"}),
	}, DefaultPolicySettings(), now)
	names := make([]string, 0, len(notices))
	for _, n := range notices {
		names = append(names, n.Account)
	}
	if len(names) != 2 || !slices.Contains(names, "ready") || !slices.Contains(names, "pinned") {
		t.Fatalf("flagged %v", names)
	}
}
