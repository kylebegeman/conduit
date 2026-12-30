package alerts

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

var evalNow = time.Date(2026, 9, 11, 13, 0, 0, 250_000_000, time.UTC)

func evalAccount(provider pool.Provider, name string) pool.AccountStatus {
	return pool.AccountStatus{
		Name: name, Provider: provider, State: pool.StateReady, Models: []string{string(provider) + "-model"},
		UsageAt: new(evalNow.Format(time.RFC3339)),
		Usage: &pool.Usage{
			Provider: provider,
			Weekly:   &pool.UsageWindow{UsedPercent: 90}, Session: &pool.UsageWindow{UsedPercent: 75},
			Credits: &pool.CreditInfo{HasCredits: true, Balance: new(20.0)},
		},
	}
}

func evalSnapshot(accounts ...pool.AccountStatus) pool.PoolSnapshot {
	return pool.PoolSnapshot{
		UpdatedAt: evalNow.Format(time.RFC3339), Accounts: accounts, Health: pool.PoolHealth{Enabled: true},
	}
}

func checkObservations(t *testing.T, got []Observation, want ...Observation) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Fatalf("observations = %s, want %s", gotJSON, wantJSON)
	}
}

func TestRuleFieldsAndConditionBounds(t *testing.T) {
	raw, err := json.Marshal(Rule{})
	if err != nil {
		t.Fatal(err)
	}
	const fields = `{"id":"","name":"","enabled":false,"kind":"","provider":"","account":"","pinned":false,"threshold":0,"cooldownMinutes":0,"recovery":false,"desktop":false,"webhooks":null}`
	if string(raw) != fields {
		t.Fatalf("unexpected rule shape %s", raw)
	}
	for kind, maxValue := range map[string]float64{
		"low_credits": 1e9, "depletion": 1440, "weekly_usage": 100, "session_usage": 100,
		"reset_available": 0, "reset_expiring": 8760, "reset_confirmed": 0, "account_unavailable": 0,
		"pool_exhausted": 0, "credit_spend": 0, "stale_pool": 0, "error_rate": 100,
	} {
		t.Run(kind, func(t *testing.T) {
			for _, v := range []float64{math.NaN(), math.Inf(1), -1, 0, 0.5, maxValue, maxValue + 1} {
				valid := v == maxValue || v > 0 && v < maxValue
				if err := validateCondition(Rule{Kind: kind, Threshold: v}); (err == nil) != valid {
					t.Errorf("threshold %v: valid = %v, error = %v", v, valid, err)
				}
			}
		})
	}
	for _, r := range []Rule{
		{Kind: "other"}, {Kind: "weekly_usage", Provider: "unknown", Threshold: 20},
		{Kind: "session_usage", Account: "a", Pinned: true, Threshold: 20},
		{Kind: "account_unavailable", Account: "bad\nname"},
		{Kind: "reset_available", Provider: "claude"}, {Kind: "low_credits", Threshold: 10, Provider: "xai"},
		{Kind: "credit_spend", Provider: "antigravity"}, {Kind: "depletion", Provider: "claude", Threshold: 10},
		{Kind: "reset_expiring", Provider: "xai", Threshold: 5},
		{Kind: "pool_exhausted", Account: "a"}, {Kind: "pool_exhausted", Pinned: true},
		{Kind: "stale_pool", Provider: "codex"}, {Kind: "stale_pool", Pinned: true},
		{Kind: "error_rate", Account: "a", Threshold: 10},
	} {
		if validateCondition(r) == nil || len(Evaluate(r, evalSnapshot(evalAccount(pool.ProviderCodex, "a")), nil, nil, evalNow)) != 0 {
			t.Errorf("accepted invalid condition %+v", r)
		}
	}
}

