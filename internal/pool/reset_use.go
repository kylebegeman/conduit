package pool

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Using a banked reset, by hand or by itself. It cannot be undone, so both ways read the
// account again first, name the reset they mean, and ask for the balance when a reply is lost.

// ResetUse is the last banked reset that Conduit used on an account.
type ResetUse struct {
	ID        string `json:"id"`
	At        string `json:"at"`
	Automatic bool   `json:"automatic,omitempty"`
	// Window is the allowance it was judged by, and Refilled how much of it came back, in percent.
	Window   string  `json:"window,omitempty"`
	Refilled float64 `json:"refilled,omitempty"`
}

// ResetEventKind says what became of a banked reset.
type ResetEventKind string

const (
	ResetWasUsed ResetEventKind = "used"
	ResetExpired ResetEventKind = "expired"
)

// ResetEvent is what a person would want to find in the activity log later.
type ResetEvent struct {
	Kind    ResetEventKind
	Account string // The name of its file.
	Use     ResetUse
	// Why Conduit used it by itself: ResetExpiring or ResetUsedUp.
	Why string
	// For one that expired: when, how many went with it, whether Conduit was to use it, and
	// what spoke against that.
	At        string
	Count     int
	Automatic bool
	Doubt     string
}

// ResetError says why a reset was not used.
type ResetError struct{ Code string }

const (
	ResetNone        = "none"         // There is none, or not the one that was asked for.
	ResetUnread      = "unread"       // The account could not be read, so nothing was tried.
	ResetNothingUsed = "nothing-used" // Everything it could refill is still full.
	ResetTooEarly    = "too-early"    // Something is used, and OpenAI wants more of it to be.
	ResetRefused     = "refused"
	ResetWaiting     = "wait" // OpenAI wants some time first.
	ResetSignedOut   = "sign-in"
	ResetUnconfirmed = "unconfirmed" // It may have been used. The balance could not be read.
	ResetSettling    = "settling"    // One was used a moment ago, and its effect does not show yet.
	ResetNotDue      = "not-due"
	ResetDryRun      = "dry-run"
)

func (e *ResetError) Error() string { return "banked reset not used: " + e.Code }

const (
	resetRetry    = time.Minute
	resetRetryMax = time.Hour
	// resetFinal are the last minutes before a reset expires, in which every one counts.
	resetFinal = 10 * time.Minute
	// refillWait is how long to look for the effect of a reset before another may be used.
	refillWait = time.Hour
	// refillSoon is how long to look for it more often than usual.
	refillSoon  = 5 * time.Minute
	refillCheck = 30 * time.Second
)

// refillWatch waits for a reading that shows what a reset did.
type refillWatch struct {
	at  time.Time
	use ResetUse
}

// sentReset is one whose reply got lost. It counts as used once the balance no longer has it.
type sentReset struct {
	reset BankedReset
	use   ResetUse
	why   string
}

// UseReset uses a banked reset of one account now: the named one, or else the first to expire.
func (c *Controller) UseReset(ctx context.Context, query, id string) (string, ResetUse, error) {
	return c.useReset(ctx, query, id, false)
}

