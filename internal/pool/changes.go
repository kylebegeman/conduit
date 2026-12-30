package pool

import (
	"slices"
	"time"
)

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
	// From is the account that stepped back, or the last one to stop, and Cause is why.
	From  string
	Cause Cause
	// Until is when Cause ends. With CauseSooner and CauseBanked it is when Account resets.
	Until string
	// Resets is when the allowance of an account that is used up or on credits resets, and
	// Period how long that allowance lasts: "week", "month", or empty when it has no name.
	Resets, Period string
	// Spend says which models may spend credits, for ChangeCredits.
	Spend CreditModels
}

// Cause is why requests left an account. The zero value means that Conduit cannot say.
type Cause string

const (
	CauseUsedUp      Cause = "used-up"
	CauseNearlyFull  Cause = "nearly-full" // Its 5-hour window is, so the others go first.
	CauseWindowFull  Cause = "window-full" // Its 5-hour window is used up.
	CauseSignedOut   Cause = "signed-out"
	CausePaused      Cause = "paused"
	CauseSetAside    Cause = "set-aside" // Another account is pinned.
	CauseUnread      Cause = "unread"
	CausePaidOn      Cause = "paid-on"
	CausePaidUnknown Cause = "paid-unknown"
	CauseCooling     Cause = "cooling"
	// CauseSooner: nothing stopped it. The account that took over resets first.
	CauseSooner Cause = "sooner"
	// CauseBanked: the same, by a banked reset that Conduit uses on it first.
	CauseBanked Cause = "banked"
)

