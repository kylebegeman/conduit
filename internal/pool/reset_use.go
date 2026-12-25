package pool

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// Using a banked reset, by hand or by itself. It cannot be undone, and OpenAI's figures can lag
// behind what was done a moment ago. So every use reads the account first, names the reset it
// means, and is written down before the request goes out. Until a reading shows what a reset
// did, no other follows it.

// ResetUse is a banked reset that was used on an account, or was asked for.
type ResetUse struct {
	ID        string `json:"id"`
	At        string `json:"at"`
	Automatic bool   `json:"automatic,omitempty"`
	// Why Conduit used it by itself: ResetExpiring or ResetUsedUp.
	Why       string `json:"why,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	// Window is the allowance it was judged by: "weekly", "monthly" or "session". Refilled is
	// how much of that was used before, in percent.
	Window   string  `json:"window,omitempty"`
	Refilled float64 `json:"refilled,omitempty"`
}

func (use ResetUse) at() time.Time {
	at, _ := time.Parse(time.RFC3339, use.At)
	return at
}

// shows reports whether a reading has less used than there was before the reset.
func (use ResetUse) shows(u *Usage) bool {
	w := u.Weekly
	if use.Window == "session" {
		w = u.Session
	}
	return w == nil || w.UsedPercent < use.Refilled
}

// resetState is what Conduit knows about the banked resets of an account beyond one reading. It
// is saved, because a restart must neither forget an end nor use a second one for the same need.
type resetState struct {
	// Owner tells an account from another one that signs in under the same name later.
	Owner string `json:"owner,omitempty"`
	// Known is the balance as far as it could be read, without what was used since. A failed
	// read leaves it alone: names and dates do not change.
	Known []BankedReset `json:"known,omitempty"`
	// Last is the last one that Conduit used.
	Last *ResetUse `json:"last,omitempty"`
	// Asked is a request that has no clear answer yet.
	Asked *ResetUse `json:"asked,omitempty"`
	// Unseen is a use, by anybody, that no reading shows yet.
	Unseen *ResetUse `json:"unseen,omitempty"`

	doubt string    // What spoke against using one when that was last decided.
	since time.Time // A reading that began before this is out of date.
	freed bool      // The gateway may still hold its models for the limit that is gone.
	held  bool      // The SDK may still hold the account for it.
	tried string    // The reset that the last tries were about, how many they were, and when
	tries int       // the next one may be.
	after time.Time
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
	// For those that expired: how many, whether Conduit was to use them, and what spoke
	// against that.
	Count     int
	Automatic bool
	Doubt     string
}

// ResetError says why a reset was not used.
type ResetError struct{ Code string }

const (
	ResetUnnamed     = "unnamed"      // Nobody said which one.
	ResetNone        = "none"         // It is not there.
	ResetUnread      = "unread"       // The account could not be read, so nothing was tried.
	ResetNothingUsed = "nothing-used" // Everything it could refill is still full.
	ResetTooEarly    = "too-early"    // Something is used, and OpenAI wants more of it to be.
	ResetRefused     = "refused"
	ResetWaiting     = "wait" // OpenAI wants some time first.
	ResetSignedOut   = "sign-in"
	ResetUnconfirmed = "unconfirmed" // It may have been used. The balance will say.
	ResetSettling    = "settling"    // One was used a moment ago, and it does not show yet.
	ResetNotDue      = "not-due"
	ResetDryRun      = "dry-run"
)

func (e *ResetError) Error() string { return "banked reset not used: " + e.Code }

func notUsed(code string) error { return &ResetError{Code: code} }

const (
	resetRetry    = time.Minute
	resetRetryMax = time.Hour
	// resetWorkers is how many accounts can use a reset at once. Resets that were given to
	// everybody on one day also expire at the same moment.
	resetWorkers = 6
	// unseenWait is how long to look for the effect of a reset before another may be used.
	unseenWait = time.Hour
	// unseenSoon is how long to look for it often, and to hold back a person as well.
	unseenSoon  = 5 * time.Minute
	unseenCheck = 30 * time.Second
)

// UseReset uses the named banked reset of an account now.
func (c *Controller) UseReset(ctx context.Context, query, id string) (string, ResetUse, error) {
	if id == "" {
		return "", ResetUse{}, notUsed(ResetUnnamed)
	}
	return c.useReset(ctx, query, id, false)
}

func (c *Controller) useReset(ctx context.Context, query, id string, automatic bool) (string, ResetUse, error) {
	fail := func(err error) (string, ResetUse, error) { return "", ResetUse{}, err }
	a, cred, err := c.liveAccount(ctx, query)
	if err != nil {
		return fail(err)
	}
	if cred.Provider != ProviderCodex {
		return fail(notUsed(ResetNone))
	}
	// Reading can take a while, and nobody has to wait for that.
	began := c.nowFn()
	u, info, err := c.readForReset(ctx, a.Name, cred, automatic)
	if err != nil {
		return fail(err)
	}

	defer c.tellResets() // Whoever listens may take a while, so not under the lock.
	// From here on nobody may archive or replace the account.
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, current, err := c.liveAccount(ctx, a.Name)
	if err != nil {
		return fail(err)
	}
	if current.AuthIndex != cred.AuthIndex || archiveIdentity(current) != archiveIdentity(cred) {
		return fail(ErrAccountChanged)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	c.mu.Lock()
	rt, now := c.ensureRuntimeLocked(a.Name), c.nowFn()
	rt.resets.belongsTo(cred)
	use, err := ResetUse{}, notUsed(ResetSettling)
	if !began.Before(rt.resets.since) { // Otherwise the reading is older than something that happened since.
		c.takeBalanceLocked(a.Name, rt, u, info, now)
		use, err = c.reserveLocked(rt, a, u, id, automatic, now)
	}
	c.persistRuntimeLocked()
	c.mu.Unlock()
	if err != nil {
		return fail(err)
	}

	// The request is seen through, whoever stops waiting for it.
	ctx = context.WithoutCancel(ctx)
	answer := c.mgmt.redeemReset(ctx, cred, use.ID)
	settled := false
	if answer == resetUnknown && !automatic {
		// A person waits for an answer. Otherwise the loop finds out, and nobody waits for it.
		time.Sleep(c.resetSettle)
		u, info, err = c.readForReset(ctx, a.Name, cred, false)
		settled = err == nil
	}
	c.mu.Lock()
	rt, now = c.ensureRuntimeLocked(a.Name), c.nowFn()
	s := &rt.resets
	switch answer {
	case resetUsed:
		c.resetUsedLocked(a.Name, rt, use, now)
	case resetUnknown:
		// The balance settles it: now, with a later reading, or when the same request goes out again.
		if s.since = now; settled {
			c.takeBalanceLocked(a.Name, rt, u, info, now)
		}
	case resetGone:
		s.Asked, s.since = nil, now // Somebody else was faster, perhaps. The next balance says so.
	default:
		s.Asked = nil
	}
	used := s.Last != nil && s.Last.ID == use.ID
	c.recomputeLocked(now)
	c.persistRuntimeLocked()
	c.persistStateLocked()
	c.mu.Unlock()
	c.releaseHeld(ctx, []Credential{cred})
	c.lookAgain()
	if used {
		return a.Name, use, nil
	}
	return fail(notUsed(map[resetAnswer]string{
		resetUnknown: ResetUnconfirmed, resetNothing: ResetTooEarly, resetGone: ResetNone,
		resetWait: ResetWaiting, resetSignIn: ResetSignedOut, resetRefused: ResetRefused,
	}[answer]))
}

// readForReset takes a new reading of an account and its balance. Where the usage cannot be
// read, the last reading will do while Conduit would still route by it, unless a reset was used
// since. Without a list, info is nil, and only automatic use goes on by what is known.
func (c *Controller) readForReset(ctx context.Context, name string, cred Credential, automatic bool) (*Usage, *ResetCreditsInfo, error) {
	now := c.nowFn()
	u, err := c.mgmt.Usage(ctx, cred)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	var login *LoginRejectedError
	if errors.As(err, &login) {
		return nil, nil, notUsed(ResetSignedOut)
	}
	c.mu.Lock()
	rt := c.ensureRuntimeLocked(name)
	if err == nil && !expiredUsage(u, now.UnixMilli()) {
		rt.PausedUntil = nil // The provider answers again.
		c.noteFullLocked(name, u, now)
	} else if at := rt.LastUsageAt; freshReading(at, now) && !expiredUsage(rt.LastUsage, now.UnixMilli()) && at.After(rt.resets.since) {
		u = new(*rt.LastUsage)
	} else {
		u = nil
	}
	c.mu.Unlock()
	if u == nil {
		return nil, nil, notUsed(ResetUnread)
	}
	info, err := c.mgmt.balance(ctx, cred, now, u)
	switch {
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case err == nil:
		return u, info, nil
	case automatic:
		return u, nil, nil
	}
	return nil, nil, notUsed(ResetUnread)
}

// reserveLocked decides on all that is known at this moment, and writes the use down before
// the request goes out. Settings, rules and other uses may have changed during the reading.
func (c *Controller) reserveLocked(rt *accountRuntimeState, a AccountStatus, u *Usage, id string, automatic bool, now time.Time) (ResetUse, error) {
	s := &rt.resets
	refuse := func(code string) (ResetUse, error) { return ResetUse{}, notUsed(code) }
	switch {
	case c.settings.DryRun:
		return refuse(ResetDryRun)
	case automatic && !c.settings.UseBankedResets:
		return refuse(ResetNotDue)
	case s.Unseen != nil && (automatic || now.Sub(s.Unseen.at()) < unseenSoon):
		return refuse(ResetSettling)
	}
	use := ResetUse{ID: id, At: now.UTC().Format(time.RFC3339), Automatic: automatic}
	if automatic {
		plan := PlanReset(u, &ResetCreditsInfo{Resets: s.Known}, c.settings, now)
		if a.Manual != nil && a.Manual.Kind != "pinned" {
			plan = plan.atTheEnd()
		}
		if plan == nil {
			return refuse(ResetNotDue)
		}
		if s.doubt = plan.Doubt; !plan.Due(now) {
			return refuse(ResetNotDue)
		}
		use.ID, use.Why = plan.ID, plan.Why
	}
	if s.Asked != nil && s.Asked.ID != use.ID {
		return refuse(ResetSettling) // Only the same request may go out again. It cannot use two.
	}
	i := slices.IndexFunc(s.Known, func(r BankedReset) bool { return r.ID == use.ID && !r.over(now) })
	if i < 0 {
		return refuse(ResetNone)
	}
	if !refillable(u) {
		return refuse(ResetNothingUsed)
	}
	w, _ := judgedBy(u)
	if w.used <= 0 {
		w = resetWindow{kind: "session", used: u.Session.UsedPercent}
	}
	use.ExpiresAt, use.Window, use.Refilled = s.Known[i].ExpiresAt, w.kind, w.used
	s.Asked = &use
	return use, nil
}

// resetUsedLocked notes a use and what to look for next.
func (c *Controller) resetUsedLocked(name string, rt *accountRuntimeState, use ResetUse, now time.Time) {
	c.resetNews = append(c.resetNews, ResetEvent{Kind: ResetWasUsed, Account: name, Use: use})
	rt.resets.Last, rt.resets.Asked = &use, nil
	rt.resets.refilled(use, now)
	// The same ChatGPT account can be signed in twice, under two names of its file.
	for _, twin := range c.runtime {
		if twin != rt && rt.scope.workspace != "" && twin.scope.workspace == rt.scope.workspace && twin.resets.knows(use.ID) {
			twin.resets.refilled(use, now)
		}
	}
}

// refilled is what a use means for an account, whoever made it: the reset is gone, the reading
// is out of date, and whatever held the account for its old limit no longer should.
func (s *resetState) refilled(use ResetUse, now time.Time) {
	s.Unseen, s.since, s.freed, s.held = &use, now, true, true
	s.Known = slices.DeleteFunc(slices.Clone(s.Known), func(r BankedReset) bool { return r.ID == use.ID })
	s.tried, s.tries, s.after = "", 0, time.Time{}
}

func (s *resetState) knows(id string) bool {
	return slices.ContainsFunc(s.Known, func(r BankedReset) bool { return r.ID == id })
}

// belongsTo starts afresh for another account under the same name.
func (s *resetState) belongsTo(cred Credential) {
	if owner := archiveIdentity(cred); s.Owner != owner {
		*s = resetState{Owner: owner}
	}
}

// takeBalanceLocked goes through a new reading of an account and its balance: what became of a
// request without an answer, which resets somebody else has used, and which have expired. info
// is nil or has an error when the balance could not be read. It runs before the reading takes
// the place of the last one.
func (c *Controller) takeBalanceLocked(name string, rt *accountRuntimeState, u *Usage, info *ResetCreditsInfo, now time.Time) {
	s := &rt.resets
	info = s.unspent(info)
	listed := info != nil && info.Error == ""
	lacks := func(id string) bool { return listed && info.whole && !info.holds(id) }

	if asked := s.Asked; asked != nil {
		over := (BankedReset{ExpiresAt: asked.ExpiresAt}).over(now)
		switch {
		case !over && lacks(asked.ID), over && asked.shows(u): // Once it is over, only the usage can say.
			c.resetUsedLocked(name, rt, *asked, now)
		case over, now.Sub(asked.at()) >= unseenWait:
			s.Asked = nil // It never arrived.
		}
	}
	if w, ok := judgedBy(rt.LastUsage); ok && w.used > 0 {
		for _, r := range s.Known {
			// Gone before its time, so somebody used it: in OpenAI's own app, perhaps.
			if !r.over(now) && lacks(r.ID) && (s.Asked == nil || s.Asked.ID != r.ID) {
				s.refilled(ResetUse{ID: r.ID, At: now.UTC().Format(time.RFC3339), Window: w.kind, Refilled: w.used}, now)
			}
		}
	}
	if s.Unseen != nil && (s.Unseen.shows(u) || now.Sub(s.Unseen.at()) >= unseenWait) {
		s.Unseen = nil
	}

	gone := ResetEvent{Kind: ResetExpired, Account: name, Automatic: c.settings.UseBankedResets && !c.settings.DryRun, Doubt: s.doubt}
	var known []BankedReset
	for _, r := range s.Known {
		if listed && info.holds(r.ID) {
			r = info.Resets[slices.IndexFunc(info.Resets, r.same)] // OpenAI may have moved its date.
		}
		switch {
		case r.over(now):
			gone.Count++
		case !lacks(r.ID):
			known = append(known, r)
		}
	}
	if listed {
		for _, r := range info.Resets {
			if !r.over(now) && !slices.ContainsFunc(known, r.same) {
				known = append(known, r)
			}
		}
	}
	s.Known = known
	if gone.Count > 0 {
		c.resetNews = append(c.resetNews, gone)
		s.doubt = ""
	}
}

// unspent leaves out of a balance what Conduit has used, because a list can lag behind.
func (s *resetState) unspent(info *ResetCreditsInfo) *ResetCreditsInfo {
	if info == nil || s.Last == nil || !info.holds(s.Last.ID) {
		return info
	}
	left := *info
	left.Resets = slices.DeleteFunc(slices.Clone(info.Resets), func(r BankedReset) bool { return r.ID == s.Last.ID })
	left.AvailableCount = min(info.AvailableCount, len(left.Resets))
	left.nameFirst()
	return &left
}

func (info *ResetCreditsInfo) holds(id string) bool {
	return slices.ContainsFunc(info.Resets, func(r BankedReset) bool { return r.ID == id })
}

// noteFullLocked says since when the allowance of a new reading has been used up. The reading
// itself only says that it is, and how long it lasted decides what a banked reset is worth.
func (c *Controller) noteFullLocked(name string, u *Usage, now time.Time) {
	if u == nil || u.Provider != ProviderCodex || u.Weekly == nil || u.Weekly.UsedPercent < FullPercent || u.Weekly.ResetsAt == nil {
		return
	}
	// The date of one and the same week can differ by a little from reading to reading.
	same := func(at *int64) bool {
		return at != nil && max(*at, *u.Weekly.ResetsAt)-min(*at, *u.Weekly.ResetsAt) < time.Hour.Milliseconds()
	}
	u.Weekly.FullSince = now.UnixMilli()
	if rt := c.runtime[name]; rt != nil && rt.LastUsage != nil {
		if last := rt.LastUsage.Weekly; last != nil && last.FullSince > 0 && same(last.ResetsAt) {
			u.Weekly.FullSince = last.FullSince
			return
		}
	}
	for _, points := range c.historySegmentsLocked(now.Add(-historyRetention).UnixMilli()) {
		for i := range points {
			if p := &points[i]; p.Account == name && p.WeeklyUsed != nil && *p.WeeklyUsed >= FullPercent && same(p.WeeklyRst) {
				u.Weekly.FullSince = min(u.Weekly.FullSince, p.At)
			}
		}
	}
}

// --- The loop that looks after the resets ---

// runResets uses the resets whose time has come. It does not wait for the usage checks, because
// a provider that takes minutes to answer must not cost a reset its last ones, and it reads only
// the accounts it is about, because providers limit how often usage may be read.
func (c *Controller) runResets(ctx context.Context) {
	for {
		c.useDueResets(ctx)
		if c.wantsReading(c.nowFn()) {
			_ = c.runPass(ctx, passFocused)
		}
		wait := time.Hour
		if at := c.nextResetCheck(c.nowFn()); !at.IsZero() {
			wait = max(at.Sub(c.nowFn()), time.Second)
		}
		if !c.pause(ctx, wait, c.resetCh) {
			return
		}
	}
}

// lookAgain wakes that loop, because something it goes by has changed.
func (c *Controller) lookAgain() {
	select {
	case c.resetCh <- struct{}{}:
	default:
	}
}

// useDueResets uses every reset whose time has come.
func (c *Controller) useDueResets(ctx context.Context) {
	slots := make(chan struct{}, resetWorkers)
	var all sync.WaitGroup
	defer all.Wait()
	for _, name := range c.dueResets(c.nowFn()) {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		all.Go(func() {
			defer func() { <-slots }()
			if _, _, err := c.useReset(ctx, name, "", true); err != nil && ctx.Err() == nil {
				c.putOff(name, err)
			}
		})
	}
}

// dueResets lists the accounts whose reset is to be used now. In the last minutes that is every
// one that would expire, whatever the last check said: using a reset reads the account again by
// itself, and decides on that.
func (c *Controller) dueResets(now time.Time) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.settings.UseBankedResets || c.settings.DryRun {
		return nil
	}
	var due []string
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if rt == nil || a.Provider != ProviderCodex || rt.resets.Unseen != nil || rt.resets.after.After(now) {
			continue
		}
		_, ends := expiring(&ResetCreditsInfo{Resets: rt.resets.Known}, now)
		last := len(ends) > 0 && !ends[0].Add(-c.finalMinutes()).After(now)
		if last || !rt.LoginRejected && a.ResetPlan.Due(now) {
			due = append(due, a.Name)
		}
	}
	return due
}

func (c *Controller) finalMinutes() time.Duration { return min(resetFinal, resetLead(c.settings)) }

// putOff decides when the next try comes after one that failed.
func (c *Controller) putOff(name string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rt := c.runtime[name]
	if rt == nil {
		return
	}
	s, now, wait := &rt.resets, c.nowFn(), resetRetry
	resets, ends := expiring(&ResetCreditsInfo{Resets: s.Known}, now)
	var why *ResetError
	if len(resets) > 0 && !(errors.As(err, &why) && why.Code == ResetNotDue) {
		c.log.Warn("a banked reset could not be used", "why", err)
		if s.tried != resets[0].ID {
			s.tried, s.tries = resets[0].ID, 0
		}
		s.tries++
		// Whatever went wrong before, the last minutes are not spent waiting.
		wait = max(resetRetry, min(expBackoff(resetRetry, s.tries), resetRetryMax, ends[0].Add(-c.finalMinutes()).Sub(now)))
	}
	s.after = now.Add(wait)
}

// nextResetCheck is when a banked reset needs attention: at its time, every minute at its end,
// and shortly after one was used, to see what it did. It is zero when nothing is waiting.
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
		if rt == nil || a.Provider != ProviderCodex {
			continue
		}
		s := &rt.resets
		if s.outdates(rt, now) || s.Unseen != nil && now.Sub(s.Unseen.at()) < unseenSoon {
			soonest(now.Add(unseenCheck))
		}
		if s.Unseen != nil || !c.settings.UseBankedResets || c.settings.DryRun {
			continue
		}
		if s.after.After(now) {
			soonest(s.after)
			continue
		}
		_, ends := expiring(&ResetCreditsInfo{Resets: s.Known}, now)
		if len(ends) == 0 {
			continue
		}
		for _, at := range []time.Time{ends[0].Add(-resetLead(c.settings)), ends[0].Add(-c.finalMinutes()), now.Add(resetRetry)} {
			if at.After(now) {
				soonest(at)
				break
			}
		}
	}
	return next
}

// outdates reports whether something happened to an account since its last reading began, and
// a newer one can be had.
func (s *resetState) outdates(rt *accountRuntimeState, now time.Time) bool {
	paused := rt.PausedUntil != nil && rt.PausedUntil.After(now)
	return !s.since.IsZero() && !paused && (rt.LastUsageAt == nil || !rt.LastUsageAt.After(s.since))
}

// wantsReading reports whether any account needs a new reading right away. One whose reset does
// not show yet asks again every half a minute, for a while.
func (c *Controller) wantsReading(now time.Time) (any bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, rt := range c.runtime {
		s := &rt.resets
		if s.Unseen != nil && now.Sub(s.Unseen.at()) < unseenSoon && rt.LastUsageAt != nil && now.Sub(*rt.LastUsageAt) >= unseenCheck {
			s.since = now.Add(-1)
		}
		any = any || s.outdates(rt, now)
	}
	return any
}

// releaseHeld ends the SDK's holds on accounts that were refilled. One that cannot be ended now
// is tried again after the next check.
func (c *Controller) releaseHeld(ctx context.Context, creds []Credential) {
	for _, cred := range creds {
		c.mu.Lock()
		rt := c.runtime[cred.Name]
		held := rt != nil && rt.resets.held
		c.mu.Unlock()
		if !held {
			continue
		}
		if err := c.mgmt.ClearCooldown(ctx, cred); err != nil {
			c.log.Warn("the hold on a refilled account could not be ended yet")
			continue
		}
		c.mu.Lock()
		if rt := c.runtime[cred.Name]; rt != nil {
			// The list of holds belongs to the last reading, so that has to be taken again too.
			rt.resets.held, rt.resets.since = false, c.nowFn()
		}
		c.mu.Unlock()
		c.lookAgain()
	}
}

// refilledModelsLocked lists the models of accounts that are ready again since their reset.
func (c *Controller) refilledModelsLocked() []string {
	var models []string
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if rt == nil || !rt.resets.freed || rt.resets.Unseen != nil || a.State != StateReady {
			continue
		}
		rt.resets.freed = false
		for _, m := range a.Models {
			if !slices.Contains(a.ExcludedModels, m) && !slices.Contains(a.ExcludedModels, "*") {
				models = append(models, m)
			}
		}
	}
	slices.Sort(models)
	return slices.Compact(models)
}

// tellResets passes on what happened to banked resets. The caller must not hold mu.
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
