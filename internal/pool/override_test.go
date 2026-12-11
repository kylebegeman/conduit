package pool

import (
	"reflect"
	"testing"
	"time"
)

func overrideInputs(now time.Time) []AccountInput {
	soon := now.Add(18 * time.Hour).UnixMilli()
	later := now.Add(96 * time.Hour).UnixMilli()
	session := now.Add(2 * time.Hour).UnixMilli()
	balance := 40.0
	codex := func(name string, weeklyUsed float64, reset int64) AccountInput {
		return AccountInput{
			Name: name, Provider: ProviderCodex, Models: []string{"gpt-6-astra", "gpt-6-luna"}, UsageAt: &now,
			Usage: &Usage{
				Provider: ProviderCodex,
				Session:  &UsageWindow{UsedPercent: 10, ResetsAt: &session},
				Weekly:   &UsageWindow{UsedPercent: weeklyUsed, ResetsAt: &reset},
				Credits:  &CreditInfo{HasCredits: true, Balance: &balance},
			},
		}
	}
	return []AccountInput{
		codex("codex-a.json", 40, soon),
		codex("codex-b.json", 20, later),
		codex("codex-spent.json", 100, later),
		{
			Name: "claude-a.json", Provider: ProviderClaude, Models: []string{"claude-opus-5-5"}, UsageAt: &now,
			Usage: &Usage{Provider: ProviderClaude, ExtraUsageEnabled: ptrBoolTest(false), Session: &UsageWindow{UsedPercent: 5, ResetsAt: &session}, Weekly: &UsageWindow{UsedPercent: 30, ResetsAt: &soon}},
		},
	}
}

func ptrBoolTest(v bool) *bool { return &v }

