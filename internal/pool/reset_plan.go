package pool

import "time"

// Banked resets. OpenAI gives Codex accounts resets that their owner uses at a moment of their
// choosing, until they expire. This file decides when Conduit uses one by itself. It is pure:
// it never talks to a provider, and everything it needs is in the last reading.
//
// A reset refills what is used and begins a new week at that moment, so the refill that was due
// anyway moves back as well. With most of the week over and little of it spent, using one gives
// back less than it takes away.

const (
	// DefaultResetLeadMinutes is how long before its expiry a banked reset is used.
	DefaultResetLeadMinutes = 5
	// MaxResetLeadMinutes is two days, the time in which OpenAI takes a reset for any use at
	// all. Before that, more than a fifth of an allowance has to be gone.
	MaxResetLeadMinutes = 48 * 60
	// minEarlyGain keeps a reset for later when using it now would give back next to nothing.
	minEarlyGain = 0.10
)

// BankedReset is one reset that an account can still use.
type BankedReset struct {
	ID string `json:"id"`
	// ExpiresAt is RFC 3339, and empty for a reset that does not expire.
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// ResetPlan is what Conduit does with the reset of an account that expires first.
type ResetPlan struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expiresAt"`
	// At is when Conduit uses it by itself, RFC 3339. It is now or earlier for one that is due.
	At string `json:"at"`
	// Why is ResetExpiring for the last moment, or ResetUsedUp when waiting would give back less.
	Why string `json:"why"`
	// Doubt is why it would be left to expire if nothing changed until then.
	Doubt string `json:"doubt,omitempty"`

	last time.Time
}

const (
	ResetExpiring = "expiring"
	ResetUsedUp   = "used-up"

	// DoubtNothingUsed: everything it could refill is still full.
	DoubtNothingUsed = "nothing-used"
	// DoubtLasts: at this week's pace the allowance outlasts the week, and using the reset
	// would only move the next refill back.
	DoubtLasts = "lasts"
)

// resetWindow is one allowance a reset refills.
type resetWindow struct {
	kind     string  // "weekly" or "session"
	used     float64 // percent
	resetsAt time.Time
	period   time.Duration
}

// restoredWindows lists what a reset would refill, the longest first. A window that is still
// full is neither refilled nor begun again, so it is left out.
func restoredWindows(u *Usage) []resetWindow {
	if u == nil {
		return nil
	}
	var out []resetWindow
	add := func(kind string, w *UsageWindow, usual time.Duration) {
		if w == nil || w.UsedPercent <= 0 {
			return
		}
		r := resetWindow{kind: kind, used: w.UsedPercent, period: usual}
		if w.PeriodSeconds > 0 { // A month, on the smallest plan.
			r.period = time.Duration(w.PeriodSeconds) * time.Second
		}
		if w.ResetsAt != nil {
			r.resetsAt = time.UnixMilli(*w.ResetsAt)
		}
		out = append(out, r)
	}
	add("weekly", u.Weekly, 7*24*time.Hour)
	add("session", u.Session, 5*time.Hour)
	return out
}

// worthUsing says whether using a reset now gives back more than it takes away, and the reason
// if not.
func worthUsing(windows []resetWindow, now time.Time) (bool, string) {
	if len(windows) == 0 {
		return false, DoubtNothingUsed
	}
	if w := windows[0]; w.used < FullPercent && !w.resetsAt.IsZero() {
		// Spent faster than the week passes, it would run out before its own date. Slower, and
		// the refill that is coming anyway is worth more than what is gone.
		passed := 1 - float64(w.resetsAt.Sub(now))/float64(w.period)
		if w.used/FullPercent <= passed {
			return false, DoubtLasts
		}
	}
	return true, ""
}

// worthNow says whether a used up window should be refilled at once instead of at the last
// moment. It compares what each would give back, in weeks of allowance, if the account went on
// being used as fast as this week.
func worthNow(w resetWindow, now, last time.Time) bool {
	if w.used < FullPercent || !w.resetsAt.After(now) {
		return false
	}
	if !w.resetsAt.Before(last) {
		return true // The account would only sit idle until then.
	}
	week := w.period.Hours()
	left := w.resetsAt.Sub(now).Hours()
	took := week - left // How long this week's allowance lasted.
	if took <= 0 {
		return false
	}
	// The next week begins by itself before the last moment. Until then the account is used
	// for this long, or runs out again first.
	into := min(took, last.Sub(w.resetsAt).Hours())
	// What a reset refills, less the part of the week that has to be waited for again.
	gain, later := left/week, into/took-into/week
	return gain >= minEarlyGain && gain > later
}

// firstToExpire is the reset that is lost first. One without an end cannot be lost.
func firstToExpire(info *ResetCreditsInfo, now time.Time) (BankedReset, time.Time, bool) {
	var first BankedReset
	var soonest time.Time
	if info == nil || info.Error != "" {
		return first, soonest, false
	}
	for _, r := range info.Resets {
		at, ok := providerTime(r.ExpiresAt)
		if ok && at.After(now) && (soonest.IsZero() || at.Before(soonest)) {
			first, soonest = r, at
		}
	}
	return first, soonest, !soonest.IsZero()
}

func resetLead(settings PolicySettings) time.Duration {
	minutes := settings.BankedResetLeadMinutes
	if minutes < 1 {
		minutes = DefaultResetLeadMinutes
	}
	return time.Duration(min(minutes, MaxResetLeadMinutes)) * time.Minute
}

// PlanReset says when Conduit uses the next banked reset of an account by itself, or nil when
// it does not: automatic use is off, there is none that expires, or the balance is unknown.
func PlanReset(u *Usage, info *ResetCreditsInfo, settings PolicySettings, now time.Time) *ResetPlan {
	if !settings.UseBankedResets || settings.DryRun || u == nil {
		return nil
	}
	r, expires, ok := firstToExpire(info, now)
	if !ok {
		return nil
	}
	last := expires.Add(-resetLead(settings))
	at := last
	if at.Before(now) {
		at = now
	}
	plan := &ResetPlan{ID: r.ID, ExpiresAt: r.ExpiresAt, Why: ResetExpiring, last: at}
	windows := restoredWindows(u)
	if len(windows) > 0 && last.After(now) && worthNow(windows[0], now, last) {
		at, plan.Why = now, ResetUsedUp
	} else if worth, doubt := worthUsing(windows, now); !worth {
		plan.Doubt = doubt
	}
	plan.At = at.UTC().Format(time.RFC3339)
	return plan
}

// atTheEnd is the plan for an account that is out of the line for now. Nobody waits for its
// allowance, so its reset is kept until the last moment.
func (p *ResetPlan) atTheEnd() *ResetPlan {
	if p == nil || p.Why != ResetUsedUp {
		return p
	}
	kept := *p
	kept.Why, kept.At = ResetExpiring, p.last.UTC().Format(time.RFC3339)
	return &kept
}

// Due reports whether the plan is to use the reset now.
func (p *ResetPlan) Due(now time.Time) bool {
	if p == nil || p.Doubt != "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, p.At)
	return err == nil && !at.After(now)
}

// lostAtMs is when what an account has left is gone: when its allowance resets, or before that
// when Conduit uses a banked reset, which refills it whatever is left.
func lostAtMs(a AccountInput, plan *ResetPlan) (at int64, banked bool) {
	at = primaryResetMs(a)
	if plan == nil || plan.Why != ResetExpiring {
		return at, false
	}
	if used, err := time.Parse(time.RFC3339, plan.At); err == nil && used.UnixMilli() < at {
		return used.UnixMilli(), true
	}
	return at, false
}