func (c *Controller) useReset(ctx context.Context, query, id string, automatic bool) (string, ResetUse, error) {
	fail := func(code string) (string, ResetUse, error) { return "", ResetUse{}, &ResetError{Code: code} }
	// Nobody may archive or replace the account while its reset is being used.
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, cred, err := c.liveAccount(ctx, query)
	if err != nil {
		return "", ResetUse{}, err
	}
	if cred.Provider != ProviderCodex {
		return fail(ResetNone)
	}
	now := c.nowFn()
	c.mu.Lock()
	settings, embedded := c.settings, c.embedded
	rt := c.ensureRuntimeLocked(a.Name)
	known, lastUsage, lastUsageAt := rt.ResetCredits, rt.LastUsage, rt.LastUsageAt
	settling := rt.refill != nil && now.Sub(rt.refill.at) < refillSoon
	c.mu.Unlock()
	if settings.DryRun && (automatic || !embedded) {
		return fail(ResetDryRun)
	}
	if settling {
		return fail(ResetSettling)
	}

	u, usageErr := c.mgmt.Usage(ctx, cred)
	var login *LoginRejectedError
	if errors.As(usageErr, &login) {
		return fail(ResetSignedOut)
	}
	if usageErr != nil || expiredUsage(u, now.UnixMilli()) {
		// The last reading will do while Conduit would still route by it.
		if !freshReading(lastUsageAt, now) || expiredUsage(lastUsage, now.UnixMilli()) {
			return fail(ResetUnread)
		}
		u = lastUsage
	}
	info, err := c.mgmt.ResetCredits(ctx, cred, now)
	if err != nil {
		// Dates and names do not change. With the end in sight, what was read before will do.
		if !automatic || known == nil || known.Error != "" {
			return fail(ResetUnread)
		}
		info = known
	}
	r, ok := chooseReset(info, id, now)
	if !ok {
		return fail(ResetNone)
	}
	windows, why := restoredWindows(u), ""
	if automatic {
		plan := PlanReset(u, info, settings, now)
		if a.Manual != nil && a.Manual.Kind != "pinned" {
			plan = plan.atTheEnd()
		}
		if plan == nil || plan.ID != r.ID || !plan.Due(now) {
			return fail(ResetNotDue)
		}
		why = plan.Why
	}
	if len(windows) == 0 {
		return fail(ResetNothingUsed)
	}
	use := ResetUse{ID: r.ID, At: now.UTC().Format(time.RFC3339), Automatic: automatic, Window: windows[0].kind, Refilled: windows[0].used}

	// From here on it finishes, whoever stops waiting for it.
	ctx = context.WithoutCancel(ctx)
	answer := c.mgmt.redeemReset(ctx, cred, r)
	if answer == resetUnknown {
		time.Sleep(c.resetSettle)
		after, err := c.mgmt.ResetCredits(ctx, cred, c.nowFn())
		if err == nil && after.lacks(r, c.nowFn()) {
			answer = resetUsed
		} else {
			// A balance can lag behind. The next one settles it, or the same request again.
			c.mu.Lock()
			rt := c.ensureRuntimeLocked(a.Name)
			rt.sent, rt.reread = &sentReset{reset: r, use: use, why: why}, true
			c.mu.Unlock()
			c.lookAgain()
			if err != nil {
				return fail(ResetUnconfirmed)
			}
			return fail(ResetWaiting)
		}
	}
	switch answer {
	case resetUsed:
	case resetNothing:
		return fail(ResetTooEarly)
	case resetGone:
		c.mu.Lock()
		rt := c.ensureRuntimeLocked(a.Name)
		rt.ResetCredits, rt.reread = nil, true
		c.mu.Unlock()
		c.lookAgain()
		return fail(ResetNone)
	case resetWait:
		return fail(ResetWaiting)
	case resetSignIn:
		return fail(ResetSignedOut)
	default:
		return fail(ResetRefused)
	}
	if err := c.mgmt.ClearCooldown(ctx, cred); err != nil {
		c.log.Warn("the account's cooldown could not be cleared after its banked reset")
	}
	c.mu.Lock()
	// A check that began before this would publish the old reading.
	c.membershipRev++
	rt = c.ensureRuntimeLocked(a.Name)
	if usageErr == nil {
		rt.PausedUntil = nil
	}
	c.resetUsedLocked(a.Name, rt, use, now)
	c.resetNews = append(c.resetNews, ResetEvent{Kind: ResetWasUsed, Account: a.Name, Use: use, Why: why})
	c.recomputeLocked(now)
	c.persistRuntimeLocked()
	c.persistStateLocked()
	c.mu.Unlock()
	c.lookAgain()
	c.tellResets()
	return a.Name, use, nil
}

// lookAgain wakes the loop to read the accounts that ask for it, and no others.
func (c *Controller) lookAgain() {
	select {
	case c.resetCh <- struct{}{}:
	default:
	}
}

// tellResets passes on what happened to banked resets. It must not hold a lock.
func (c *Controller) tellResets() {
	c.mu.Lock()
	news, tell := c.resetNews, c.resetEvent
	if tell != nil {
		c.resetNews = nil
	}
	c.mu.Unlock()
	if tell != nil {
		for _, event := range news {
			tell(event)
		}
	}
}