func TestEvaluateScopesAndBalances(t *testing.T) {
	a, b, c := evalAccount(pool.ProviderCodex, "a"), evalAccount(pool.ProviderCodex, "b"), evalAccount(pool.ProviderClaude, "c")
	a.Manual = &pool.ManualRule{Kind: "pinned"}
	b.Manual = &pool.ManualRule{Kind: "sidelined"}
	b.DisplayName, b.ID = "a", "a"
	b.Usage.Credits.Balance = new(21.0)
	snap := evalSnapshot(a, b, c)
	r := Rule{Kind: "low_credits", Threshold: 20}
	eval := func() []Observation { return Evaluate(r, snap, nil, nil, evalNow) }
	first := Observation{"codex", "a", true, true, new(20.0)}
	checkObservations(t, eval(), first, Observation{"codex", "b", true, false, new(21.0)})
	r.Pinned = true
	checkObservations(t, eval(), first)
	r.Account, r.Pinned = "a", false
	checkObservations(t, eval(), first)
	r.Account = "missing"
	checkObservations(t, eval())
	r = Rule{Kind: "session_usage", Provider: "claude", Threshold: 75}
	checkObservations(t, eval(), Observation{"claude", "c", true, true, new(75.0)})

	r = Rule{Kind: "low_credits", Account: "a", Threshold: 20}
	for _, credits := range []*pool.CreditInfo{
		nil, {}, {Unlimited: true, Balance: new(0.0)}, {Balance: new(-1.0)},
		{Balance: new(math.NaN())}, {Balance: new(math.Inf(1))},
	} {
		a.Usage.Credits = credits
		checkObservations(t, eval(), Observation{Provider: "codex", Account: "a"})
	}
	a.Usage.Credits = &pool.CreditInfo{Balance: new(0.0)}
	got := eval()
	checkObservations(t, got, Observation{"codex", "a", true, true, new(0.0)})
	*got[0].Value = 999
	if *a.Usage.Credits.Balance != 0 {
		t.Fatal("observation aliases the cached balance")
	}
}

func TestEvaluateUnknownReadings(t *testing.T) {
	for name, modify := range map[string]func(a *pool.AccountStatus){
		"flag":           func(a *pool.AccountStatus) { a.Stale = true },
		"error":          func(a *pool.AccountStatus) { a.Error = "read failed" },
		"unknown":        func(a *pool.AccountStatus) { a.State = pool.StateUnknown },
		"rejected":       func(a *pool.AccountStatus) { a.LoginRejected = true },
		"missing":        func(a *pool.AccountStatus) { a.Usage = nil },
		"provider":       func(a *pool.AccountStatus) { a.Usage.Provider = pool.ProviderClaude },
		"no time":        func(a *pool.AccountStatus) { a.UsageAt = nil },
		"bad time":       func(a *pool.AccountStatus) { a.UsageAt = new("bad") },
		"future":         func(a *pool.AccountStatus) { a.UsageAt = new(evalNow.Add(time.Minute).Format(time.RFC3339)) },
		"old":            func(a *pool.AccountStatus) { a.UsageAt = new(evalNow.Add(-31 * time.Minute).Format(time.RFC3339)) },
		"awaiting reset": func(a *pool.AccountStatus) { a.Usage.Weekly.ResetsAt = new(evalNow.UnixMilli()) },
		"invalid":        func(a *pool.AccountStatus) { a.Usage.Weekly.UsedPercent = math.NaN() },
		"missing window": func(a *pool.AccountStatus) { a.Usage.Weekly = nil },
	} {
		t.Run(name, func(t *testing.T) {
			a := evalAccount(pool.ProviderCodex, "a")
			modify(&a)
			got := Evaluate(Rule{Kind: "weekly_usage", Threshold: 80}, evalSnapshot(a), nil, nil, evalNow)
			checkObservations(t, got, Observation{Provider: "codex", Account: "a"})
		})
	}
}

