package pool

import (
	"cmp"
	"slices"
	"time"
)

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
	// resetFinal are the last minutes before a reset expires. Any gain is worth having then.
	resetFinal = 10 * time.Minute
	// minEarlyGain is the share of a week that using one before that has to give back.
	minEarlyGain = 0.10
	// minAdvantage is how much more of a week than waiting it has to give to be used at once. A
	// busier day than the last ones could make up for less.
	minAdvantage = 0.05
)

// BankedReset is one reset that an account can still use.
type BankedReset struct {
	ID string `json:"id"`
	// ExpiresAt is RFC 3339, and empty for a reset that does not expire.
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// over reports whether a reset has expired.
func (r BankedReset) over(now time.Time) bool {
	at, ends := providerTime(r.ExpiresAt)
	return ends && !at.After(now)
}

func (r BankedReset) same(other BankedReset) bool { return r.ID == other.ID }

// ResetPlan is what Conduit does with the reset of an account that expires first.
type ResetPlan struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expiresAt"`
	// At is when Conduit uses it by itself at the latest, RFC 3339. It is now or earlier for one
	// that is due.
	At string `json:"at"`
	// Why is ResetExpiring for one that is about to be lost, or ResetUsedUp when waiting would
	// give back less.
	Why string `json:"why"`
	// Doubt is why it would be left alone if nothing changed until then.
	Doubt string `json:"doubt,omitempty"`

	last time.Time // At, if it were not for the used up week.
}

const (
	ResetExpiring = "expiring"
	ResetUsedUp   = "used-up"

	// DoubtNothingUsed: everything it could refill is still full.
	DoubtNothingUsed = "nothing-used"
	// DoubtLasts: at this week's pace the allowance outlasts the week, and using the reset
	// would only move the next refill back.
	DoubtLasts = "lasts"
	// DoubtSettling: another one was used within the hour, or may have been, and OpenAI's
	// figures may not show that yet.
	DoubtSettling = "settling"
)

// resetWindow is the allowance that a reset is judged by.
type resetWindow struct {
	kind     string  // "weekly", "monthly" or "session"
	used     float64 // percent
	resetsAt time.Time
	period   time.Duration
	full     time.Time // Since when nothing is left that Conduit may use.
}

// judgedBy finds that allowance: the week, or the month on the smallest plan. The 5-hour window
// counts only for an account that has no other. It is spent along with the week, and what it
// lacks is never worth a week's date.
func judgedBy(u *Usage) (resetWindow, bool) {
	if u == nil {
		return resetWindow{}, false
	}
	if w, known := allowance("weekly", u.Weekly); known {
		return w, true
	}
	return allowance("session", u.Session)
}

// allowance describes one window of a reading, and says whether the account has it.
func allowance(kind string, from *UsageWindow) (resetWindow, bool) {
	if from == nil {
		return resetWindow{}, false
	}
	w := resetWindow{kind: kind, used: from.UsedPercent, period: 7 * 24 * time.Hour}
	if kind == "session" {
		w.period = 5 * time.Hour
	}
	if from.PeriodSeconds > 0 {
		w.period = time.Duration(from.PeriodSeconds) * time.Second
	}
	if kind == "weekly" && w.period > 14*24*time.Hour {
		w.kind = "monthly"
	}
	if from.ResetsAt != nil {
		w.resetsAt = time.UnixMilli(*from.ResetsAt)
	}
	if from.FullSince > 0 {
		w.full = time.UnixMilli(from.FullSince)
	}
	return w, true
}

// countStop returns a reading that says whether its week counts as used up. With nothing left it
// does. An account with credits also does from where Conduit stops it, see creditRisk, unless
// every model of it may spend them, or a pin says so.
func countStop(u *Usage, models []string, spends bool, settings PolicySettings) *Usage {
	if u == nil || u.Provider != ProviderCodex || u.Weekly == nil || u.Weekly.StopSince == 0 {
		return u
	}
	var since int64
	// While the models cannot be listed, nobody knows whether all of them may go on.
	unsure := len(models) == 0 && len(settings.CodexCreditModels) > 0
	if u.Weekly.UsedPercent >= FullPercent || drawsCredits(u) && !spends && !unsure && len(CreditExclusions(models, settings.CodexCreditModels)) > 0 {
		since = u.Weekly.StopSince
	}
	if u.Weekly.FullSince == since {
		return u
	}
	counted, week := *u, *u.Weekly
	week.FullSince, counted.Weekly = since, &week
	return &counted
}

// counted is the same for a reading of this account under some settings.
func (a AccountStatus) counted(u *Usage, settings PolicySettings) *Usage {
	return countStop(u, catalogOf(a.Models, a.ModelsError), a.Manual != nil && a.Manual.Kind == "pinned" && a.Manual.AllowCredits, settings)
}

// refillable reports whether a reset would refill anything at all.
func refillable(u *Usage) bool {
	return u != nil && (u.Weekly != nil && u.Weekly.UsedPercent > 0 || u.Session != nil && u.Session.UsedPercent > 0)
}

// gain is what using a reset now gives back, as a share of the allowance: what is used, less
// the share of its time that has to be waited for again. Spent faster than its time passes, it
// would run out before its own date. Slower, and the refill that comes anyway is worth more.
func (w resetWindow) gain(now time.Time) float64 {
	return w.used/FullPercent - w.passed(now)
}

// spent reports whether the account is used up. One with credits is a little before the end.
func (w resetWindow) spent() bool { return w.used >= FullPercent || !w.full.IsZero() }

// passed is the share of its time that is over.
func (w resetWindow) passed(at time.Time) float64 {
	if w.resetsAt.IsZero() {
		return 0
	}
	return min(max(1-float64(w.resetsAt.Sub(at))/float64(w.period), 0), 1)
}

