package pool

import (
	"fmt"
	"testing"
)

func status(name string, provider Provider, state AccountState) AccountStatus {
	return AccountStatus{ID: name + ".json", Name: name + ".json", Provider: provider, State: state, Reason: name + " reason"}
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
		if got := fmt.Sprint(summaries(changesBetween(tc.before, tc.after, tc.led, tc.leads, tc.rules))); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
	var before, after []AccountStatus
	for i := range 40 {
		before = append(before, status(fmt.Sprint(i), ProviderClaude, StateReady))
		after = append(after, status(fmt.Sprint(i), ProviderClaude, StateExhausted))
	}
	changes := changesBetween(before, after, map[Provider]string{ProviderClaude: "0.json"}, map[Provider]string{}, nil)
	if len(changes) != maxChanges || changes[maxChanges-1].Kind != ChangeStopped {
		t.Errorf("one check logged %d changes, and whether the provider stopped was among them: %v", len(changes), summaries(changes))
	}
}