func TestEvaluateUsageWindows(t *testing.T) {
	a, b, c := evalAccount(pool.ProviderClaude, "a"), evalAccount(pool.ProviderAntigravity, "b"), evalAccount(pool.ProviderXAI, "c")
	b.Usage.Windows = []pool.SubscriptionWindow{
		{Kind: "weekly", UsedPercent: 50}, {Kind: "weekly", UsedPercent: 92}, {Kind: "model", UsedPercent: 100},
	}
	c.Usage.Windows = []pool.SubscriptionWindow{{Kind: "monthly", UsedPercent: 98}}
	r := Rule{Kind: "weekly_usage", Threshold: 91}
	checkObservations(t, Evaluate(r, evalSnapshot(a, b, c), nil, nil, evalNow),
		Observation{"claude", "a", true, false, new(90.0)},
		Observation{"antigravity", "b", true, true, new(92.0)},
		Observation{Provider: "xai", Account: "c"})
	b.Usage.Windows[1].ResetsAt = new(evalNow.UnixMilli())
	checkObservations(t, Evaluate(r, evalSnapshot(b), nil, nil, evalNow), Observation{Provider: "antigravity", Account: "b"})
}

func TestEvaluateResetMetadata(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	a.Usage.BankedResets = 2
	unknown := Observation{Provider: "codex", Account: "a"}
	eval := func() []Observation {
		return Evaluate(Rule{Kind: "reset_expiring", Threshold: 2}, evalSnapshot(a), nil, nil, evalNow)
	}
	checkObservations(t, eval(), unknown)
	info := pool.ResetCreditsInfo{AvailableCount: 2, CheckedAt: evalNow.Format(time.RFC3339Nano),
		NextCreditID: "next", NextExpiresAt: evalNow.Add(2 * time.Hour).Format(time.RFC3339Nano)}
	a.ResetCredits = &info
	checkObservations(t, eval(), Observation{"codex", "a", true, true, new(2.0)})
	info.NextExpiresAt = evalNow.Add(3 * time.Hour).Format(time.RFC3339Nano)
	checkObservations(t, eval(), Observation{"codex", "a", true, false, new(3.0)})
	// The provider is asked again after ten minutes, but only at the next check. What was
	// read holds until then.
	info.CheckedAt = evalNow.Add(-pool.StaleUsageMaxAge).Format(time.RFC3339Nano)
	checkObservations(t, eval(), Observation{"codex", "a", true, false, new(3.0)})
	for _, change := range []func(*pool.ResetCreditsInfo){
		func(m *pool.ResetCreditsInfo) { m.Error = "metadata unavailable" },
		func(m *pool.ResetCreditsInfo) { m.AvailableCount = 1 },
		func(m *pool.ResetCreditsInfo) { m.CheckedAt = "" },
		func(m *pool.ResetCreditsInfo) {
			m.CheckedAt = evalNow.Add(-pool.StaleUsageMaxAge - time.Second).Format(time.RFC3339Nano)
		},
		func(m *pool.ResetCreditsInfo) { m.CheckedAt = evalNow.Add(time.Second).Format(time.RFC3339Nano) },
		func(m *pool.ResetCreditsInfo) { m.NextExpiresAt = evalNow.Format(time.RFC3339Nano) },
		func(m *pool.ResetCreditsInfo) { m.NextExpiresAt = "" },
	} {
		m := info
		change(&m)
		a.ResetCredits = &m
		checkObservations(t, eval(), unknown)
		// The count comes from usage even when expiry metadata is unavailable.
		checkObservations(t, Evaluate(Rule{Kind: "reset_available"}, evalSnapshot(a), nil, nil, evalNow),
			Observation{"codex", "a", true, true, new(2.0)})
	}
	// The list can be shorter than the count. A near end counts all the same.
	short := info
	short.AvailableCount, short.NextExpiresAt = 1, evalNow.Add(time.Hour).Format(time.RFC3339Nano)
	a.ResetCredits = &short
	checkObservations(t, eval(), Observation{"codex", "a", true, true, new(1.0)})
	// One that has no end cannot expire soon.
	endless := info
	endless.NextCreditID, endless.NextExpiresAt, endless.Resets = "", "", []pool.BankedReset{{ID: "a"}, {ID: "b"}}
	a.ResetCredits = &endless
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true})
	endless.AvailableCount = 1
	checkObservations(t, eval(), unknown)
	a.Usage.BankedResets, a.ResetCredits = 0, nil
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true})
	checkObservations(t, Evaluate(Rule{Kind: "reset_available"}, evalSnapshot(a), nil, nil, evalNow),
		Observation{"codex", "a", true, false, new(0.0)})
}