// resetUsedLocked notes a use and what to look for next. The reading stays until a newer one
// replaces it, and the reset leaves the balance at once.
func (c *Controller) resetUsedLocked(name string, rt *accountRuntimeState, use ResetUse, now time.Time) {
	rt.LastReset, rt.ResetCredits, rt.sent = &use, nil, nil
	rt.reread, rt.freed = true, true
	rt.refill = &refillWatch{at: now, use: use}
	rt.resetTries, rt.resetAfter = 0, time.Time{}
	for i := range c.snapshot.Accounts {
		if a := &c.snapshot.Accounts[i]; a.Name == name {
			a.LastReset, a.ResetCredits, a.ResetPlan = &use, nil, nil
		}
	}
}

// chooseReset finds a reset by its ID, or the first to expire, or else one without an end.
func chooseReset(info *ResetCreditsInfo, id string, now time.Time) (BankedReset, bool) {
	if info == nil {
		return BankedReset{}, false
	}
	if id == "" {
		if r, _, ok := firstToExpire(info, now); ok {
			return r, true
		}
	}
	for _, r := range info.Resets {
		if !r.over(now) && (id == "" || r.ID == id) {
			return r, true
		}
	}
	return BankedReset{}, false
}

// lacks reports whether a balance proves that a reset was used: it is gone before its time.
func (info *ResetCreditsInfo) lacks(r BankedReset, now time.Time) bool {
	return !info.holds(r) && !r.over(now)
}

func (info *ResetCreditsInfo) holds(r BankedReset) bool {
	return slices.ContainsFunc(info.Resets, func(v BankedReset) bool { return v.ID == r.ID })
}

func (r BankedReset) over(now time.Time) bool {
	at, ends := providerTime(r.ExpiresAt)
	return ends && !at.After(now)
}

// shows reports whether a reading has less of a window used than before a reset.
func (use ResetUse) shows(u *Usage) bool {
	return !slices.ContainsFunc(restoredWindows(u), func(w resetWindow) bool { return w.kind == use.Window && w.used >= use.Refilled })
}

// dueResets lists the accounts whose reset is to be used now. In the last minutes that is every
// one that would expire, whatever the last check said: using a reset reads the account again by
// itself, and decides on that.
func (c *Controller) dueResets(now time.Time) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.settings.UseBankedResets || c.settings.DryRun || c.mgmt == nil {
		return nil
	}
	var due []string
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if rt == nil || rt.LoginRejected || rt.refill != nil || rt.resetAfter.After(now) {
			continue
		}
		_, expires, ok := firstToExpire(rt.ResetCredits, now)
		lastMinutes := ok && expires.Sub(now) <= min(resetFinal, resetLead(c.settings))
		if a.ResetPlan.Due(now) || lastMinutes {
			due = append(due, a.Name)
		}
	}
	return due
}

// useDueResets uses every reset whose time has come, and reports whether it used any.
func (c *Controller) useDueResets(ctx context.Context) (used bool) {
	for _, name := range c.dueResets(c.nowFn()) {
		if ctx.Err() != nil {
			return used
		}
		_, _, err := c.useReset(ctx, name, "", true)
		if err == nil {
			used = true
			continue
		}
		var why *ResetError
		if errors.As(err, &why) && why.Code != ResetNotDue {
			c.log.Warn("a banked reset could not be used", "why", why.Code)
		}
		c.mu.Lock()
		if rt := c.runtime[name]; rt != nil {
			now := c.nowFn()
			rt.resetTries++
			wait := min(expBackoff(resetRetry, rt.resetTries), resetRetryMax)
			if _, expires, ok := firstToExpire(rt.ResetCredits, now); ok {
				// Whatever went wrong before, the last minutes are not slept through.
				wait = max(resetRetry, min(wait, expires.Sub(now)-resetFinal))
			}
			rt.resetAfter = now.Add(wait)
		}
		c.mu.Unlock()
	}
	return used
}

// nextResetCheck is when a banked reset needs Conduit's attention before the next usage check:
// at its time, every minute from then on until it is used or gone, and shortly after one was
// used, to see what it did. It is zero when nothing is waiting.
func (c *Controller) nextResetCheck(now time.Time) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	var next time.Time
	soonest := func(at time.Time) {
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if rt == nil || rt.LoginRejected {
			continue
		}
		if rt.refill != nil {
			if now.Sub(rt.refill.at) < refillSoon {
				soonest(now.Add(refillCheck))
			}
			continue
		}
		if !c.settings.UseBankedResets || c.settings.DryRun {
			continue
		}
		_, expires, ok := firstToExpire(rt.ResetCredits, now)
		if !ok {
			continue
		}
		final := expires.Add(-min(resetFinal, resetLead(c.settings)))
		if last := expires.Add(-resetLead(c.settings)); last.After(now) {
			soonest(last)
		} else if final.After(now) {
			soonest(final)
		} else {
			soonest(now.Add(resetRetry))
		}
		if rt.resetAfter.After(now) {
			soonest(rt.resetAfter)
		}
	}
	return next
}