func decisionFor(t *testing.T, decisions []Decision, name string) Decision {
	t.Helper()
	for _, d := range decisions {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("no decision for %s", name)
	return Decision{}
}

func TestPinRoutesAProviderThroughOneAccount(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	settings := DefaultPolicySettings()
	base := Decide(overrideInputs(now), settings, now)
	pinned := ApplyOverrides(base, []Override{{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex}}, now)

	pin := decisionFor(t, pinned, "codex-b.json")
	if pin.Manual == nil || pin.Manual.Kind != "pinned" || len(pin.ExcludedModels) != 0 {
		t.Fatalf("pinned account: %+v", pin)
	}
	for _, name := range []string{"codex-a.json", "codex-spent.json"} {
		d := decisionFor(t, pinned, name)
		if d.Manual == nil || d.Manual.Kind != "sidelined" || d.Manual.By != "codex-b.json" || !reflect.DeepEqual(d.ExcludedModels, []string{"*"}) {
			t.Errorf("%s should be set aside with every model excluded: %+v", name, d)
		}
		if d.Priority >= pin.Priority {
			t.Errorf("%s (priority %d) must rank below the pinned account (%d)", name, d.Priority, pin.Priority)
		}
	}
	// A pin on one provider leaves the others alone.
	claude := decisionFor(t, pinned, "claude-a.json")
	if claude.Manual != nil || !reflect.DeepEqual(claude, decisionFor(t, base, "claude-a.json")) {
		t.Errorf("claude changed under a codex pin: %+v", claude)
	}
	// The automatic decisions are not edited in place.
	if decisionFor(t, base, "codex-a.json").Manual != nil {
		t.Error("ApplyOverrides changed its input")
	}
}

func TestPinCreditsAreAllowedOnlyWhenAsked(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	settings := DefaultPolicySettings() // credits limited to gpt-6-luna
	base := Decide(overrideInputs(now), settings, now)
	if got := decisionFor(t, base, "codex-spent.json"); got.State != StateCredits || !reflect.DeepEqual(got.ExcludedModels, []string{"gpt-6-astra"}) {
		t.Fatalf("spent account should be on credits with the allowlist applied: %+v", got)
	}

	withheld := ApplyOverrides(base, []Override{{Kind: OverridePin, Account: "codex-spent.json", Provider: ProviderCodex}}, now)
	if got := decisionFor(t, withheld, "codex-spent.json"); !reflect.DeepEqual(got.ExcludedModels, []string{"gpt-6-astra"}) {
		t.Errorf("a pin without credits must keep the credit allowlist: %+v", got)
	}

	allowed := ApplyOverrides(base, []Override{{Kind: OverridePin, Account: "codex-spent.json", Provider: ProviderCodex, AllowCredits: true}}, now)
	got := decisionFor(t, allowed, "codex-spent.json")
	if len(got.ExcludedModels) != 0 || got.Manual == nil || !got.Manual.AllowCredits {
		t.Errorf("a pin with credits must allow every model: %+v", got)
	}
}

func TestPauseTakesOneAccountOut(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	base := Decide(overrideInputs(now), DefaultPolicySettings(), now)
	paused := ApplyOverrides(base, []Override{{Kind: OverridePause, Account: "codex-a.json", Provider: ProviderCodex}}, now)
	if d := decisionFor(t, paused, "codex-a.json"); d.Manual == nil || d.Manual.Kind != "paused" || !reflect.DeepEqual(d.ExcludedModels, []string{"*"}) {
		t.Errorf("paused account: %+v", d)
	}
	if d := decisionFor(t, paused, "codex-b.json"); d.Manual != nil || len(d.ExcludedModels) != 0 {
		t.Errorf("the other account must stay in rotation: %+v", d)
	}
}

func TestOverridesEndAndIgnoreMissingAccounts(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	base := Decide(overrideInputs(now), DefaultPolicySettings(), now)
	past := now.Add(-time.Minute).Format(time.RFC3339)
	future := now.Add(time.Hour).Format(time.RFC3339)

	for name, rules := range map[string][]Override{
		"ended":           {{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex, Until: past}},
		"unreadable end":  {{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex, Until: "soon"}},
		"account is gone": {{Kind: OverridePin, Account: "codex-removed.json", Provider: ProviderCodex}},
	} {
		if got := ApplyOverrides(base, rules, now); !reflect.DeepEqual(got, base) {
			t.Errorf("%s: the automatic order should stand", name)
		}
	}
	live := ApplyOverrides(base, []Override{{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex, Until: future}}, now)
	if d := decisionFor(t, live, "codex-b.json"); d.Manual == nil || d.Manual.Until != future {
		t.Errorf("a rule with time left must apply and carry its end: %+v", d)
	}
}

func TestSetOverrideReplacesWhatItSupersedes(t *testing.T) {
	rules := SetOverride(nil, Override{Kind: OverridePin, Account: "codex-a.json", Provider: ProviderCodex})
	rules = SetOverride(rules, Override{Kind: OverridePause, Account: "claude-a.json", Provider: ProviderClaude})
	// A second pin on the same provider replaces the first.
	rules = SetOverride(rules, Override{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex})
	if len(rules) != 2 || rules[0].Account != "claude-a.json" || rules[1].Account != "codex-b.json" {
		t.Fatalf("after re-pinning: %+v", rules)
	}
	// Pausing the pinned account ends its pin.
	rules = SetOverride(rules, Override{Kind: OverridePause, Account: "codex-b.json", Provider: ProviderCodex})
	if len(rules) != 2 || rules[1].Kind != OverridePause {
		t.Fatalf("after pausing the pinned account: %+v", rules)
	}
	kept, dropped := DropOverrides(rules, func(o Override) bool { return o.Provider == ProviderCodex })
	if len(kept) != 1 || len(dropped) != 1 || kept[0].Provider != ProviderClaude {
		t.Fatalf("drop by provider: kept %+v dropped %+v", kept, dropped)
	}
}

func TestControllerKeepsOverridesAcrossRestartsAndEndsThem(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	dir := t.TempDir()
	settings := DefaultPolicySettings()

	seed := func(c *Controller) {
		inputs := overrideInputs(now)
		byName := map[string]Decision{}
		for _, d := range Decide(inputs, settings, now) {
			byName[d.Name] = d
		}
		stamp := now.Format(time.RFC3339)
		for _, in := range inputs {
			d := byName[in.Name]
			c.snapshot.Accounts = append(c.snapshot.Accounts, AccountStatus{
				ID: in.Name, Name: in.Name, Provider: in.Provider, Models: in.Models, Usage: in.Usage, UsageAt: &stamp,
				State: d.State, Priority: d.Priority, ExcludedModels: d.ExcludedModels, Reason: d.Reason,
			})
		}
	}

	first := NewController(nil, settings, dir, false, nil, clock)
	seed(first)
	until := now.Add(30 * time.Minute).Format(time.RFC3339)
	first.SetOverrides([]Override{{Kind: OverridePin, Account: "codex-b.json", Provider: ProviderCodex, AllowCredits: true, Until: until}})

	// Readers see the rule at once, before any collection pass.
	for _, a := range first.Snapshot().Accounts {
		switch a.Name {
		case "codex-b.json":
			if a.Manual == nil || a.Manual.Kind != "pinned" {
				t.Fatalf("pinned account in the snapshot: %+v", a.Manual)
			}
		case "codex-a.json", "codex-spent.json":
			if a.Manual == nil || a.Manual.Kind != "sidelined" || !reflect.DeepEqual(a.ExcludedModels, []string{"*"}) {
				t.Fatalf("%s in the snapshot: %+v %v", a.Name, a.Manual, a.ExcludedModels)
			}
		}
	}

	// A restart keeps the rule.
	second := NewController(nil, settings, dir, false, nil, clock)
	if got := second.Overrides(); len(got) != 1 || got[0].Account != "codex-b.json" || !got[0].AllowCredits {
		t.Fatalf("after a restart: %+v", got)
	}

	// When its time is up the rule is dropped, saved as dropped, and reported once.
	var ended []Override
	second.OnOverrideEnded(func(o Override) { ended = append(ended, o) })
	now = now.Add(31 * time.Minute)
	if live := second.liveOverrides(now); len(live) != 0 {
		t.Fatalf("the rule should have ended: %+v", live)
	}
	second.liveOverrides(now)
	if len(ended) != 1 || ended[0].Account != "codex-b.json" {
		t.Fatalf("ended rules reported: %+v", ended)
	}
	if got := NewController(nil, settings, dir, false, nil, clock).Overrides(); len(got) != 0 {
		t.Fatalf("an ended rule came back after a restart: %+v", got)
	}
}