func TestResetAlertsRequireExplicitZero(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	for _, tc := range []struct {
		body  string
		known bool
	}{
		{`{"rate_limit":{"allowed":true}}`, false},
		{`{"rate_limit":{"allowed":true},"rate_limit_reset_credits":{"available_count":0}}`, true},
	} {
		u, err := pool.ParseCodexUsage([]byte(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		a.Usage = u
		a.ResetCredits = &pool.ResetCreditsInfo{CheckedAt: evalNow.Format(time.RFC3339)}
		for _, rule := range []Rule{{Kind: "reset_available"}, {Kind: "reset_expiring", Threshold: 24}} {
			got := Evaluate(rule, evalSnapshot(a), nil, nil, evalNow)
			if len(got) != 1 || got[0].Known != tc.known || got[0].Active {
				t.Fatalf("%s: unexpected reset observation %+v", rule.Kind, got)
			}
		}
	}
}

func evalHistory() []pool.HistoryPoint {
	var out []pool.HistoryPoint
	for i, bal := range []float64{30, 25, 20} {
		out = append(out, pool.HistoryPoint{
			Provider: pool.ProviderCodex, Account: "a", At: evalNow.Add(time.Duration(i-2) * 5 * time.Minute).UnixMilli(),
			CreditBal: &bal, WeeklyUsed: new(90.0),
		})
	}
	return out
}

func TestEvaluateCreditHistory(t *testing.T) {
	snap := evalSnapshot(evalAccount(pool.ProviderCodex, "a"))
	points := evalHistory()
	other := points[1]
	other.Account = "other"
	other.CreditBal = nil
	points = append(points, other)
	other.Account, other.Provider = "a", pool.ProviderClaude
	points = append(points, other)
	slices.Reverse(points)
	before := slices.Clone(points)
	eval := func(kind string, threshold float64) []Observation {
		return Evaluate(Rule{Kind: kind, Threshold: threshold}, snap, points, nil, evalNow)
	}
	checkObservations(t, eval("credit_spend", 0), Observation{"codex", "a", true, true, new(5.0)})
	checkObservations(t, eval("depletion", 20), Observation{"codex", "a", true, true, new(20.0)})
	checkObservations(t, eval("depletion", 19), Observation{"codex", "a", true, false, new(20.0)})
	if !reflect.DeepEqual(points, before) {
		t.Fatal("evaluation changed the input history")
	}
	// A flat balance before the decline must not lengthen the projection.
	flat := points[len(points)-1]
	flat.At -= 10 * 60_000
	points = append(points, flat)
	checkObservations(t, eval("depletion", 20), Observation{"codex", "a", true, true, new(20.0)})
	points = evalHistory()
	points[1].CreditBal = new(20.0)
	checkObservations(t, eval("credit_spend", 0), Observation{"codex", "a", true, false, new(0.0)})
	points[1].CreditBal = new(18.0)
	checkObservations(t, eval("credit_spend", 0), Observation{"codex", "a", true, false, new(0.0)})
	for name, change := range map[string]func([]pool.HistoryPoint){
		"unrecorded": func(p []pool.HistoryPoint) { p[2].At -= 1000 },
		"mismatch":   func(p []pool.HistoryPoint) { p[2].CreditBal = new(15.0) },
		"gap":        func(p []pool.HistoryPoint) { p[1].At -= 20 * 60_000; p[0].At -= 20 * 60_000 },
		"missing":    func(p []pool.HistoryPoint) { p[1].CreditBal = nil },
		"invalid":    func(p []pool.HistoryPoint) { p[1].CreditBal = new(math.Inf(1)) },
		"future":     func(p []pool.HistoryPoint) { p[2].At++ },
		"duplicate":  func(p []pool.HistoryPoint) { p[1].At = p[2].At },
	} {
		t.Run(name, func(t *testing.T) {
			points = evalHistory()
			change(points)
			for _, got := range [][]Observation{eval("depletion", 20), eval("credit_spend", 0)} {
				checkObservations(t, got, Observation{Provider: "codex", Account: "a"})
			}
		})
	}
}

func TestEvaluateDepletionNeedsSustainedSpend(t *testing.T) {
	snap := evalSnapshot(evalAccount(pool.ProviderCodex, "a"))
	for name, change := range map[string]func([]pool.HistoryPoint){
		"one charge":    func(p []pool.HistoryPoint) { p[0].CreditBal = new(25.0) },
		"flat latest":   func(p []pool.HistoryPoint) { p[1].CreditBal = new(20.0) },
		"short":         func(p []pool.HistoryPoint) { p[0].At = p[2].At - 4*60_000; p[1].At = p[2].At - 2*60_000 },
		"refill":        func(p []pool.HistoryPoint) { p[0].CreditBal = new(22.0) },
		"week restored": func(p []pool.HistoryPoint) { p[0].WeeklyUsed = new(100.0) },
		"new window":    func(p []pool.HistoryPoint) { p[1].SessionRst = new(evalNow.Add(time.Hour).UnixMilli()) },
		"reset before depletion": func(p []pool.HistoryPoint) {
			for i := range p {
				p[i].WeeklyRst = new(evalNow.Add(15 * time.Minute).UnixMilli())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			points := evalHistory()
			change(points)
			got := Evaluate(Rule{Kind: "depletion", Threshold: 30}, snap, points, nil, evalNow)
			checkObservations(t, got, Observation{Provider: "codex", Account: "a"})
		})
	}
}

func TestDepletionWhileWeeklyAllowanceIsExhausted(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	a.Usage.Weekly.UsedPercent = 100
	points := evalHistory()
	for i := range points {
		points[i].WeeklyUsed = new(100.0)
		points[i].WeeklyRst = new(evalNow.Add(24 * time.Hour).UnixMilli())
		points[i].SessionRst = new(evalNow.Add(5 * time.Minute).UnixMilli())
	}
	eval := func() []Observation {
		return Evaluate(Rule{Kind: "depletion", Threshold: 20}, evalSnapshot(a), points, nil, evalNow)
	}
	want := Observation{"codex", "a", true, true, new(20.0)}
	checkObservations(t, eval(), want)
	// A recent session refill between samples also leaves the week exhausted.
	points[0].SessionRst = new(evalNow.Add(-7 * time.Minute).UnixMilli())
	points[0].SessionUsed, points[1].SessionUsed = new(100.0), new(0.0)
	checkObservations(t, eval(), want)
	for i := range points {
		points[i].WeeklyRst = new(evalNow.Add(10 * time.Minute).UnixMilli())
	}
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a"})
}

func TestEvaluateResetConfirmationIsAnEdge(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	a.Usage.Weekly.UsedPercent = 5
	points := evalHistory()
	points[2].WeeklyUsed = new(5.0)
	eval := func() []Observation {
		return Evaluate(Rule{Kind: "reset_confirmed"}, evalSnapshot(a), points, nil, evalNow)
	}
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true, Active: true})
	points[1].WeeklyUsed = new(55.0)
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true, Active: true})
	points[1].WeeklyUsed = new(5.0)
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true})
	points[1].WeeklyUsed = new(7.0)
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a", Known: true})
	points[1].WeeklyUsed = nil
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a"})
	points = evalHistory()
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a"})
	points = nil
	checkObservations(t, eval(), Observation{Provider: "codex", Account: "a"})
}

