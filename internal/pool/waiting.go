package pool

import (
	"context"
	"errors"
	"strings"
	"time"
)

// When usage is read: on schedule, sooner where the schedule would leave an account out for
// no reason, and at once when a request has nothing else to go on.

const (
	checkSpacing  = 30 * time.Second // between two tries after one that did not help
	maxShortPause = 5 * time.Minute  // for failures that the provider did not cause
	resetGrace    = 2 * time.Second  // from a reset until the provider is asked about it
	readingWait   = 5 * time.Second  // how long a request waits, as at startup
	// Timers stand still while the computer sleeps, so look at the clock this often.
	clockTick = 20 * time.Second
)

var errOldWindow = errors.New("usage window has already reset")

type checkKind int

const (
	checkScheduled checkKind = iota // reads everything older than a minute
	checkFresh                      // reads everything
	checkManual                     // as checkFresh, and lifts the pauses Conduit chose itself
	checkOverdue                    // reads only what cannot wait for the schedule
	checkResets                     // reads only the accounts whose banked resets need it, see runResets
)

// pausedFor reports whether a failed check still keeps this one from reading the account.
func (rt *accountRuntimeState) pausedFor(kind checkKind, now time.Time) bool {
	if rt.PausedUntil == nil || !rt.PausedUntil.After(now) {
		return false
	}
	// A rejected sign-in has a recheck with a limit of its own, see RecheckAccount.
	if kind == checkManual && !rt.LoginRejected {
		return rt.RetryAt != nil && rt.RetryAt.After(now)
	}
	return true
}

// followClockLocked keeps pauses as long as they were meant to be when the clock is set back.
// Otherwise a pause of a minute lasts for as long as the clock had been ahead.
func (c *Controller) followClockLocked(now time.Time) {
	for _, rt := range c.runtime {
		if rt.PausedUntil != nil {
			back := time.Duration(0)
			if rt.PausedAt != nil {
				back = rt.PausedAt.Sub(now)
			} else {
				back = rt.PausedUntil.Sub(now) - maxBackoff // saved by an older version
			}
			if back > 0 {
				for _, at := range []**time.Time{&rt.PausedAt, &rt.PausedUntil, &rt.RetryAt} {
					if *at != nil {
						moved := (*at).Add(-back)
						*at = &moved
					}
				}
			}
		}
		if rt.LastRecheckAt != nil && rt.LastRecheckAt.After(now) {
			rt.LastRecheckAt = &now
		}
	}
	for _, at := range []*time.Time{&c.passFailedAt, &c.lastRefreshReq} {
		if at.After(now) {
			*at = now
		}
	}
}

// reusable reports whether the last reading is good enough for this check.
func (rt *accountRuntimeState) reusable(kind checkKind, wanted bool, now time.Time) bool {
	if !freshReading(rt.LastUsageAt, now) || expiredUsage(rt.LastUsage, now.UnixMilli()) || rt.resetSince(now) != nil {
		return false
	}
	age := now.Sub(*rt.LastUsageAt)
	switch kind {
	case checkScheduled:
		return age < ReuseSampleMaxAge
	case checkOverdue, checkResets:
		return !(wanted && age >= checkSpacing) && !(nearCredits(rt.LastUsage) && age >= CreditWatchMaxAge)
	}
	return false
}

// resetSince is the first window that has ended after the last reading. One that had ended
// before it does not count: the provider was asked, and has not caught up yet.
func (rt *accountRuntimeState) resetSince(now time.Time) *int64 {
	if rt.LastUsageAt == nil {
		return nil
	}
	if reset := nextReset(rt.LastUsage, rt.LastUsageAt.UnixMilli()); resetPassed(reset, now.UnixMilli()) {
		return reset
	}
	return nil
}

// dueAt is when the account has to be read again whatever the schedule says, or zero.
func (rt *accountRuntimeState) dueAt() time.Time {
	var due time.Time
	switch {
	case rt.LastError != "":
		if rt.OldWindow && rt.PausedUntil != nil {
			due = *rt.PausedUntil
		}
	case rt.LastUsage != nil && rt.LastUsageAt != nil:
		if reset := nextReset(rt.LastUsage, rt.LastUsageAt.UnixMilli()); reset != nil {
			due = time.UnixMilli(*reset).Add(resetGrace)
		}
		if watch := rt.LastUsageAt.Add(CreditWatchMaxAge); nearCredits(rt.LastUsage) && (due.IsZero() || watch.Before(due)) {
			due = watch
		}
	}
	return due
}

