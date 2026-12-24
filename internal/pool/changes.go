package pool

import "strings"

// ChangeKind says what happened between two published checks.
type ChangeKind string

const (
	// ChangeLeader: new requests for a provider now go to a different account.
	ChangeLeader ChangeKind = "leader"
	// ChangeStopped: no account of a provider can take a request any more.
	ChangeStopped ChangeKind = "stopped"
	// ChangeRunning: a provider that had stopped can take requests again.
	ChangeRunning ChangeKind = "running"
	// ChangeUsedUp, ChangeCredits, ChangeSignedOut and ChangeBack are about one account.
	ChangeUsedUp    ChangeKind = "used-up"
	ChangeCredits   ChangeKind = "credits"
	ChangeSignedOut ChangeKind = "signed-out"
	ChangeBack      ChangeKind = "back"
)

// Change is something a person would want to find in the activity log later.
type Change struct {
	Kind     ChangeKind
	Provider Provider
	// Account is who the change is about. For ChangeLeader it is the account that took over.
	Account string
	// Reason is the burn-order decision's own explanation. For ChangeLeader it explains the
	// account that stepped back, which From names.
	From, Reason string
}

// maxChanges bounds what one check can add to the log, which keeps 250 events.
const maxChanges = 12

// Leaders names the account that new requests go to, per provider: the one serving most of
// its models. A model with its own limit can be served elsewhere. Credit-only service counts
// only where nothing is served from an allowance.
func Leaders(models []ModelAvailability) map[Provider]string {
	type tally struct{ plan, credit map[string]int }
	byProvider := map[Provider]tally{}
	for _, m := range models {
		if m.PrimaryAccount == "" {
			continue
		}
		t, ok := byProvider[m.Provider]
		if !ok {
			t = tally{map[string]int{}, map[string]int{}}
			byProvider[m.Provider] = t
		}
		if m.EligibleCount > 0 {
			t.plan[m.PrimaryAccount]++
		} else {
			t.credit[m.PrimaryAccount]++
		}
	}
	leaders := make(map[Provider]string, len(byProvider))
	for provider, t := range byProvider {
		counts := t.plan
		if len(counts) == 0 {
			counts = t.credit
		}
		best := ""
		for name, n := range counts {
			if best == "" || n > counts[best] || n == counts[best] && name < best {
				best = name
			}
		}
		leaders[provider] = best
	}
	return leaders
}

// changesBetween compares two published checks. Accounts that were added or removed, and
// moves the reader made themselves with a pin, already have their own log entries.
func changesBetween(before, after []AccountStatus, led, leads map[Provider]string, rules []Override) []Change {
	old := make(map[string]AccountStatus, len(before))
	had := map[Provider]bool{}
	for _, a := range before {
		old[a.Name] = a
		had[a.Provider] = true
	}
	byName := make(map[string]AccountStatus, len(after))
	present := map[Provider]bool{}
	var out []Change
	for _, a := range after {
		byName[a.Name] = a
		present[a.Provider] = true
		was, known := old[a.Name]
		if !known || was.State == a.State {
			continue
		}
		change := Change{Provider: a.Provider, Account: accountName(a), Reason: a.Reason}
		served := was.State == StateReady || was.State == StateSessionLimited
		switch {
		case a.State == StateSignedOut:
			change.Kind = ChangeSignedOut
		case a.State == StateExhausted && served:
			change.Kind = ChangeUsedUp
		case a.State == StateCredits && served:
			change.Kind = ChangeCredits
		case a.State == StateReady && (was.State == StateExhausted || was.State == StateCredits || was.State == StateSignedOut):
			change.Kind = ChangeBack
		default:
			continue // A short pause for a 5-hour window, or a reading that failed once.
		}
		out = append(out, change)
	}
	pinned := map[Provider]bool{}
	for _, rule := range rules {
		if rule.Kind == OverridePin {
			pinned[rule.Provider] = true
		}
	}
	var moves []Change
	for _, provider := range []Provider{ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderXAI} {
		from, to := led[provider], leads[provider]
		// A provider with nobody before did not stop. Its first account is no change here.
		if led == nil || from == to || !present[provider] || !had[provider] {
			continue
		}
		change := Change{Provider: provider}
		switch {
		case to == "":
			change.Kind, change.From, change.Reason = ChangeStopped, accountName(byName[from]), byName[from].Reason
		case from == "":
			change.Kind, change.Account = ChangeRunning, accountName(byName[to])
		case pinned[provider]:
			continue
		default:
			change.Kind, change.Account = ChangeLeader, accountName(byName[to])
			if a, ok := byName[from]; ok {
				change.From, change.Reason = accountName(a), a.Reason
			}
		}
		moves = append(moves, change)
	}
	// What happened to a whole provider matters more than one account more or less.
	return append(out[:min(len(out), maxChanges-len(moves))], moves...)
}

func accountName(a AccountStatus) string {
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return strings.TrimSuffix(a.Name, ".json")
}

// OnChanges registers a listener for what each check changed.
func (c *Controller) OnChanges(fn func([]Change)) {
	c.mu.Lock()
	c.poolChanged = fn
	c.mu.Unlock()
}