func TestEvaluateWeeklyRefillRequiresSameFamily(t *testing.T) {
	a := evalAccount(pool.ProviderAntigravity, "a")
	a.Usage.Windows = []pool.SubscriptionWindow{{Kind: "weekly", ID: "current", UsedPercent: 10}}
	points := evalHistory()[1:]
	for i := range points {
		points[i].Provider = a.Provider
	}
	points[0].Windows = []pool.SubscriptionWindow{
		{Kind: "session", ID: "current", UsedPercent: 10},
		{Kind: "weekly", ID: "other", UsedPercent: 90},
	}
	points[1].Windows = a.Usage.Windows
	points[1].WeeklyUsed = new(10.0)
	eval := func() []Observation {
		return Evaluate(Rule{Kind: "reset_confirmed"}, evalSnapshot(a), points, nil, evalNow)
	}
	checkObservations(t, eval(), Observation{Provider: "antigravity", Account: "a"})
	points[0].Windows[1].ID = "current"
	checkObservations(t, eval(), Observation{Provider: "antigravity", Account: "a", Known: true, Active: true})
}

func TestEvaluateAvailability(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	b := evalAccount(pool.ProviderCodex, "b")
	c := evalAccount(pool.ProviderClaude, "c")
	a.State, a.Usage, a.UsageAt, a.Error = pool.StateSignedOut, nil, nil, "login failed"
	b.ProxyUnavailable = true
	c.ExcludedModels = []string{"*"}
	snap := evalSnapshot(a, b, c)
	checkObservations(t, Evaluate(Rule{Kind: "account_unavailable"}, snap, nil, nil, evalNow),
		Observation{"codex", "a", true, true, nil}, Observation{"codex", "b", true, true, nil}, Observation{"claude", "c", true, false, nil})
	r := Rule{Kind: "pool_exhausted"}
	eval := func() []Observation { return Evaluate(r, snap, nil, nil, evalNow) }
	unknown := Observation{Provider: "codex"}
	checkObservations(t, eval(), unknown, Observation{Provider: "claude", Known: true, Active: true})
	r.Provider = "xai"
	checkObservations(t, eval())
	r.Provider = "codex"
	b.ProxyUnavailable = false
	b.State = pool.StateExhausted
	snap = evalSnapshot(a, b, c)
	checkObservations(t, eval(), Observation{Provider: "codex", Known: true, Active: true})
	b.Stale = true
	snap = evalSnapshot(a, b, c)
	checkObservations(t, eval(), unknown)
	a = evalAccount(pool.ProviderCodex, "a")
	a.State = pool.StateCredits
	snap = evalSnapshot(a, b, c)
	checkObservations(t, eval(), Observation{Provider: "codex", Known: true})
	a.Models = nil
	snap = evalSnapshot(a)
	checkObservations(t, eval(), unknown)
}

