package pool

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Using a banked reset, by hand or by itself. It cannot be undone, and OpenAI's figures can lag
// behind what was done a moment ago. So a use is written down before its request goes out, the
// request for one reset is always the same one, and after any use, or what may have been one,
// no other reset goes out by itself for an hour.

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

// Shows reports whether a reading was taken after the reset did its work: less is used than
// before it, or the week has begun again since.
func (use ResetUse) Shows(u *Usage) bool {
	from := u.Weekly
	if use.Window == "session" {
		from = u.Session
	}
	w, known := allowance(use.Window, from)
	return !known || w.used < use.Refilled || w.resetsAt.Add(-w.period).After(use.at().Add(-time.Minute))
}

// resetNote is a reset that was used within the hour, by anybody, or that may have been.
type resetNote struct {
	ResetUse
	// Since is when it was last asked for or noticed. The others wait from then on.
	Since time.Time `json:"since"`
	// Open is set while a request by Conduit has no clear answer.
	Open bool `json:"open,omitempty"`
	// Named is set once OpenAI lists it again, so perhaps it was never used.
	Named bool `json:"named,omitempty"`
	// Own is set for one that Conduit used for certain.
	Own bool `json:"own,omitempty"`

	tick time.Duration // Since, by a clock that nobody can set. Zero after a restart.
}

// resetBank is what Conduit knows about the banked resets of one ChatGPT account beyond one
// reading. Two sign-ins of that account share it. It is saved, because a restart must neither
// forget an end nor use a second reset for the same need.
type resetBank struct {
	// Known is the balance as far as it could be read, without what was used since. A failed
	// read leaves it alone: names and dates do not change.
	Known []BankedReset `json:"known,omitempty"`
	// Last is the last one that Conduit used.
	Last *ResetUse `json:"last,omitempty"`
	// Notes has one for each reset that the others wait for.
	Notes []resetNote `json:"notes,omitempty"`
	// Read is the last reading of the allowance since then. In the last minutes of a reset it
	// has to do when there is no other.
	Read   *Usage    `json:"read,omitempty"`
	ReadAt time.Time `json:"readAt,omitzero"`

	trying bool      // The loop is about to use one, or finds out that it cannot.
	busy   bool      // A request is on its way.
	since  time.Time // A reading that began before this is out of date.
	doubt  string    // What spoke against using one when that was last decided.
	tried  string    // The reset that the last tries were about, how many they were, and when
	tries  int       // the next one may be.
	after  time.Time
	steady func() time.Duration
}

// noted starts the wait that a note stands for.
func (b *resetBank) noted(n resetNote, now time.Time) resetNote {
	if n.Since = now; b.steady != nil {
		n.tick = b.steady()
	}
	return n
}

// shown reports whether the last reading was taken after a note, and shows what it is about.
func (b *resetBank) shown(n resetNote) bool {
	return b.Read != nil && b.ReadAt.After(n.Since) && n.Shows(b.Read)
}

// quiet is how long ago that was. A clock that is set forward does not make it longer.
func (b *resetBank) quiet(n resetNote, now time.Time) time.Duration {
	quiet := now.Sub(n.Since)
	if n.tick > 0 && b.steady != nil {
		quiet = min(quiet, b.steady()-n.tick)
	}
	return quiet
}

func (b *resetBank) note(id string) *resetNote {
	if i := slices.IndexFunc(b.Notes, func(n resetNote) bool { return n.ID == id }); i >= 0 {
		return &b.Notes[i]
	}
	return nil
}

func (b *resetBank) open(id string) bool {
	n := b.note(id)
	return n != nil && n.Open
}

// latest reports whether nothing was used, asked for or noticed after a note.
func (b *resetBank) latest(n resetNote) bool {
	return !slices.ContainsFunc(b.Notes, func(o resetNote) bool { return o.Since.After(n.Since) })
}

// waits reports whether a reset is held back because another one was used, or may have been.
// An hour is plenty for OpenAI's figures, and no account needs two in that time. hurry is for
// one that a person asks for or that is lost in minutes: a mistake must not cost it.
func (b *resetBank) waits(id string, hurry bool, now time.Time) bool {
	return slices.ContainsFunc(b.Notes, func(n resetNote) bool {
		if n.ID == id || hurry && n.Named {
			return false
		}
		// What is in a hurry goes by the clock on the wall alone: the computer may have slept. So
		// does everything once a reading shows what the use did. There is nothing to wait for then.
		quiet := now.Sub(n.Since)
		return quiet < unseenSoon || !hurry && (quiet < unseenWait || !b.shown(n) && b.quiet(n, now) < unseenWait)
	})
}