// nextCheckLocked is when to read usage again: next at the latest.
func (c *Controller) nextCheckLocked(next time.Time) time.Time {
	sooner := func(at time.Time) {
		if at.Before(next) {
			next = at
		}
	}
	// A manual rule that ends before the next check is lifted when it ends, not later.
	for _, o := range c.overrides {
		if until, err := time.Parse(time.RFC3339, o.Until); err == nil {
			sooner(until.Add(time.Second))
		}
	}
	for i := range c.snapshot.Accounts {
		if rt := c.runtime[c.snapshot.Accounts[i].Name]; rt != nil {
			if due := rt.dueAt(); !due.IsZero() {
				// While the accounts cannot even be listed, a due check stays due.
				if retry := c.passFailedAt.Add(checkSpacing); !c.passFailedAt.IsZero() && due.Before(retry) {
					due = retry
				}
				sooner(due)
			}
		}
	}
	return next
}

// awaitNextCheck sleeps until usage has to be read again and says what for. scheduled is
// when the next complete check runs. Checks in between leave it alone, or a pool where some
// window is always ending would never read the other accounts.
func (c *Controller) awaitNextCheck(ctx context.Context, scheduled *time.Time) checkKind {
	for {
		c.mu.Lock()
		now := c.nowFn()
		c.followClockLocked(now)
		interval := max(time.Duration(c.settings.IntervalSeconds)*time.Second, 30*time.Second)
		// Also after the clock was set back, or the next check could be days away.
		if scheduled.IsZero() || scheduled.Sub(now) > interval {
			*scheduled = now.Add(interval)
		}
		due := c.nextCheckLocked(*scheduled)
		c.snapshot.Health.NextScheduledAt = due.UTC().Format(time.RFC3339)
		c.mu.Unlock()

		timer := time.NewTimer(min(max(due.Sub(now), time.Second), c.wallCheck))
		select {
		case <-ctx.Done():
			timer.Stop()
			return checkScheduled
		case <-c.wakeCh:
			timer.Stop()
			c.mu.Lock()
			manual := c.forceRefresh
			c.forceRefresh = false
			c.mu.Unlock()
			if manual {
				return checkManual
			}
			return checkScheduled
		case <-c.wantCh:
			timer.Stop()
			c.mu.Lock()
			wanted := c.wanted != nil
			c.mu.Unlock()
			if wanted {
				return checkOverdue
			}
		case <-timer.C:
			now = c.nowFn()
			if !now.Before(*scheduled) {
				return checkScheduled
			}
			if !now.Before(due) {
				return checkOverdue
			}
		}
	}
}

// OnRenew registers what replaces an access token that ran out while nobody used it, such as
// overnight. Read with the old one, usage would come back as a rejected sign-in. An error
// means that nobody knows yet whether the sign-in still counts.
func (c *Controller) OnRenew(fn func(ctx context.Context, authIndex string) error) {
	c.mu.Lock()
	c.renew = fn
	c.mu.Unlock()
}

func (c *Controller) readUsage(ctx context.Context, cred Credential) (*Usage, error) {
	c.mu.Lock()
	renew := c.renew
	c.mu.Unlock()
	if renew != nil && renew(ctx, cred.AuthIndex) != nil {
		return nil, &UnavailableError{detail: "the sign-in ran out and could not be renewed yet", Unrenewed: true}
	}
	return c.mgmt.Usage(ctx, cred)
}

// Route is what a request asks of the pool.
type Route struct {
	Model    string
	Provider string // empty for any
	Account  string // the only account that will do, or empty
	Preserve bool   // it may not spend credits
}