// gainBy is what using one now or later gives back, if the account goes on being used as fast
// as since its week began.
func (w resetWindow) gainBy(at, now time.Time) float64 {
	used, passed, then := w.used/FullPercent, w.passed(now), w.passed(at)
	if then > passed {
		used = min(used*then/max(passed, 1e-9), 1)
	}
	return used - then
}

// worthNow says whether a used up allowance is refilled at once. It adds up what all the resets
// give back if one goes now, and if they wait for the week to begin by itself, for an account
// that goes on being used as fast as this week. Each goes when the account has run out again, or
// at its last moment if that comes first.
func worthNow(w resetWindow, lasts []time.Time, now time.Time) bool {
	if !w.spent() || !w.resetsAt.After(now) || len(lasts) == 0 {
		return false
	}
	if !w.resetsAt.Before(lasts[0]) {
		return true // The account would only sit idle until then.
	}
	full := w.full
	if full.IsZero() || full.After(now) {
		full = now
	}
	took := full.Sub(w.resetsAt.Add(-w.period)) // How long this allowance lasted.
	if took <= 0 {
		return false
	}
	giveBack := func(full time.Time, lasts []time.Time) (weeks float64) {
		for _, last := range lasts {
			if used := min(took, last.Sub(full)); used > 0 {
				weeks += float64(used)/float64(took) - float64(used)/float64(w.period)
				full = full.Add(used)
			}
		}
		return weeks
	}
	// What waiting gives stays the same from check to check, and what using one now gives only
	// shrinks. So a reset that is kept once is kept, until the week begins again.
	return w.gain(now)+giveBack(now, lasts[1:])-giveBack(w.resetsAt, lasts) >= minAdvantage
}

// expiring lists the resets that can be lost, the first in front.
func expiring(info *ResetCreditsInfo, now time.Time) (resets []BankedReset, ends []time.Time) {
	if info == nil || info.Error != "" {
		return nil, nil
	}
	for _, r := range info.Resets {
		if at, ok := providerTime(r.ExpiresAt); ok && at.After(now) {
			resets, ends = append(resets, r), append(ends, at)
		}
	}
	slices.SortStableFunc(resets, func(a, b BankedReset) int {
		x, _ := providerTime(a.ExpiresAt)
		y, _ := providerTime(b.ExpiresAt)
		return cmp.Compare(x.UnixNano(), y.UnixNano())
	})
	slices.SortFunc(ends, time.Time.Compare)
	return resets, ends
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
	resets, ends := expiring(info, now)
	if len(resets) == 0 {
		return nil
	}
	lead := resetLead(settings)
	w, known := judgedBy(u)
	// Until when each of them can wait: for its time, and once that has come for its last minutes.
	// Its time also passes unused when the week is about to begin again by itself just then.
	// An account that would sit idle for longer than that is another matter.
	lasts := make([]time.Time, len(ends))
	for i, end := range ends {
		lasts[i] = end.Add(-lead)
		if !lasts[i].After(now) || !w.resetsAt.Before(lasts[i]) && 1-w.passed(now) < minEarlyGain {
			lasts[i] = end.Add(-min(lead, resetFinal))
		}
	}
	plan := &ResetPlan{ID: resets[0].ID, ExpiresAt: resets[0].ExpiresAt, Why: ResetExpiring}
	if !known || w.used <= 0 {
		plan.Doubt = DoubtNothingUsed
	} else if w.gain(now) <= 0 {
		plan.Doubt = DoubtLasts
	}
	// Hours before the end the account goes on being used, so only a real gain will do. What there
	// is in the last minutes is all there will ever be.
	at, final := later(ends[0].Add(-lead), now), later(ends[0].Add(-min(lead, resetFinal)), now)
	switch ahead := at.After(now); {
	case ahead && (plan.Doubt != "" || !w.resetsAt.After(at)): // By then all of this can be different.
	case w.gainBy(at, now) < minEarlyGain:
		at = final
	}
	plan.last = at
	if worthNow(w, lasts, now) {
		at, plan.Why, plan.Doubt = now, ResetUsedUp, ""
	}
	plan.At = at.UTC().Format(time.RFC3339)
	return plan
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// atItsTime is the plan for an account that is out of the line for now. Nobody waits for its
// allowance, so a used up week is no reason to use its reset before its time.
func (p *ResetPlan) atItsTime() *ResetPlan {
	if p == nil || p.Why != ResetUsedUp {
		return p
	}
	kept := *p
	kept.Why, kept.At = ResetExpiring, p.last.UTC().Format(time.RFC3339)
	return &kept
}

// ResetPlanWith is the plan for an account under settings that are not saved yet.
func (a AccountStatus) ResetPlanWith(settings PolicySettings, now time.Time) *ResetPlan {
	plan := PlanReset(a.counted(a.Usage, settings), a.ResetCredits, settings, now)
	if a.Manual.parked() {
		return plan.atItsTime()
	}
	return plan
}

// settling is the plan while another reset may not show yet.
func (p *ResetPlan) settling() *ResetPlan {
	held := *p
	held.Doubt = DoubtSettling
	return &held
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
// when Conduit uses a banked reset, which refills it whatever is left. A reset that would be
// left to expire refills nothing, so it does not count.
func lostAtMs(a AccountInput, plan *ResetPlan) (at int64, banked bool) {
	at = primaryResetMs(a)
	if plan == nil || plan.Why != ResetExpiring || plan.Doubt != "" {
		return at, false
	}
	if used, err := time.Parse(time.RFC3339, plan.At); err == nil && used.UnixMilli() < at {
		return used.UnixMilli(), true
	}
	return at, false
}