func TestEvaluatePoolHealth(t *testing.T) {
	snap := evalSnapshot(evalAccount(pool.ProviderCodex, "a"))
	eval := func(kind string) []Observation { return Evaluate(Rule{Kind: kind}, snap, nil, nil, evalNow) }
	checkObservations(t, eval("stale_pool"), Observation{Known: true})
	for _, h := range []pool.PoolHealth{
		{Enabled: true, Stale: true}, {Enabled: true, Error: "pool read failed"}, {Enabled: true, ConsecutiveFailures: 1},
	} {
		snap.Health = h
		checkObservations(t, eval("stale_pool"), Observation{Known: true, Active: true})
		checkObservations(t, eval("account_unavailable"), Observation{Provider: "codex", Account: "a"})
		checkObservations(t, eval("pool_exhausted"), Observation{Provider: "codex"})
	}
	snap.Health = pool.PoolHealth{Enabled: true}
	snap.UpdatedAt = evalNow.Add(-31 * time.Minute).Format(time.RFC3339)
	checkObservations(t, eval("stale_pool"), Observation{Known: true, Active: true})
	snap.UpdatedAt = ""
	checkObservations(t, eval("stale_pool"), Observation{})
	snap.Health.LastSuccessAt = evalNow.Format(time.RFC3339)
	checkObservations(t, eval("stale_pool"), Observation{Known: true})
}