// awaiting names the accounts that could take the request if their usage had been read. It
// is empty as soon as one can take it now, or when something else keeps every one out.
func (idx *availabilityIndex) awaiting(r Route, now time.Time) []string {
	if idx == nil {
		return nil
	}
	nowMs := now.UnixMilli()
	var names []string
	for i := range idx.accounts {
		p := &idx.accounts[i]
		a := &p.acct
		if r.Provider != "" && r.Provider != string(a.Provider) || r.Account != "" && r.Account != a.Name ||
			a.Provider == ProviderAntigravity && !geminiModel(r.Model) {
			continue
		}
		// Claude logins can serve models that no check has listed, see DispatchRegisteredClaude.
		supported := p.supportsModel(r.Model) || a.Provider == ProviderClaude && len(a.Models) > 0 && strings.HasPrefix(r.Model, "claude-")
		if !supported || a.ModelsError != "" || a.ApplyError != "" || a.ProxyUnavailable || a.Manual != nil && a.Manual.Kind != "pinned" {
			continue
		}
		d := evaluateAccount(p, r.Model, nowMs, nil, true)
		if d.Eligible && !(r.Preserve && (d.CreditOnly || d.creditRisk)) {
			return nil
		}
		unread := d.ReasonCode == "usage-reading-stale" || d.ReasonCode == "usage-read-failed"
		// A stop that applies only because the last check failed ends with the next one. The
		// guard against Claude's paid extra usage is not one of those.
		if unread || d.creditRisk && (a.CheckError != "" || p.watchLapsed(nowMs)) && (d.Eligible || a.Provider == ProviderCodex) {
			names = append(names, a.Name)
		}
	}
	return names
}

// AwaitsReading reports whether a usage reading is all that this request is missing, and how
// long it takes at least until the provider can be asked for one.
func (c *Controller) AwaitsReading(r Route, now time.Time) (retry time.Duration, waiting bool) {
	if c == nil || c.initialCheck == nil {
		return 0, false
	}
	names := c.indexAt(now).awaiting(r, now)
	if len(names) == 0 {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return max(c.readableAtLocked(names, now).Sub(now), time.Second), true
}

// WaitForReading holds a request that only needs a usage reading until there is one, for a
// few seconds at most. Any number of requests share one check. When waiting is still true,
// retry says when it is worth asking again.
func (c *Controller) WaitForReading(ctx context.Context, r Route) (retry time.Duration, waiting bool) {
	if c == nil || c.initialCheck == nil {
		return 0, false
	}
	var deadline time.Time
	var over <-chan time.Time
	for {
		now := c.nowFn()
		names := c.indexAt(now).awaiting(r, now)
		if len(names) == 0 || ctx.Err() != nil {
			return 0, false
		}
		if over == nil {
			timer := time.NewTimer(readingWait)
			defer timer.Stop()
			over, deadline = timer.C, now.Add(readingWait)
		}
		done, at := c.wantReading(names, now)
		var soon <-chan time.Time
		if done == nil {
			if !at.Before(deadline) {
				return max(at.Sub(now), time.Second), true
			}
			timer := time.NewTimer(at.Sub(now))
			defer timer.Stop()
			soon = timer.C
		}
		select {
		case <-done:
		case <-soon:
		case <-ctx.Done():
			return 0, false
		case <-over:
			return readingWait, true
		}
	}
}

// wantReading joins the check that is running, or asks the collector for one. It returns no
// channel while it is too early to ask the provider again, and when that ends.
func (c *Controller) wantReading(names []string, now time.Time) (done <-chan struct{}, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.passDone != nil {
		return c.passDone, now
	}
	if at = c.readableAtLocked(names, now); at.After(now) {
		return nil, at
	}
	if c.wanted == nil {
		c.wanted, c.wantedFor = make(chan struct{}), make(map[string]bool, len(names))
	}
	for _, name := range names {
		c.wantedFor[name] = true
	}
	select {
	case c.wantCh <- struct{}{}:
	default:
	}
	return c.wanted, now
}

// readableAtLocked is the first moment at which one of these accounts may be read again.
func (c *Controller) readableAtLocked(names []string, now time.Time) time.Time {
	c.followClockLocked(now)
	var first time.Time
	for _, name := range names {
		at := now
		if rt := c.runtime[name]; rt != nil {
			switch reset := rt.resetSince(now); {
			case rt.pausedFor(checkOverdue, now):
				at = *rt.PausedUntil
			case rt.LastError != "":
			case reset != nil:
				at = time.UnixMilli(*reset).Add(resetGrace)
			case freshReading(rt.LastUsageAt, now):
				// The provider was asked, and its answer is what will not do.
				at = rt.LastUsageAt.Add(checkSpacing)
			}
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	if retry := c.passFailedAt.Add(checkSpacing); !c.passFailedAt.IsZero() && retry.After(first) {
		return retry
	}
	return first
}