// settles is the same with a reading at hand. That one is certainly out of date while it does
// not show what Conduit used within the hour.
func (b *resetBank) settles(id string, hurry bool, u *Usage, now time.Time) bool {
	if b.waits(id, hurry, now) {
		return true
	}
	if b.Last == nil || b.Last.at().After(now) { // The clock was ahead then. The notes know better.
		return false
	}
	return now.Sub(b.Last.at()) < unseenWait && !b.Last.Shows(u)
}

// remember keeps the part of a reading that a banked reset is judged by, unless something has
// happened to the account since it began.
func (b *resetBank) remember(u *Usage, at time.Time) {
	if !b.busy && at.After(b.since) {
		b.Read, b.ReadAt = &Usage{Provider: u.Provider, Weekly: u.Weekly, Session: u.Session, Credits: u.Credits}, at
	}
}

// remembered is that reading while its week goes on. What is used of a week only grows, so a
// reset gives back at least what it says.
func (b *resetBank) remembered(now time.Time) *Usage {
	if w, known := judgedBy(b.Read); !known || !w.resetsAt.After(now) {
		return nil
	}
	return b.Read
}

// resetOwner tells ChatGPT accounts apart. A sign-in that names neither its address nor its
// workspace stands for itself.
func resetOwner(cred Credential) string {
	if cred.Email == "" && cred.ChatGPTAccountID == "" {
		return cred.Name
	}
	return archiveIdentity(cred)
}

// bankLocked finds the banked resets of a sign-in, and starts afresh for an account that was
// never seen, also when it takes over the file of another one.
func (c *Controller) bankLocked(rt *accountRuntimeState, cred Credential, now time.Time) *resetBank {
	rt.owner = resetOwner(cred)
	if c.banks[rt.owner] == nil {
		c.banks[rt.owner] = &resetBank{}
	}
	return c.bankOfLocked(rt, now)
}

// bankOfLocked is the same for an account that was read before, and nil for any other.
func (c *Controller) bankOfLocked(rt *accountRuntimeState, now time.Time) *resetBank {
	if rt == nil || c.banks[rt.owner] == nil {
		return nil
	}
	b := c.banks[rt.owner]
	b.steady = c.steady
	// A clock that was set back must not leave anything waiting for a time that is far off.
	if b.since.After(now) {
		b.since = now
	}
	if b.after.Sub(now) > resetRetryMax {
		b.after = now
	}
	for i := range b.Notes {
		if b.Notes[i].Since.After(now) {
			b.Notes[i] = b.noted(b.Notes[i], now)
		}
	}
	return b
}