// lookForRefills asks for a new reading of the accounts that were just refilled, and reports
// whether any account needs one.
func (c *Controller) lookForRefills(now time.Time) (any bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rt := range c.runtime {
		if rt.refill != nil && now.Sub(rt.refill.at) < refillSoon {
			rt.reread = true
		}
		any = any || rt.reread
	}
	return any
}

// observeResetLocked compares a new reading with what was known about the account's resets, and
// notes what happened in between. It runs before the new balance replaces the old one.
func (c *Controller) observeResetLocked(name string, rt *accountRuntimeState, u *Usage, info *ResetCreditsInfo, now time.Time) {
	if sent := rt.sent; sent != nil && info != nil && info.Error == "" {
		at, _ := time.Parse(time.RFC3339, sent.use.At)
		over := !info.holds(sent.reset) && sent.reset.over(now)
		switch {
		case info.lacks(sent.reset, now), over && sent.use.shows(u): // Once it is over, only the usage can say.
			c.resetUsedLocked(name, rt, sent.use, now)
			rt.reread, rt.held = false, true // This is the reading.
			c.resetNews = append(c.resetNews, ResetEvent{Kind: ResetWasUsed, Account: name, Use: sent.use, Why: sent.why})
		case over, now.Sub(at) >= refillWait:
			rt.sent = nil // It never arrived.
		}
	}
	if w := rt.refill; w != nil && (w.use.shows(u) || now.Sub(w.at) >= refillWait) {
		rt.refill = nil
	}
	if rt.ResetCredits == nil || rt.ResetCredits.Error != "" {
		return
	}
	gone := ResetEvent{Kind: ResetExpired, Account: name, Automatic: c.settings.UseBankedResets}
	for _, r := range rt.ResetCredits.Resets {
		if r.over(now) {
			gone.Count++
			gone.At = r.ExpiresAt
		}
	}
	if gone.Count > 0 {
		for _, a := range c.snapshot.Accounts {
			if a.Name == name && a.ResetPlan != nil {
				gone.Doubt = a.ResetPlan.Doubt
			}
		}
		c.resetNews = append(c.resetNews, gone)
	}
}

// releaseHeld ends the SDK's holds on accounts whose reset turned out to have been used after
// all, and has them read again.
func (c *Controller) releaseHeld(ctx context.Context, creds []Credential) {
	for _, cred := range creds {
		c.mu.Lock()
		rt := c.runtime[cred.Name]
		held := rt != nil && rt.held
		c.mu.Unlock()
		if !held {
			continue
		}
		err := c.mgmt.ClearCooldown(ctx, cred)
		if err != nil {
			c.log.Warn("the account's cooldown could not be cleared after its banked reset")
		}
		c.mu.Lock()
		if rt := c.runtime[cred.Name]; rt != nil {
			rt.held, rt.reread = err != nil, true
		}
		c.mu.Unlock()
		if err == nil {
			c.lookAgain()
		}
	}
}

// OnResetEvent registers a listener for banked resets that were used or have expired.
func (c *Controller) OnResetEvent(fn func(ResetEvent)) {
	c.mu.Lock()
	c.resetEvent = fn
	c.mu.Unlock()
}

// OnRefilled registers a listener for the models an account can run again after a banked
// reset, so that the gateway can end the holds its used up limit left behind.
func (c *Controller) OnRefilled(fn func(models []string)) {
	c.mu.Lock()
	c.refilled = fn
	c.mu.Unlock()
}

// refilledModelsLocked lists the models of accounts that are ready again since their reset.
func (c *Controller) refilledModelsLocked() []string {
	var models []string
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if rt == nil || !rt.freed || a.State != StateReady {
			continue
		}
		rt.freed = false
		for _, m := range a.Models {
			if !slices.Contains(a.ExcludedModels, m) && !slices.Contains(a.ExcludedModels, "*") {
				models = append(models, m)
			}
		}
	}
	slices.Sort(models)
	return slices.Compact(models)
}