// CreditModels says which models of an account may spend its credits.
type CreditModels struct {
	// Known is false when the list of models could not be read, or a manual rule keeps the
	// account out whatever its models may do.
	Known bool
	Every bool
	Names []string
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
func changesBetween(before, after []AccountStatus, led, leads map[Provider]string, rules []Override, now time.Time) []Change {
	old := make(map[string]AccountStatus, len(before))
	had := map[Provider]bool{}
	for _, a := range before {
		old[a.Name] = a
		had[a.Provider] = true
	}
	byName := make(map[string]AccountStatus, len(after))
	present := map[Provider]bool{}
	titles := PoolSnapshot{Accounts: after}.Titles()
	var out []Change
	for _, a := range after {
		byName[a.Name] = a
		present[a.Provider] = true
		was, known := old[a.Name]
		if !known || was.State == a.State {
			continue
		}
		change := Change{Provider: a.Provider, Account: titles[a.Name]}
		served := was.State == StateReady || was.State == StateSessionLimited
		switch {
		case a.State == StateSignedOut:
			change.Kind = ChangeSignedOut
		case a.State == StateExhausted && served:
			change.Kind = ChangeUsedUp
			change.Resets, change.Period = allowanceReset(a)
		case a.State == StateCredits && served:
			change.Kind = ChangeCredits
			change.Resets, change.Period = allowanceReset(a)
			change.Spend = creditModels(a)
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
			change.Kind = ChangeStopped
			if a, ok := byName[from]; ok {
				change.From = titles[from]
				change.Cause, change.Until = causeOf(a, now)
			}
		case from == "":
			change.Kind, change.Account = ChangeRunning, titles[to]
		case pinned[provider]:
			continue
		default:
			change.Kind, change.Account = ChangeLeader, titles[to]
			if a, ok := byName[from]; ok {
				change.From = titles[from]
				change.Cause, change.Until = steppedBack(a, byName[to], now)
			}
		}
		moves = append(moves, change)
	}
	// What happened to a whole provider matters more than one account more or less.
	return append(out[:min(len(out), maxChanges-len(moves))], moves...)
}

// causeOf finds what keeps an account from serving, and when that ends. An account that can
// serve, or that is kept out by something Conduit cannot name, has no cause.
func causeOf(a AccountStatus, now time.Time) (Cause, string) {
	if a.State == StateSignedOut || a.LoginRejected {
		return CauseSignedOut, ""
	}
	if a.Manual != nil && a.Manual.Kind == "paused" {
		return CausePaused, a.Manual.Until
	}
	if a.Manual != nil && a.Manual.Kind == "sidelined" {
		return CauseSetAside, a.Manual.Until
	}
	if a.State == StateUnknown || a.Usage == nil || a.Stale {
		return CauseUnread, ""
	}
	for _, cd := range a.Cooldowns {
		if cd.Scope == "credential" && cd.RetryAt > now.UnixMilli() {
			return CauseCooling, isoTime(&cd.RetryAt)
		}
	}
	switch a.State {
	case StateExhausted, StateCredits:
		resets, _ := allowanceReset(a)
		return CauseUsedUp, resets
	case StateSessionLimited:
		return CauseWindowFull, isoTime(sharedWindow(a.Usage, "session").ResetsAt)
	}
	// Only the guard against paid extra usage keeps every model from an account that has a
	// known catalog, a good reading and something left.
	if a.Provider == ProviderClaude && a.ModelsError == "" && len(a.Models) > 0 && slices.Contains(a.ExcludedModels, "*") {
		switch paid := a.Usage.ExtraUsageEnabled; {
		case paid == nil:
			return CausePaidUnknown, ""
		case *paid:
			return CausePaidOn, ""
		}
	}
	return "", ""
}

// steppedBack says why a new account took over from one that led.
func steppedBack(from, to AccountStatus, now time.Time) (Cause, string) {
	if from.State == StateCredits && to.State == StateCredits {
		return "", "" // Both are used up, so that is not what moved the requests.
	}
	if cause, until := causeOf(from, now); cause != "" {
		return cause, until
	}
	if from.State != StateReady || to.State != StateReady || from.Priority >= to.Priority || slices.Contains(from.ExcludedModels, "*") {
		return "", ""
	}
	was, is := AccountInput{Usage: from.Usage}, AccountInput{Usage: to.Usage}
	if isSessionNearlyFull(was) != isSessionNearlyFull(is) {
		if isSessionNearlyFull(is) {
			return "", ""
		}
		return CauseNearlyFull, isoTime(sessionWindow(was).ResetsAt)
	}
	last, _ := lostAtMs(was, from.ResetPlan)
	if first, banked := lostAtMs(is, to.ResetPlan); first < last {
		if banked {
			return CauseBanked, isoTime(&first)
		}
		return CauseSooner, isoTime(&first)
	}
	return "", ""
}

// allowanceReset finds when an account that has used up its allowance gets it back, and what
// that allowance is called. Both are empty where the reading does not say.
func allowanceReset(a AccountStatus) (resets, period string) {
	u := a.Usage
	switch {
	case u == nil:
		return "", ""
	case u.Provider == ProviderXAI:
		if len(u.Windows) != 1 {
			return "", ""
		}
		periods := map[string]string{"weekly": "week", "monthly": "month"}
		return isoTime(u.Windows[0].ResetsAt), periods[u.Windows[0].Kind]
	case u.Provider == ProviderAntigravity:
		return isoTime(firstGeminiReset(u)), ""
	case isFull(u.Weekly):
		return isoTime(u.Weekly.ResetsAt), "week"
	}
	return "", "" // Codex can refuse an account without saying which limit it reached.
}

// firstGeminiReset is when the first model of a used up Google account can run again: once
// its own limit and every shared window over it have reset.
func firstGeminiReset(u *Usage) *int64 {
	first := neverReset
	for _, model := range u.Scoped {
		last := int64(0)
		wait := func(used float64, reset *int64) {
			if used < FullPercent {
				return
			}
			if reset == nil {
				last = neverReset
				return
			}
			last = max(last, *reset)
		}
		wait(model.UsedPercent, model.ResetsAt)
		for _, w := range u.Windows {
			if w.Kind != "model" && matchesGeminiBucket(w.ID, model.Model) {
				wait(w.UsedPercent, w.ResetsAt)
			}
		}
		if last > 0 {
			first = min(first, last)
		}
	}
	if first == neverReset {
		return nil
	}
	return &first
}

func creditModels(a AccountStatus) CreditModels {
	if len(a.Models) == 0 || a.ModelsError != "" || a.Manual != nil && a.Manual.Kind != "pinned" {
		return CreditModels{}
	}
	may := CreditModels{Known: true, Every: len(a.ExcludedModels) == 0}
	if may.Every || slices.Contains(a.ExcludedModels, "*") {
		return may
	}
	for _, model := range a.Models {
		if !slices.Contains(a.ExcludedModels, model) {
			may.Names = append(may.Names, model)
		}
	}
	return may
}

func isoTime(ms *int64) string {
	if ms == nil {
		return ""
	}
	return time.UnixMilli(*ms).UTC().Format(time.RFC3339)
}

// OnChanges registers a listener for what each check changed.
func (c *Controller) OnChanges(fn func([]Change)) {
	c.mu.Lock()
	c.poolChanged = fn
	c.mu.Unlock()
}