// dropBanksLocked forgets accounts that are gone, once their last use can no longer matter.
func (c *Controller) dropBanksLocked(creds []Credential, now time.Time) {
	owners := make(map[string]bool, len(creds))
	for _, cred := range creds {
		owners[resetOwner(cred)] = true
	}
	for owner, b := range c.banks {
		if !owners[owner] && !b.busy && !slices.ContainsFunc(b.Notes, func(n resetNote) bool { return b.quiet(n, now) < unseenWait }) {
			delete(c.banks, owner)
		}
	}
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
	// For those that expired: how many, whether Conduit was to use them, whether a dry run
	// kept it from that, and what else spoke against it.
	Count     int
	Automatic bool
	DryRun    bool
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
	ResetSettling    = "settling"    // One was used a moment ago, or may have been.
	ResetUnsaved     = "unsaved"     // It could not be written down first.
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
	resetWorkers = 10
	// unseenWait is how long others wait after a reset that was used, or may have been.
	unseenWait = time.Hour
	// unseenSoon is how long a person waits, and one that is lost in minutes. Until then
	// Conduit looks for the effect twice a minute.
	unseenSoon  = 5 * time.Minute
	unseenCheck = 30 * time.Second
	// lookPause keeps those looks apart, whatever asks for them.
	lookPause = 5 * time.Second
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
	read, err := c.readForReset(ctx, a.Name, cred)
	if err != nil {
		return fail(err)
	}
	defer c.tellResets()
	b, try, err := c.reserve(ctx, a.Name, cred, id, automatic, read)
	if err != nil {
		return fail(err)
	}

	// The request is seen through, whoever stops waiting for it.
	ctx = context.WithoutCancel(ctx)
	answer := c.mgmt.redeemReset(ctx, cred, try.use.ID)
	read = resetReading{}
	if answer == resetUnknown && !automatic {
		// A person waits for an answer. Otherwise the loop finds out, and nobody waits for it.
		time.Sleep(c.resetSettle)
		read, _ = c.readForReset(ctx, a.Name, cred)
	}
	c.mu.Lock()
	now := c.nowFn()
	b.busy = false
	switch answer {
	case resetUsed:
		c.usedLocked(a.Name, b, try.use, now)
	case resetUnknown:
		// The balance settles it: now, with a later reading, or when the same request goes out again.
		if b.since = now; read.usage != nil {
			c.takeBalanceLocked(a.Name, b, read.usage, read.balance, now)
		}
	case resetGone: // Somebody else was faster, perhaps. The next balance says so.
		b.since = now
		b.Known = slices.DeleteFunc(slices.Clone(b.Known), func(r BankedReset) bool { return r.ID == try.use.ID })
		if n := b.note(try.use.ID); !try.again {
			n.Open, n.Named = false, true // It holds nothing up that is lost in minutes.
		}
	default:
		// A clear no, but only to this request. An earlier one may have done it.
		if !try.again {
			b.Notes = try.notes
		}
	}
	used := b.Last != nil && b.Last.ID == try.use.ID
	c.recomputeLocked(now)
	c.persistRuntimeLocked()
	c.persistStateLocked()
	c.mu.Unlock()
	c.releaseHeld(ctx, []Credential{cred})
	c.lookAgain()
	if used {
		return a.Name, try.use, nil
	}
	return fail(notUsed(map[resetAnswer]string{
		resetUnknown: ResetUnconfirmed, resetNothing: ResetTooEarly, resetGone: ResetNone,
		resetWait: ResetWaiting, resetSignIn: ResetSignedOut, resetRefused: ResetRefused,
	}[answer]))
}

// resetReading is what an account says of itself right before a reset is used.
type resetReading struct {
	at      time.Time
	usage   *Usage            // Nil when it could not be read.
	balance *ResetCreditsInfo // The same.
}

func (c *Controller) readForReset(ctx context.Context, name string, cred Credential) (resetReading, error) {
	read := resetReading{at: c.nowFn()}
	u, err := c.readUsage(ctx, cred)
	var login *LoginRejectedError
	switch {
	case ctx.Err() != nil:
		return read, ctx.Err()
	case errors.As(err, &login):
		return read, notUsed(ResetSignedOut)
	case err != nil || expiredUsage(u, read.at.UnixMilli()):
		return read, nil
	}
	c.mu.Lock()
	rt := c.ensureRuntimeLocked(name)
	rt.PausedUntil, rt.PausedAt, rt.RetryAt = nil, nil, nil // The provider answers again.
	c.noteFullLocked(name, u, read.at)
	c.mu.Unlock()
	read.usage = u
	read.balance, _ = c.mgmt.balance(ctx, cred, read.at, u)
	return read, ctx.Err()
}

// resetTry is a request for a reset that is about to go out.
type resetTry struct {
	use   ResetUse
	again bool        // An earlier request for it got no clear answer.
	notes []resetNote // What was noted before this one.
}