func TestEvaluateErrorRateCountsRecentCompletedUpstreamOutcomes(t *testing.T) {
	at := evalNow.Format(time.RFC3339Nano)
	traffic := []telemetry.RequestRecord{
		{CompletedAt: at, Status: "refused"}, {CompletedAt: at, Status: "aborted", Attempts: 1},
		{CompletedAt: "bad", Status: "failed"}, {CompletedAt: evalNow.Add(time.Millisecond).Format(time.RFC3339Nano), Status: "failed"},
		{CompletedAt: evalNow.Add(-5*time.Minute - time.Millisecond).Format(time.RFC3339Nano), Status: "failed"},
		{CompletedAt: evalNow.Add(-5 * time.Minute).Format(time.RFC3339Nano), Status: "failed", Attempts: 3},
		{CompletedAt: at, Status: "failed"},
	}
	for range 7 {
		traffic = append(traffic, telemetry.RequestRecord{CompletedAt: at, Status: "success"})
	}
	r := Rule{Kind: "error_rate", Threshold: 20}
	eval := func() []Observation { return Evaluate(r, pool.PoolSnapshot{}, nil, traffic, evalNow) }
	checkObservations(t, eval(), Observation{})
	traffic = append(traffic, telemetry.RequestRecord{CompletedAt: at, Status: "success", Attempts: 2, Failovers: 1})
	checkObservations(t, eval(), Observation{Known: true, Active: true, Value: new(20.0)})
	r.Threshold = 21
	checkObservations(t, eval(), Observation{Known: true, Value: new(20.0)})
}

func TestDepletionClearsAfterResetOrSustainedPause(t *testing.T) {
	a := evalAccount(pool.ProviderCodex, "a")
	r := Rule{Kind: "depletion", Threshold: 20}
	for _, change := range []func([]pool.HistoryPoint){
		func(points []pool.HistoryPoint) { points[1].CreditBal = new(15.0) },
		func(points []pool.HistoryPoint) { points[0].CreditBal = new(20.0); points[1].CreditBal = new(20.0) },
		func(points []pool.HistoryPoint) {
			points[1].WeeklyUsed = new(100.0)
			points[2].WeeklyUsed = new(0.0)
			a.Usage.Weekly.UsedPercent = 0
		},
	} {
		points := evalHistory()
		change(points)
		checkObservations(t, Evaluate(r, evalSnapshot(a), points, nil, evalNow), Observation{Provider: "codex", Account: "a", Known: true})
	}
}

// The dashboard offers a check every 15 minutes. One lands that long after the last, and as
// much later as the check itself takes.
func TestPaceSurvivesEveryIntervalTheDashboardOffers(t *testing.T) {
	for _, tc := range []struct {
		interval int
		apart    time.Duration
		known    bool
	}{
		{180, 3 * time.Minute, true},
		{180, 15 * time.Minute, true},
		{180, 15*time.Minute + 4*time.Second, false},
		{900, 15*time.Minute + 4*time.Second, true},
		{900, 26 * time.Minute, true}, // The check between them failed.
		{600, 26 * time.Minute, false},
	} {
		snap := evalSnapshot(evalAccount(pool.ProviderCodex, "a"))
		snap.Settings.IntervalSeconds = tc.interval
		points := evalHistory()
		for i := range points {
			points[i].At = evalNow.Add(time.Duration(i-2) * tc.apart).UnixMilli()
		}
		for kind, threshold := range map[string]float64{"credit_spend": 0, "depletion": 60} {
			got := Evaluate(Rule{Kind: kind, Threshold: threshold}, snap, points, nil, evalNow)
			if len(got) != 1 || got[0].Known != tc.known || tc.known && *got[0].Value <= 0 {
				t.Errorf("%s every %d s with readings %s apart: %+v, want known=%v", kind, tc.interval, tc.apart, got, tc.known)
			}
		}
	}
}
