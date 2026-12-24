package pool

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func status(name string, provider Provider, state AccountState) AccountStatus {
	return AccountStatus{ID: name + ".json", Name: name + ".json", Provider: provider, State: state, Reason: "an engine reason"}
}

func summaries(changes []Change) (out []string) {
	for _, c := range changes {
		out = append(out, fmt.Sprintf("%s %s %s<%s", c.Kind, c.Provider, c.Account, c.From))
	}
	return out
}

func TestLeadersFollowServiceNotRank(t *testing.T) {
	model := func(id, primary string, eligible int) ModelAvailability {
		return ModelAvailability{ID: id, Provider: ProviderClaude, PrimaryAccount: primary, EligibleCount: eligible}
	}
	for name, tc := range map[string]struct {
		models []ModelAvailability
		want   string
	}{
		"most models win":            {[]ModelAvailability{model("a", "one", 2), model("b", "two", 2), model("c", "two", 1)}, "two"},
		"credits only as a last way": {[]ModelAvailability{model("a", "paid", 0), model("b", "paid", 0), model("c", "plan", 1)}, "plan"},
		"credits when nothing else":  {[]ModelAvailability{model("a", "paid", 0), model("b", "", 0)}, "paid"},
		"ties are stable":            {[]ModelAvailability{model("a", "two", 1), model("b", "one", 1)}, "one"},
		"nobody":                     {[]ModelAvailability{model("a", "", 0)}, ""},
	} {
		if got := Leaders(tc.models)[ProviderClaude]; got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestChangesNameWhatAPersonWouldLookFor(t *testing.T) {
	const a, b = "a.json", "b.json"
	lead := func(name string) map[Provider]string { return map[Provider]string{ProviderCodex: name} }
	pair := func(first, second AccountState) []AccountStatus {
		return []AccountStatus{status("a", ProviderCodex, first), status("b", ProviderCodex, second)}
	}
	ready := pair(StateReady, StateReady)
	pin := []Override{{Kind: OverridePin, Provider: ProviderCodex, Account: b}}
	for name, tc := range map[string]struct {
		before, after []AccountStatus
		led, leads    map[Provider]string
		rules         []Override
		want          string
	}{
		"nothing happened":         {ready, ready, lead(a), lead(a), nil, "[]"},
		"the line moved on":        {ready, pair(StateExhausted, StateReady), lead(a), lead(b), nil, "[used-up codex a< leader codex b<a]"},
		"a rest is only a move":    {ready, pair(StateSessionLimited, StateReady), lead(a), lead(b), nil, "[leader codex b<a]"},
		"the reader pinned it":     {ready, ready, lead(a), lead(b), pin, "[]"},
		"on credits":               {pair(StateReady, StateReady), pair(StateCredits, StateReady), lead(b), lead(b), nil, "[credits codex a<]"},
		"everything stopped":       {ready, pair(StateSignedOut, StateSessionLimited), lead(a), lead(""), nil, "[signed-out codex a< stopped codex <a]"},
		"running again":            {pair(StateExhausted, StateExhausted), pair(StateReady, StateExhausted), lead(""), lead(a), nil, "[back codex a< running codex a<]"},
		"one failed reading":       {ready, pair(StateUnknown, StateReady), lead(b), lead(b), nil, "[]"},
		"the first check":          {nil, ready, nil, lead(a), nil, "[]"},
		"the last account left":    {ready[:1], nil, lead(a), lead(""), nil, "[]"},
		"a new account is no news": {ready[:1], ready, lead(a), lead(a), nil, "[]"},
		// Nothing had stopped. The sign-in has its own entry.
		"the first account ever": {nil, ready[:1], map[Provider]string{}, lead(a), nil, "[]"},
	} {
		if got := fmt.Sprint(summaries(changesBetween(tc.before, tc.after, tc.led, tc.leads, tc.rules, quotaNow))); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
	var before, after []AccountStatus
	for i := range 40 {
		before = append(before, status(fmt.Sprint(i), ProviderClaude, StateReady))
		after = append(after, status(fmt.Sprint(i), ProviderClaude, StateExhausted))
	}
	changes := changesBetween(before, after, map[Provider]string{ProviderClaude: "0.json"}, map[Provider]string{}, nil, quotaNow)
	if len(changes) != maxChanges || changes[maxChanges-1].Kind != ChangeStopped {
		t.Errorf("one check logged %d changes, and whether the provider stopped was among them: %v", len(changes), summaries(changes))
	}
}

func TestChangesKnowWhyRequestsMoved(t *testing.T) {
	now := quotaNow
	at := func(d time.Duration) *int64 { ms := now.Add(d).UnixMilli(); return &ms }
	iso := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	const hour, day = time.Hour, 24 * time.Hour
	// A ready Claude account, half way, with nothing in its way.
	account := func(name string, week time.Duration, change func(*AccountStatus)) AccountStatus {
		a := status(name, ProviderClaude, StateReady)
		a.Priority, a.Models = 99, []string{"opus", "haiku"}
		a.Usage = &Usage{
			Provider: ProviderClaude, ExtraUsageEnabled: new(false),
			Session: &UsageWindow{UsedPercent: 50, ResetsAt: at(2 * hour)}, Weekly: &UsageWindow{UsedPercent: 50, ResetsAt: at(week)},
		}
		if change != nil {
			change(&a)
		}
		return a
	}
	codex := func(change func(*AccountStatus)) func(*AccountStatus) {
		return func(a *AccountStatus) { a.Provider, a.Usage.Provider = ProviderCodex, ProviderCodex; change(a) }
	}
	first := func(a *AccountStatus) { a.Priority = 100 }
	for name, tc := range map[string]struct {
		from    func(*AccountStatus)
		to      func(*AccountStatus)
		toWeek  time.Duration
		cause   Cause
		until   string
		nothing bool // Nobody took over.
	}{
		"used up":    {from: func(a *AccountStatus) { a.State = StateExhausted; a.Usage.Weekly.UsedPercent = 100 }, cause: CauseUsedUp, until: iso(3 * day)},
		"on credits": {from: codex(func(a *AccountStatus) { a.State = StateCredits; a.Usage.Weekly.UsedPercent = 100 }), to: codex(first), cause: CauseUsedUp, until: iso(3 * day)},
		"both on credits": {
			from: codex(func(a *AccountStatus) { a.State = StateCredits; a.Usage.Weekly.UsedPercent = 100 }),
			to:   codex(func(a *AccountStatus) { a.State = StateCredits; a.Usage.Weekly.UsedPercent = 100; a.Priority = 100 }),
		},
		"refused without a full window": {from: codex(func(a *AccountStatus) { a.State = StateExhausted; a.Usage.LimitReached = true }), to: codex(first), cause: CauseUsedUp},
		"nearly full":                   {from: func(a *AccountStatus) { a.Usage.Session.UsedPercent = 90 }, cause: CauseNearlyFull, until: iso(2 * hour)},
		"nearly full, both, but sooner": {
			from:   func(a *AccountStatus) { a.Usage.Session.UsedPercent = 95 },
			to:     func(a *AccountStatus) { a.Usage.Session.UsedPercent = 91; a.Priority = 100 },
			toWeek: day, cause: CauseSooner, until: iso(day),
		},
		"window full":               {from: func(a *AccountStatus) { a.State = StateSessionLimited; a.Usage.Session.UsedPercent = 100 }, cause: CauseWindowFull, until: iso(2 * hour)},
		"signed out":                {from: func(a *AccountStatus) { a.State = StateSignedOut; a.Usage = nil }, cause: CauseSignedOut},
		"paused":                    {from: func(a *AccountStatus) { a.Manual = &ManualRule{Kind: "paused"}; a.ExcludedModels = []string{"*"} }, cause: CausePaused},
		"paused for a while":        {from: func(a *AccountStatus) { a.Manual = &ManualRule{Kind: "paused", Until: iso(hour)} }, cause: CausePaused, until: iso(hour)},
		"not read":                  {from: func(a *AccountStatus) { a.State = StateUnknown }, cause: CauseUnread},
		"paid extra on":             {from: func(a *AccountStatus) { a.Usage.ExtraUsageEnabled = new(true); a.ExcludedModels = []string{"*"} }, cause: CausePaidOn},
		"paid extra unknown":        {from: func(a *AccountStatus) { a.Usage.ExtraUsageEnabled = nil; a.ExcludedModels = []string{"*"} }, cause: CausePaidUnknown},
		"paid extra on and allowed": {from: func(a *AccountStatus) { a.Usage.ExtraUsageEnabled = new(true) }},
		"cooling down":              {from: func(a *AccountStatus) { a.Cooldowns = []ProxyCooldown{{Scope: "credential", RetryAt: *at(hour)}} }, cause: CauseCooling, until: iso(hour)},
		"cooled down":               {from: func(a *AccountStatus) { a.Cooldowns = []ProxyCooldown{{Scope: "credential", RetryAt: *at(-hour)}} }},
		"still fine":                {toWeek: day, cause: CauseSooner, until: iso(day)},
		"fine, and nobody knows":    {},
		"behind on paper":           {toWeek: day, to: func(a *AccountStatus) { a.Priority = 98 }},
		"no route":                  {from: func(a *AccountStatus) { a.ProxyUnavailable = true }, nothing: true},
		"set aside, nobody left":    {from: func(a *AccountStatus) { a.Manual = &ManualRule{Kind: "sidelined", By: "b.json"} }, nothing: true, cause: CauseSetAside},
		"used up, nobody left":      {from: func(a *AccountStatus) { a.State = StateExhausted; a.Usage.Weekly.UsedPercent = 100 }, nothing: true, cause: CauseUsedUp, until: iso(3 * day)},
	} {
		if tc.toWeek == 0 {
			tc.toWeek = 5 * day
		}
		if tc.to == nil {
			tc.to = first
		}
		from, to := account("a", 3*day, tc.from), account("b", tc.toWeek, tc.to)
		leads := map[Provider]string{from.Provider: "b.json"}
		if tc.nothing {
			leads = nil
		}
		// The states themselves did not change here, so the move is the only news.
		pool := []AccountStatus{from, to}
		got := changesBetween(pool, pool, map[Provider]string{from.Provider: "a.json"}, leads, nil, now)
		if len(got) != 1 || got[0].From != "a" || got[0].Cause != tc.cause || got[0].Until != tc.until {
			t.Errorf("%s: %+v, want %q until %q", name, got, tc.cause, tc.until)
		}
	}
}

func TestUsedUpAndCreditsKnowTheirResetAndModels(t *testing.T) {
	now := quotaNow
	at := func(d time.Duration) *int64 { ms := now.Add(d).UnixMilli(); return &ms }
	iso := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	full := func(d time.Duration) *UsageWindow { return &UsageWindow{UsedPercent: 100, ResetsAt: at(d)} }
	models := []string{"astra", "luna", "sol"}
	for name, tc := range map[string]struct {
		state          AccountState
		usage          Usage
		excluded       []string
		manual         *ManualRule
		noModels       bool
		resets, period string
		spend          CreditModels
	}{
		"a week":            {state: StateExhausted, usage: Usage{Provider: ProviderClaude, Session: &UsageWindow{ResetsAt: at(time.Hour)}, Weekly: full(48 * time.Hour)}, resets: iso(48 * time.Hour), period: "week"},
		"a week, no date":   {state: StateExhausted, usage: Usage{Provider: ProviderClaude, Session: full(time.Hour), Weekly: &UsageWindow{UsedPercent: 100}}, period: "week"},
		"a month":           {state: StateExhausted, usage: Usage{Provider: ProviderXAI, Windows: []SubscriptionWindow{{Kind: "monthly", UsedPercent: 100, ResetsAt: at(72 * time.Hour)}}}, resets: iso(72 * time.Hour), period: "month"},
		"no window is full": {state: StateExhausted, usage: Usage{Provider: ProviderCodex, LimitReached: true, Weekly: &UsageWindow{UsedPercent: 70, ResetsAt: at(48 * time.Hour)}}},
		// Argon waits for its week. Carbon's own limit is over first.
		"the first Google model": {state: StateExhausted, usage: Usage{Provider: ProviderAntigravity,
			Scoped:  []ScopedLimit{{Model: "gemini-argon-1", UsedPercent: 100, ResetsAt: at(time.Hour)}, {Model: "gemini-carbon-1", UsedPercent: 100, ResetsAt: at(5 * time.Hour)}},
			Windows: []SubscriptionWindow{{ID: "gemini-argon-weekly", Kind: "weekly", UsedPercent: 100, ResetsAt: at(50 * time.Hour)}, {ID: "gemini-carbon-weekly", Kind: "weekly", UsedPercent: 40, ResetsAt: at(2 * time.Hour)}},
		}, resets: iso(5 * time.Hour)},
		"some models":       {state: StateCredits, usage: Usage{Provider: ProviderCodex, Weekly: full(48 * time.Hour)}, excluded: []string{"astra"}, resets: iso(48 * time.Hour), period: "week", spend: CreditModels{Known: true, Names: []string{"luna", "sol"}}},
		"every model":       {state: StateCredits, usage: Usage{Provider: ProviderCodex, Weekly: full(48 * time.Hour)}, resets: iso(48 * time.Hour), period: "week", spend: CreditModels{Known: true, Every: true}},
		"no model":          {state: StateCredits, usage: Usage{Provider: ProviderCodex, Weekly: full(48 * time.Hour)}, excluded: []string{"*"}, resets: iso(48 * time.Hour), period: "week", spend: CreditModels{Known: true}},
		"paused by hand":    {state: StateCredits, usage: Usage{Provider: ProviderCodex, Weekly: full(48 * time.Hour)}, excluded: []string{"*"}, manual: &ManualRule{Kind: "paused"}, resets: iso(48 * time.Hour), period: "week"},
		"models not listed": {state: StateCredits, usage: Usage{Provider: ProviderCodex, Weekly: full(48 * time.Hour)}, excluded: []string{"*"}, noModels: true, resets: iso(48 * time.Hour), period: "week"},
	} {
		before := status("a", tc.usage.Provider, StateReady)
		after := status("a", tc.usage.Provider, tc.state)
		after.Usage, after.Models, after.ExcludedModels, after.Manual = &tc.usage, models, tc.excluded, tc.manual
		if tc.noModels {
			after.Models = nil
		}
		got := changesBetween([]AccountStatus{before}, []AccountStatus{after}, nil, nil, nil, now)
		if len(got) != 1 || got[0].Resets != tc.resets || got[0].Period != tc.period || !reflect.DeepEqual(got[0].Spend, tc.spend) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