// reserve decides on all that is known at this moment, and writes the use down before the
// request goes out. Settings, rules and other uses may have changed during the reading.
func (c *Controller) reserve(ctx context.Context, name string, cred Credential, id string, automatic bool, read resetReading) (*resetBank, resetTry, error) {
	refuse := func(code string) (*resetBank, resetTry, error) { return nil, resetTry{}, notUsed(code) }
	// Nobody may archive or replace the account while this is decided. After that it does no
	// harm: a reset has a name of its own, and what it did belongs to its owner.
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, current, err := c.liveAccount(ctx, name)
	if err != nil {
		return nil, resetTry{}, err
	}
	if current.AuthIndex != cred.AuthIndex || archiveIdentity(current) != archiveIdentity(cred) {
		return nil, resetTry{}, ErrAccountChanged
	}
	if ctx.Err() != nil {
		return nil, resetTry{}, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	b, u := c.bankLocked(c.ensureRuntimeLocked(name), cred, now), read.usage
	if b.busy || u != nil && read.at.Before(b.since) {
		return refuse(ResetSettling) // The reading is older than something that happened since.
	}
	if u != nil {
		c.takeBalanceLocked(name, b, u, read.balance, now)
		b.remember(u, read.at)
	}
	switch {
	case c.settings.DryRun:
		return refuse(ResetDryRun)
	case automatic && !c.settings.UseBankedResets:
		return refuse(ResetNotDue)
	}

	last := b.lastMinutes(c.settings, now)
	if u == nil {
		// The last reading will do while Conduit would still route by it. It has to do longer
		// where waiting would lose the reset, for a request that only goes out again, and for a
		// person, who has decided.
		resets, _ := expiring(&ResetCreditsInfo{Resets: b.Known}, now)
		again := len(resets) > 0 && b.open(resets[0].ID)
		if u = b.remembered(now); u == nil || automatic && !last && !again && !freshReading(&b.ReadAt, now) {
			return refuse(ResetUnread)
		}
	}
	try := resetTry{use: ResetUse{ID: id, At: now.UTC().Format(time.RFC3339), Automatic: automatic}, notes: slices.Clone(b.Notes)}
	if automatic {
		plan := PlanReset(a.counted(u, c.settings), &ResetCreditsInfo{Resets: b.Known}, c.settings, now)
		if a.Manual.parked() {
			plan = plan.atItsTime()
		}
		if plan == nil {
			return refuse(ResetNotDue)
		}
		if b.doubt = plan.Doubt; !plan.Due(now) {
			return refuse(ResetNotDue)
		}
		try.use.ID, try.use.Why = plan.ID, plan.Why
	}
	// The same request can go out again at any time, unless another one was made in between.
	try.again = b.open(try.use.ID)
	if !(try.again && b.latest(*b.note(try.use.ID))) && b.settles(try.use.ID, last || !automatic, u, now) {
		b.doubt = DoubtSettling
		return refuse(ResetSettling)
	}
	i := slices.IndexFunc(b.Known, func(r BankedReset) bool { return r.ID == try.use.ID && !r.over(now) })
	if i < 0 && !automatic && (read.balance == nil || read.balance.Error != "") {
		return refuse(ResetUnread) // It may well be there.
	} else if i < 0 {
		return refuse(ResetNone)
	}
	if !refillable(u) {
		return refuse(ResetNothingUsed)
	}
	w, _ := judgedBy(u)
	if w.used <= 0 {
		w, _ = allowance("session", u.Session)
	}
	try.use.ExpiresAt, try.use.Window, try.use.Refilled = b.Known[i].ExpiresAt, w.kind, w.used
	if try.again {
		n := b.note(try.use.ID)
		*n = b.noted(*n, now)
		try.use = n.ResetUse // The first request may be the one that did it.
	} else {
		b.Notes = append(slices.DeleteFunc(b.Notes, func(n resetNote) bool { return n.ID == try.use.ID }), b.noted(resetNote{ResetUse: try.use, Open: true}, now))
	}
	b.busy = true
	if err := c.saveRuntimeLocked(); err != nil {
		c.log.Warn("the use of a banked reset could not be written down first")
		if !last { // Then it would be lost for certain.
			b.Notes, b.busy = try.notes, false
			return refuse(ResetUnsaved)
		}
	}
	return b, try, nil
}

// lastMinutes reports whether the first reset of an account is lost within minutes.
func (b *resetBank) lastMinutes(settings PolicySettings, now time.Time) bool {
	_, ends := expiring(&ResetCreditsInfo{Resets: b.Known}, now)
	return len(ends) > 0 && !ends[0].Add(-finalMinutes(settings)).After(now)
}

func finalMinutes(settings PolicySettings) time.Duration { return min(resetFinal, resetLead(settings)) }

// RefilledAtOnce names the accounts whose banked reset would be used right away under other
// settings than the saved ones.
func (c *Controller) RefilledAtOnce(settings PolicySettings) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refilledLockedUnder(settings, c.overrides)
}

// RefilledByRules is the same for other manual rules than the saved ones.
func (c *Controller) RefilledByRules(rules []Override) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refilledLockedUnder(c.settings, rules)
}

// refilledLockedUnder asks what the loop goes by, and not what is published: that leaves out
// what the last check could not confirm.
func (c *Controller) refilledLockedUnder(settings PolicySettings, rules []Override) (names []string) {
	now, seen := c.nowFn(), map[*resetBank]bool{}
	ruled, rulesNow := ManualRules(c.snapshot.Accounts, rules, now), ManualRules(c.snapshot.Accounts, c.overrides, now)
	c.eachBankLocked(now, func(a AccountStatus, rt *accountRuntimeState, b *resetBank) {
		goes := func(settings PolicySettings, manual *ManualRule) bool {
			a := a
			a.Manual = manual
			u := rt.LastUsage
			if u == nil || !freshReading(rt.LastUsageAt, now) || expiredUsage(u, now.UnixMilli()) {
				u = b.remembered(now)
			}
			plan := PlanReset(a.counted(u, settings), &ResetCreditsInfo{Resets: b.Known}, settings, now)
			if a.Manual.parked() {
				plan = plan.atItsTime()
			}
			return plan.Due(now) && !b.settles(plan.ID, b.lastMinutes(settings, now), u, now)
		}
		if !seen[b] && goes(settings, ruled[a.Name]) && !goes(c.settings, rulesNow[a.Name]) {
			seen[b], names = true, append(names, a.Name)
		}
	})
	return names
}

// usedLocked notes that Conduit used a reset, and tells it once.
func (c *Controller) usedLocked(name string, b *resetBank, use ResetUse, now time.Time) {
	if b.Last == nil || b.Last.ID != use.ID {
		c.resetNews = append(c.resetNews, ResetEvent{Kind: ResetWasUsed, Account: name, Use: use})
	}
	b.Last = &use
	c.refilledLocked(b, use, now)
	b.note(use.ID).Own = true
}

// refilledLocked is what a use means for an account, whoever made it: the reset is gone, the
// reading is out of date, and whatever held its sign-ins for the old limit no longer should.
func (c *Controller) refilledLocked(b *resetBank, use ResetUse, now time.Time) {
	b.Known = slices.DeleteFunc(slices.Clone(b.Known), func(r BankedReset) bool { return r.ID == use.ID })
	if n := b.note(use.ID); n != nil && !n.Named {
		n.Open = false
	} else {
		// Also for one that was listed again since its note: then this is another event.
		b.Notes = append(slices.DeleteFunc(b.Notes, func(n resetNote) bool { return n.ID == use.ID }), b.noted(resetNote{ResetUse: use}, now))
	}
	b.since, b.Read = now, nil
	b.tried, b.tries, b.after = "", 0, time.Time{}
	for _, rt := range c.runtime {
		if c.banks[rt.owner] == b {
			rt.freed, rt.held = true, true
		}
	}
}

// takeBalanceLocked goes through a new reading of an account and its balance: what became of
// requests without an answer, which resets somebody else has used, and which have expired. info
// is nil or has an error when the balance could not be read.
func (c *Controller) takeBalanceLocked(name string, b *resetBank, u *Usage, info *ResetCreditsInfo, now time.Time) {
	if b.busy {
		return // The answer is not in yet, and this may be from before the request.
	}
	info = b.unspent(info)
	listed := info != nil && info.Error == ""
	names := func(id string) bool { return listed && info.holds(id) }
	lacks := func(id string) bool {
		return listed && info.whole && !info.holds(id) && !slices.Contains(info.going, id)
	}

	last, _ := judgedBy(b.Read)
	for _, r := range slices.Clone(b.Known) {
		// Gone before its time, so somebody used it: in OpenAI's own app, perhaps.
		if !r.over(now) && lacks(r.ID) && !b.open(r.ID) {
			w, _ := judgedBy(cmp.Or(b.Read, u))
			c.refilledLocked(b, ResetUse{ID: r.ID, At: now.UTC().Format(time.RFC3339), Window: w.kind, Refilled: w.used}, now)
		}
	}
	for _, n := range slices.Clone(b.Notes) {
		if !n.Open {
			continue
		}
		// Once the reset is over, only the usage can say, and only while nothing else explains it.
		over, quiet := (BankedReset{ExpiresAt: n.ExpiresAt}).over(now), now.Sub(n.Since)
		alone := listed && b.latest(n) && (last.resetsAt.IsZero() || last.resetsAt.After(now))
		switch {
		// A list can leave one out for a moment, so the usage has to agree, or some time to pass.
		case !over && lacks(n.ID) && (n.Shows(u) || quiet >= unseenSoon), over && alone && n.Shows(u):
			c.usedLocked(name, b, n.ResetUse, now)
		case names(n.ID) && (quiet >= unseenWait || quiet >= unseenSoon && !n.Shows(u)):
			b.note(n.ID).Open = false // It never arrived. A list can lag, so the usage has to agree.
		}
	}
	for i := range b.Notes {
		n := &b.Notes[i]
		n.Named = n.Named || !n.Open && names(n.ID)
	}
	if listed && !u.ResetCountUnknown && (!info.whole || u.BankedResets < len(info.Resets)) {
		// Count and list disagree, so somebody may have used one a moment ago, and one of the two
		// does not show it yet. Nobody knows which, so this note has no name, and it stops nothing
		// that hurries.
		b.Notes = slices.DeleteFunc(b.Notes, func(n resetNote) bool { return n.ID == "" })
		b.Notes = append(b.Notes, b.noted(resetNote{Named: true}, now))
	}
	b.Notes = slices.DeleteFunc(b.Notes, func(n resetNote) bool {
		// A request without an answer is kept until a list can tell, or the reset is over.
		return b.quiet(n, now) >= unseenWait && (!n.Open || (BankedReset{ExpiresAt: n.ExpiresAt}).over(now))
	})

	gone := ResetEvent{Kind: ResetExpired, Account: name, Automatic: c.settings.UseBankedResets, DryRun: c.settings.DryRun, Doubt: b.doubt}
	var known []BankedReset
	for _, r := range b.Known {
		if names(r.ID) {
			r = info.Resets[slices.IndexFunc(info.Resets, r.same)] // OpenAI may have moved its date.
		}
		switch {
		case b.open(r.ID):
			known = append(known, r)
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
	b.Known = known
	if gone.Count > 0 {
		c.resetNews = append(c.resetNews, gone)
		b.doubt = ""
	}
}

// unspent leaves out of a balance what Conduit has used within the hour, because a list can lag
// behind. One that is still named after that is there after all.
func (b *resetBank) unspent(info *ResetCreditsInfo) *ResetCreditsInfo {
	used := func(r BankedReset) bool {
		n := b.note(r.ID)
		return n != nil && (n.Own || b.Last != nil && b.Last.ID == r.ID)
	}
	if info == nil || !slices.ContainsFunc(info.Resets, used) {
		return info
	}
	left := *info
	left.Resets = slices.DeleteFunc(slices.Clone(info.Resets), used)
	left.AvailableCount = min(info.AvailableCount, len(left.Resets))
	left.nameFirst()
	return &left
}

func (info *ResetCreditsInfo) holds(id string) bool {
	return slices.ContainsFunc(info.Resets, func(r BankedReset) bool { return r.ID == id })
}

// noteFullLocked says since when the allowance of a new reading has been used up, or has reached
// the point where Conduit stops an account with credits. The reading itself only says that it
// has, and how long it lasted decides what a banked reset is worth.
func (c *Controller) noteFullLocked(name string, u *Usage, now time.Time) {
	if u == nil || u.Provider != ProviderCodex || u.Weekly == nil || u.Weekly.ResetsAt == nil {
		return
	}
	full := FullPercent
	if drawsCredits(u) {
		full = CreditStopPercent
	}
	if u.Weekly.UsedPercent < full {
		return
	}
	// Whether the stop counts is a question of the rules, which can change. See countStop.
	defer func() {
		if u.Weekly.UsedPercent >= FullPercent {
			u.Weekly.FullSince = u.Weekly.StopSince
		}
	}()
	// The date of one and the same week can differ by a little from reading to reading.
	same := func(at *int64) bool {
		return at != nil && max(*at, *u.Weekly.ResetsAt)-min(*at, *u.Weekly.ResetsAt) < time.Hour.Milliseconds()
	}
	u.Weekly.StopSince = now.UnixMilli()
	if rt := c.runtime[name]; rt != nil && rt.LastUsage != nil {
		if last := rt.LastUsage.Weekly; last != nil && same(last.ResetsAt) {
			if since := cmp.Or(last.StopSince, last.FullSince); since > 0 {
				u.Weekly.StopSince = since
				return
			}
		}
	}
	for _, points := range c.historySegmentsLocked(now.Add(-historyRetention).UnixMilli()) {
		for i := range points {
			if p := &points[i]; p.Account == name && p.WeeklyUsed != nil && *p.WeeklyUsed >= full && same(p.WeeklyRst) {
				u.Weekly.StopSince = min(u.Weekly.StopSince, p.At)
			}
		}
	}
}

// --- The loop that looks after the resets ---

// runResets uses the resets whose time has come. It does not wait for the usage checks, because
// a provider that takes minutes to answer must not cost a reset its last ones, and it reads only
// the accounts it is about, because providers limit how often usage may be read.
func (c *Controller) runResets(ctx context.Context) {
	var work sync.WaitGroup // Nothing below waits for a provider. Only shutting down does.
	defer work.Wait()
	slots := make(chan struct{}, resetWorkers)
	var looking atomic.Bool
	var looked time.Time
	for {
		c.startDueResets(ctx, slots, &work)
		if now := c.nowFn(); !looking.Load() && (now.Before(looked) || now.Sub(looked) >= lookPause) && c.wantsReading(now) {
			looked = now
			looking.Store(true)
			work.Go(func() {
				_ = c.collect(ctx, checkResets)
				looking.Store(false)
				c.lookAgain()
			})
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

// startDueResets uses every reset whose time has come, a few of them side by side.
func (c *Controller) startDueResets(ctx context.Context, slots chan struct{}, work *sync.WaitGroup) {
	for _, name := range c.dueResets(c.nowFn()) {
		work.Go(func() {
			defer c.lookAgain()
			defer c.stopTrying(name)
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			if _, _, err := c.useReset(ctx, name, "", true); err != nil && ctx.Err() == nil {
				c.putOff(name, err)
			}
		})
	}
}

func (c *Controller) stopTrying(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.bankOfLocked(c.runtime[name], c.nowFn()); b != nil {
		b.trying = false
	}
}

// eachBankLocked goes through the accounts that can have banked resets. Archived ones are not
// among them: nobody reads those.
func (c *Controller) eachBankLocked(now time.Time, do func(a AccountStatus, rt *accountRuntimeState, b *resetBank)) {
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		if b := c.bankOfLocked(rt, now); b != nil && a.Provider == ProviderCodex {
			do(a, rt, b)
		}
	}
}

// dueResets lists the accounts whose reset is to be used now, the first to end in front, and
// marks them as being tried. In the last minutes that is every one that would expire, whatever
// the last check said: using a reset reads the account again by itself, and decides on that.
func (c *Controller) dueResets(now time.Time) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.settings.UseBankedResets || c.settings.DryRun {
		return nil
	}
	type due struct {
		name string
		rt   *accountRuntimeState
		bank *resetBank
		ends time.Time
	}
	var all []due
	c.eachBankLocked(now, func(a AccountStatus, rt *accountRuntimeState, b *resetBank) {
		resets, ends := expiring(&ResetCreditsInfo{Resets: b.Known}, now)
		if len(resets) == 0 || b.trying || b.busy || b.after.After(now) {
			return
		}
		last := b.lastMinutes(c.settings, now)
		if !last && (rt.LoginRejected || !a.ResetPlan.Due(now)) || b.waits(resets[0].ID, last, now) {
			return
		}
		next := due{a.Name, rt, b, ends[0]}
		if i := slices.IndexFunc(all, func(d due) bool { return d.bank == b }); i < 0 {
			all = append(all, next)
		} else if rt.answersBetter(all[i].rt) {
			all[i] = next // The same account, signed in twice.
		}
	})
	slices.SortStableFunc(all, func(a, b due) int { return a.ends.Compare(b.ends) })
	names := make([]string, len(all))
	for i, d := range all {
		names[i], d.bank.trying = d.name, true
	}
	return names
}

// answersBetter says which of two sign-ins of one account to ask.
func (rt *accountRuntimeState) answersBetter(other *accountRuntimeState) bool {
	if rt.LoginRejected != other.LoginRejected {
		return other.LoginRejected
	}
	return rt.LastUsageAt != nil && (other.LastUsageAt == nil || rt.LastUsageAt.After(*other.LastUsageAt))
}

// putOff decides when the next try comes after one that failed.
func (c *Controller) putOff(name string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, wait := c.nowFn(), resetRetry
	b := c.bankOfLocked(c.runtime[name], now)
	if b == nil {
		return
	}
	resets, ends := expiring(&ResetCreditsInfo{Resets: b.Known}, now)
	code := "the account changed, or could not be reached" // The error itself can name it.
	var why *ResetError
	if errors.As(err, &why) {
		code = why.Code
	}
	if len(resets) > 0 && code != ResetNotDue {
		c.log.Warn("a banked reset could not be used", "why", code)
		if b.tried != resets[0].ID {
			b.tried, b.tries = resets[0].ID, 0
		}
		b.tries++
		// Whatever went wrong before, the last minutes are not spent waiting.
		wait = max(resetRetry, min(expBackoff(resetRetry, b.tries), resetRetryMax, ends[0].Add(-finalMinutes(c.settings)).Sub(now)))
	}
	b.after = now.Add(wait)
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
	c.eachBankLocked(now, func(_ AccountStatus, rt *accountRuntimeState, b *resetBank) {
		if b.outdates(rt, now) || b.looks(rt, now) {
			soonest(now.Add(unseenCheck))
		}
		_, ends := expiring(&ResetCreditsInfo{Resets: b.Known}, now)
		switch {
		case !c.settings.UseBankedResets || c.settings.DryRun || len(ends) == 0 || b.trying: // That one calls when it is done.
			return
		case b.after.After(now):
			soonest(b.after)
			return
		}
		for _, at := range []time.Time{ends[0].Add(-resetLead(c.settings)), ends[0].Add(-finalMinutes(c.settings)), now.Add(resetRetry)} {
			if at.After(now) {
				soonest(at)
				break
			}
		}
	})
	return next
}

// outdates reports whether something happened to an account since its last reading began, and
// a newer one can be had.
func (b *resetBank) outdates(rt *accountRuntimeState, now time.Time) bool {
	paused := rt.PausedUntil != nil && rt.PausedUntil.After(now)
	return !b.since.IsZero() && !paused && !b.busy && (rt.LastUsageAt == nil || !rt.LastUsageAt.After(b.since))
}

// looks reports whether the effect of a reset is still being looked for.
func (b *resetBank) looks(rt *accountRuntimeState, now time.Time) bool {
	return rt.LastUsage != nil && slices.ContainsFunc(b.Notes, func(n resetNote) bool { return now.Sub(n.Since) < unseenSoon && !n.Shows(rt.LastUsage) })
}

// wantsReading reports whether any account needs a new reading right away. One whose reset does
// not show yet asks again every half a minute, for a while.
func (c *Controller) wantsReading(now time.Time) (any bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.eachBankLocked(now, func(_ AccountStatus, rt *accountRuntimeState, b *resetBank) {
		if b.looks(rt, now) && now.Sub(*rt.LastUsageAt) >= unseenCheck {
			b.since = now.Add(-1)
		}
		any = any || b.outdates(rt, now)
	})
	return any
}

// releaseHeld ends the SDK's holds on accounts that were refilled. One that cannot be ended now
// is tried again after the next check.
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
		c.mu.Lock()
		if rt := c.runtime[cred.Name]; rt != nil {
			if err == nil {
				// The list of holds belongs to the last reading, so that has to be taken again too.
				rt.held = false
				if b := c.bankOfLocked(rt, c.nowFn()); b != nil {
					b.since = c.nowFn()
				}
			} else if !rt.heldTold {
				c.log.Warn("the hold on a refilled account could not be ended yet")
			}
			rt.heldTold = err != nil
		}
		c.mu.Unlock()
		if err == nil {
			c.lookAgain()
		}
	}
}

// refilledModelsLocked lists the models of accounts that are ready again since their reset.
func (c *Controller) refilledModelsLocked() []string {
	var models []string
	for _, a := range c.snapshot.Accounts {
		rt := c.runtime[a.Name]
		// One that still shows the old figure can be stopped before its credits. It is not back yet.
		if rt == nil || !rt.freed || a.State != StateReady || len(a.ExcludedModels) > 0 && !a.Manual.parked() {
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
