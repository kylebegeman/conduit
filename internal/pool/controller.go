package pool

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/statefile"
)

const (
	maxHistoryPoints = 20000
	historyRetention = 7 * 24 * time.Hour
	refreshCooldown  = 60 * time.Second
	recheckCooldown  = 10 * time.Minute
	maxBackoff       = 24 * time.Hour
)

// Bound to the in-memory observation only. The workspace/project must never
// become part of persisted controller state or public usage history.
type quotaScope struct {
	provider                      Provider
	authIndex, project, workspace string
}

func (c Credential) quotaScope() quotaScope {
	return quotaScope{c.Provider, c.AuthIndex, c.ProjectID, c.ChatGPTAccountID}
}

type accountRuntimeState struct {
	scope         quotaScope
	ResetCredits  *ResetCreditsInfo
	LastUsage     *Usage
	LastUsageAt   *time.Time
	FailureCount  int
	LoginRejected bool
	RateLimited   bool
	LastError     string
	// Transient means that the last check failed without saying anything about the account.
	Transient bool
	// OldWindow means that the provider still reported a window that has ended.
	OldWindow   bool
	PausedUntil *time.Time
	// RetryAt is the part of the pause the provider asked for. Conduit chose the rest itself.
	RetryAt *time.Time
	// PausedAt is when the pause was set, by a clock that can be set back afterwards.
	PausedAt      *time.Time
	LastRecheckAt *time.Time
	KnownModels   []string
	Applied       *AppliedPolicy

	// For the banked resets, see reset_use.go. owner is the key of its resetBank.
	owner    string
	freed    bool // It was refilled, and the gateway may still hold its models for the old limit.
	held     bool // The SDK may still hold the account for it.
	heldTold bool // Somebody knows that this could not be ended.
}

// Controller is the single-owner scheduled pool collector and burn-order
// reconciler for a CLIProxyAPI upstream.
type Controller struct {
	mu sync.Mutex
	// Serialize credential mutations with external policy writes. Never hold
	// mu while waiting for accountMu or for a management request.
	accountMu     sync.Mutex
	membershipRev uint64
	// passMu lets one pass run at a time.
	passMu      sync.Mutex
	mgmt        *ManagementClient
	serviceName string // "conduit" or "switchboard" in compat mode
	settings    PolicySettings
	settingsRev string
	stateDir    string
	log         *slog.Logger
	nowFn       func() time.Time
	steady      func() time.Duration // see NewController

	snapshot       PoolSnapshot
	snapshotAt     time.Time
	availIdx       atomic.Pointer[availabilityIndex]
	runtime        map[string]*accountRuntimeState
	histBuf        []HistoryPoint
	histHead       int
	histCount      int
	histSorted     bool
	histThinned    time.Time
	historyDirty   bool
	stateDirReady  bool
	lastRefreshReq time.Time
	inFlight       bool
	embedded       bool
	initialCheck   chan struct{} // Set before serving. Closed after the first embedded collection attempt.
	initialOnce    sync.Once
	initialReady   atomic.Bool     // Only a published snapshot ends startup, even if the first attempt failed.
	invalidated    map[string]bool // true for removal, false for replacement
	forceRefresh   bool
	wakeCh         chan struct{}
	// renew replaces a sign-in's access token that ran out while nobody used it.
	renew func(ctx context.Context, authIndex string) error
	// passDone closes when the running check ends. wanted is a check that requests wait for
	// and that has not started, wantedFor the accounts they need. See waiting.go.
	passDone, wanted chan struct{}
	wantedFor        map[string]bool
	wantCh           chan struct{}
	passFailedAt     time.Time
	// overrides are the manual routing rules, kept in their own state file so they
	// survive a restart whatever the configured policy says.
	overrides []Override
	// overrideEnded, when set, is told about each rule that ends by itself.
	overrideEnded func(Override)
	// Durable labels, archive ownership and one-shot model watches.
	metadata       AccountMetadata
	watchCompleted func(WatchCompletion)
	watchCooling   func(string) bool
	// leaders remembers who served each provider at the last published check.
	leaders       map[Provider]string
	poolChanged   func([]Change)
	desktopAlerts bool
	banks         map[string]*resetBank // By their owner.
	resetEvent    func(ResetEvent)
	resetNews     []ResetEvent // Not told yet.
	resetCh       chan struct{}
	refilled      func([]string)
	// resetSettle is how long a provider gets to update a balance after a lost reply, and
	// wallCheck how often a wait looks at the clock.
	resetSettle, wallCheck time.Duration
}

// NewController initializes a pool controller backed by stateDir. It logs an
// error and returns nil if saved state cannot be recovered safely.
func NewController(mgmt *ManagementClient, settings PolicySettings, stateDir string, switchboardCompat bool, log *slog.Logger, nowFn func() time.Time) *Controller {
	// A clock that nobody can set. It stands still while the computer sleeps.
	begun := time.Now()
	steady := func() time.Duration { return time.Since(begun) + 1 }
	if nowFn == nil {
		nowFn = time.Now
	} else {
		steady = nil
	}
	// Go's monotonic clock stands still while the computer sleeps. Ages and pauses have to
	// follow the wall clock, or a reading from last night looks a minute old.
	clock := nowFn
	nowFn = func() time.Time { return clock().Round(0) }
	if log == nil {
		log = slog.Default()
	}
	svc := "conduit"
	if switchboardCompat {
		svc = "switchboard"
	}
	if settings.IntervalSeconds < 30 {
		settings.IntervalSeconds = 180
	}
	if settings.ResetWindowMinutes < 1 {
		settings.ResetWindowMinutes = 120
	}
	if settings.ResetMinRemainingPercent < 1 {
		settings.ResetMinRemainingPercent = 20
	}
	if settings.BankedResetLeadMinutes < 1 {
		settings.BankedResetLeadMinutes = DefaultResetLeadMinutes
	}

	settings = clonePolicySettings(settings)
	c := &Controller{
		mgmt:        mgmt,
		serviceName: svc,
		settings:    settings,
		stateDir:    stateDir,
		log:         log,
		nowFn:       nowFn,
		runtime:     make(map[string]*accountRuntimeState),
		banks:       make(map[string]*resetBank),
		histSorted:  true,
		wakeCh:      make(chan struct{}, 1),
		resetCh:     make(chan struct{}, 1),
		resetSettle: 2 * time.Second,
		wallCheck:   clockTick,
		wantCh:      make(chan struct{}, 1),
		steady:      steady,
	}
	if c.steady == nil { // A clock was given, and it is the only one there is.
		c.steady = func() time.Duration { return c.nowFn().Sub(time.Unix(0, 0)) }
	}
	c.settingsRev = hashSettings(settings)
	c.snapshot = PoolSnapshot{
		Version:          1,
		Service:          svc,
		SettingsRevision: c.settingsRev,
		Settings:         settings,
		Health:           PoolHealth{Enabled: mgmt != nil},
		Accounts:         []AccountStatus{},
	}
	if stateDir != "" {
		if err := c.loadStateLocked(); err != nil {
			log.Error("pool state unavailable", "err", err)
			return nil
		}
	}
	c.rebuildAvailIndexLocked()
	return c
}

func (c *Controller) rebuildAvailIndexLocked() {
	if len(c.snapshot.Accounts) == 0 {
		c.availIdx.Store(nil)
		return
	}
	c.availIdx.Store(buildAvailabilityIndex(c.snapshot.Accounts))
}

// A slow provider read must not extend a credit exception. The first reader
// at the deadline republishes decisions from the cached readings. The collector
// still owns persistence and the one-shot expiry notification.
func (idx *availabilityIndex) needsRefresh(now time.Time) bool {
	return idx != nil && !idx.overrideEnd.IsZero() && !now.Before(idx.overrideEnd)
}

func (c *Controller) indexAt(now time.Time) *availabilityIndex {
	if idx := c.availIdx.Load(); !idx.needsRefresh(now) {
		return idx
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshOverridesLocked(now)
	return c.availIdx.Load()
}

func (c *Controller) refreshOverridesLocked(now time.Time) {
	if c.availIdx.Load().needsRefresh(now) {
		c.recomputeLocked(now)
	}
}

// Availability derives model eligibility from the indexed account snapshot.
func (c *Controller) Availability(now time.Time) []ModelAvailability {
	idx := c.indexAt(now)
	if idx == nil {
		return []ModelAvailability{}
	}
	return idx.computeAll(now)
}

// ModelAvailability derives eligibility for a single model ID from the indexed
// account snapshot, matching the entry returned by Availability(now) without
// evaluating unrelated models.
func (c *Controller) ModelAvailability(id string, now time.Time) (ModelAvailability, bool) {
	idx := c.indexAt(now)
	if idx == nil {
		return ModelAvailability{}, false
	}
	return idx.computeOne(id, now)
}

func (c *Controller) availabilityLocked(now time.Time) []ModelAvailability {
	c.refreshOverridesLocked(now)
	if idx := c.availIdx.Load(); idx != nil {
		return idx.computeAll(now)
	}
	return ComputeAvailability(c.snapshot.Accounts, now)
}

// CreditPreserveBlocked protects clients from credit-only or unconfirmed
// Codex routes, returning retryAfterSec until the earliest known reset.
func (c *Controller) CreditPreserveBlocked(modelKey string, now time.Time) (blocked bool, retryAfterSec int) {
	idx := c.indexAt(now)
	if idx == nil {
		return false, 0
	}
	return idx.creditPreserveBlocked(modelKey, now)
}

// Run starts the background collection loop until ctx is canceled.
func (c *Controller) Run(ctx context.Context) {
	if c.mgmt == nil {
		return
	}
	var resets sync.WaitGroup
	resets.Go(func() { c.runResets(ctx) })
	defer resets.Wait()
	var next time.Time
	// The first check runs shortly after startup.
	for kind := checkScheduled; ctx.Err() == nil; kind = c.awaitNextCheck(ctx, &next) {
		_ = c.collect(ctx, kind)
		if kind != checkOverdue {
			next = time.Time{}
		}
	}
}

// pause waits for a while, or until something calls. Timers stand still while a computer
// sleeps, so it also goes by the clock on the wall: a banked reset expires by that one. It
// returns false when Conduit is shutting down.
func (c *Controller) pause(ctx context.Context, wait time.Duration, call <-chan struct{}) bool {
	over := c.nowFn().Add(wait)
	timer, clock := time.NewTimer(wait), time.NewTicker(c.wallCheck)
	defer timer.Stop()
	defer clock.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-call:
			return true
		case <-clock.C:
			if !c.nowFn().Before(over) {
				return true
			}
		}
	}
}

// RequestRefresh triggers one coordinated collection pass subject to the 60s
// rate limit. It lifts the pauses Conduit chose itself after a failed check, and
// never one that the provider asked for.
func (c *Controller) RequestRefresh() (accepted bool, nextAllowed time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	c.followClockLocked(now)
	if c.inFlight {
		return false, now.Add(5 * time.Second)
	}
	if !c.lastRefreshReq.IsZero() && now.Sub(c.lastRefreshReq) < refreshCooldown {
		return false, c.lastRefreshReq.Add(refreshCooldown)
	}
	c.lastRefreshReq = now
	c.forceRefresh = true
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
	return true, now.Add(refreshCooldown)
}

// TriggerSync schedules an immediate reconciliation pass without consuming the
// user's manual refresh cooldown or bypassing the 60s usage-reuse cache.
func (c *Controller) TriggerSync() {
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
}

// RecheckAccount lifts a single signed-out account's backoff pause (at most once
// per 10 minutes) and triggers a coordinated pass.
func (c *Controller) RecheckAccount(name string) (status int, nextAllowed time.Time, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	c.followClockLocked(now)
	found, resolveErr := c.snapshot.FindActiveAccount(name)
	if resolveErr != nil {
		return 404, time.Time{}, resolveErr
	}
	if found.State != StateSignedOut {
		return 409, time.Time{}, fmt.Errorf("%s is not signed out", c.snapshot.Titles()[found.Name])
	}
	rt := c.ensureRuntimeLocked(found.Name)
	if rt.LastRecheckAt != nil && now.Sub(*rt.LastRecheckAt) < recheckCooldown {
		return 429, rt.LastRecheckAt.Add(recheckCooldown), errors.New("recheck rate-limited")
	}
	t := now
	rt.LastRecheckAt = &t
	rt.PausedUntil, rt.PausedAt = nil, nil
	c.persistRuntimeLocked()
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
	return 202, now.Add(recheckCooldown), nil
}

// recordUsageFailure records a provider refusal as soon as the request
// finishes. A later membership change can cancel publication of the snapshot,
// but the replacement pass must still respect an unchanged account's backoff.
func (rt *accountRuntimeState) recordUsageFailure(err error, receipt time.Time) {
	var rlErr *RateLimitedError
	var lrErr *LoginRejectedError
	var down *UnavailableError
	rt.LoginRejected = errors.As(err, &lrErr)
	limited := errors.As(err, &rlErr)
	unavailable := errors.As(err, &down)
	rt.RateLimited = limited && rlErr.Status == 429
	rt.Transient = limited || unavailable && !down.Unrenewed
	rt.OldWindow = errors.Is(err, errOldWindow)
	rt.LastError = err.Error()
	if !unavailable || !down.Unreached {
		rt.FailureCount++
	}
	var pause time.Duration
	switch {
	case unavailable && down.Unreached:
		pause = checkSpacing
	case unavailable && down.Unrenewed:
		pause = min(expBackoff(time.Minute, rt.FailureCount), maxShortPause)
	case rt.OldWindow:
		pause = min(expBackoff(checkSpacing, rt.FailureCount), maxShortPause)
	case rt.LoginRejected || rt.RateLimited:
		pause = expBackoff(10*time.Minute, rt.FailureCount)
	default:
		pause = expBackoff(time.Minute, rt.FailureCount)
	}
	if rt.LoginRejected {
		rt.LastUsage, rt.LastUsageAt = nil, nil
	}
	rt.RetryAt = nil
	if limited && rlErr.RetryAfter > 0 {
		at := receipt.Add(min(rlErr.RetryAfter, maxBackoff))
		rt.RetryAt = &at
		pause = max(pause, rlErr.RetryAfter)
	}
	until := receipt.Add(min(pause, maxBackoff))
	rt.PausedUntil, rt.PausedAt = &until, &receipt
}

// trusted reports whether the last good reading still counts after a failed check: nothing
// was said against the account, and the reading is neither too old nor from a window that
// has ended. Accounts that could spend credits are held to more, see creditRisk.
func (rt *accountRuntimeState) trusted(now time.Time) bool {
	return rt.Transient && !rt.LoginRejected && freshReading(rt.LastUsageAt, now) && !expiredUsage(rt.LastUsage, now.UnixMilli())
}

// RunPass executes one complete usage collection, burn-order ranking, and
// CLIProxyAPI reconciliation pass.
func (c *Controller) RunPass(ctx context.Context, bypassReuse bool) error {
	if bypassReuse {
		return c.collect(ctx, checkFresh)
	}
	return c.collect(ctx, checkScheduled)
}

func (c *Controller) collect(ctx context.Context, kind checkKind) error {
	if c.mgmt == nil {
		return nil
	}
	if kind != checkResets {
		c.passMu.Lock()
	} else if !c.passMu.TryLock() {
		return nil // The one that runs may take minutes. What wanted this one still does.
	}
	defer c.passMu.Unlock()
	defer c.tellResets()
	c.mu.Lock()
	c.inFlight = true
	c.invalidated = nil
	// Requests that wait for a check from here on join this one.
	c.passDone, c.wanted = c.wanted, nil
	if c.passDone == nil {
		c.passDone = make(chan struct{})
	}
	wantedFor := c.wantedFor
	c.wantedFor = nil
	embedded := c.embedded
	now := c.nowFn()
	c.snapshot.Health.InFlight = true
	c.snapshot.Health.LastAttemptAt = now.UTC().Format(time.RFC3339)
	settings := c.settings
	settingsRev := c.settingsRev
	membershipRev := c.membershipRev
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.inFlight = false
		c.snapshot.Health.InFlight = false
		if c.initialCheck != nil {
			c.initialOnce.Do(func() { close(c.initialCheck) })
		}
		close(c.passDone)
		c.passDone = nil
		c.mu.Unlock()
	}()

	c.liveOverrides(now)
	creds, err := c.mgmt.Credentials(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		c.recordPassFailure(c.nowFn(), err)
		return err
	}

	activeCreds := make([]Credential, 0, len(creds))
	for _, cred := range creds {
		if !cred.Disabled {
			activeCreds = append(activeCreds, cred)
		}
	}

	type passFetchPlan struct {
		scope             quotaScope
		trusted           bool
		paused            bool
		skipped           bool // This pass is about others.
		canReuse          bool
		needUsage         bool
		previousCredits   *ResetCreditsInfo
		previousPolicy    *AppliedPolicy
		lastUsage         *Usage
		lastUsageAt       *time.Time
		prevLoginRejected bool
		prevRateLimited   bool
		prevErr           string
	}
	type passFetchResult struct {
		models       []string
		modelsErr    error
		usage        *Usage
		usageErr     error
		resetCredits *ResetCreditsInfo
	}

	plans := make([]passFetchPlan, len(activeCreds))
	c.mu.Lock()
	if c.membershipRev != membershipRev {
		c.mu.Unlock()
		return nil // The membership change has already queued a fresh pass.
	}
	for i, cred := range activeCreds {
		rt := c.ensureRuntimeLocked(cred.Name)
		scope := cred.quotaScope()
		if rt.scope != scope {
			// A saved reading cannot prove the current workspace or project.
			rt.LastUsage, rt.LastUsageAt, rt.ResetCredits = nil, nil, nil
			rt.scope = scope
		}
		lastUsage, lastUsageAt, previousCredits := rt.LastUsage, rt.LastUsageAt, rt.ResetCredits
		outdated := false
		if cred.Provider == ProviderCodex {
			b := c.bankLocked(rt, cred, c.nowFn())
			if outdated = b.outdates(rt, now); outdated || slices.ContainsFunc(b.Notes, func(n resetNote) bool { return n.Open }) {
				previousCredits = nil // Only a new balance says what became of a reset.
			}
		}
		paused, wanted := rt.pausedFor(kind, now), wantedFor[cred.Name]
		// A check for the resets leaves the others as they are, as long as their reading counts
		// and no request waits for a new one.
		skipped := kind == checkResets && !outdated && !paused && !wanted && (lastUsageAt == nil || freshReading(lastUsageAt, now))
		canReuse := !paused && !rt.LoginRejected && rt.LastError == "" && !outdated &&
			(skipped && lastUsageAt != nil && !expiredUsage(lastUsage, now.UnixMilli()) || rt.reusable(kind, wanted, now))
		plans[i] = passFetchPlan{
			scope:             scope,
			trusted:           rt.trusted(now),
			paused:            paused,
			skipped:           skipped,
			canReuse:          canReuse,
			needUsage:         !canReuse && !paused && !skipped,
			previousCredits:   previousCredits,
			previousPolicy:    rt.Applied,
			lastUsage:         lastUsage,
			lastUsageAt:       lastUsageAt,
			prevLoginRejected: rt.LoginRejected,
			prevRateLimited:   rt.RateLimited,
			prevErr:           rt.LastError,
		}
	}
	c.mu.Unlock()

	results := make([]passFetchResult, len(activeCreds))
	current := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return ctx.Err() == nil && c.membershipRev == membershipRev
	}
	fetchOne := func(i int) bool {
		if !current() {
			return false
		}
		cred := activeCreds[i]
		models, mErr := c.mgmt.Models(ctx, cred.Name)
		if !current() {
			return false
		}
		res := passFetchResult{models: models, modelsErr: mErr}
		if plans[i].needUsage {
			u, uErr := c.readUsage(ctx, cred)
			// A local shutdown is not a provider failure. Do not persist a
			// synthetic retry pause for this account or any remaining ones.
			if ctx.Err() != nil {
				return false
			}
			receipt := c.nowFn()
			if uErr == nil && u == nil {
				uErr = errors.New("empty usage response")
			}
			if uErr == nil && expiredUsage(u, now.UnixMilli()) {
				uErr = errOldWindow
			}
			if uErr != nil {
				c.mu.Lock()
				rt := c.runtime[cred.Name]
				if _, changed := c.invalidated[cred.Name]; !changed && rt != nil && rt.scope == plans[i].scope {
					rt.recordUsageFailure(uErr, receipt)
				}
				c.mu.Unlock()
			} else if cred.Provider == ProviderCodex {
				if !current() {
					return false
				}
				prevCredits := plans[i].previousCredits
				if last := plans[i].lastUsage; last == nil || !u.ResetCountUnknown && last.BankedResets != u.BankedResets {
					prevCredits = nil
				}
				res.resetCredits = c.mgmt.collectResetCredits(ctx, cred, now, u, prevCredits)
			}
			res.usage, res.usageErr = u, uErr
		}
		results[i] = res
		return true
	}
	// Group credentials by provider so usage/reset calls to any single upstream
	// provider stay strictly serialized while independent providers run together.
	var providerOrder []Provider
	byProvider := make(map[Provider][]int, 4)
	for i, cred := range activeCreds {
		if _, ok := byProvider[cred.Provider]; !ok {
			providerOrder = append(providerOrder, cred.Provider)
		}
		byProvider[cred.Provider] = append(byProvider[cred.Provider], i)
	}
	if len(providerOrder) == 1 {
		for _, idx := range byProvider[providerOrder[0]] {
			if !fetchOne(idx) {
				break
			}
		}
	} else if len(providerOrder) > 1 {
		var wg sync.WaitGroup
		wg.Add(len(providerOrder))
		for _, prov := range providerOrder {
			indices := byProvider[prov]
			go func(idxs []int) {
				defer wg.Done()
				for _, idx := range idxs {
					if !fetchOne(idx) {
						return
					}
				}
			}(indices)
		}
		wg.Wait()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	inputs := make([]AccountInput, 0, len(activeCreds))
	metaByName := make(map[string]Credential, len(activeCreds))
	resetCredits := make(map[string]*ResetCreditsInfo, len(activeCreds))
	reusedFlags := make(map[string]bool, len(activeCreds))
	staleFlags := make(map[string]bool, len(activeCreds))
	rateLimFlags := make(map[string]bool, len(activeCreds))

	c.mu.Lock()
	if c.membershipRev != membershipRev {
		c.mu.Unlock()
		return nil // The membership change has already queued a fresh pass.
	}
	for i, cred := range activeCreds {
		metaByName[cred.Name] = cred
		plan := &plans[i]
		res := &results[i]
		rt := c.ensureRuntimeLocked(cred.Name)
		if embedded {
			// Embedded exclusions are enforced in the scheduler. Only the
			// current catalog can grant a model after a plan change.
			rt.KnownModels = append([]string(nil), res.models...)
		} else if res.modelsErr == nil && len(res.models) > 0 {
			rt.KnownModels = mergeModelLists(rt.KnownModels, res.models)
		}
		effectiveModels := append([]string(nil), rt.KnownModels...)

		var usage *Usage
		var usageAt *time.Time
		var errText, checkErr string
		var loginRejected bool

		switch {
		case plan.canReuse:
			usage = plan.lastUsage
			usageAt = plan.lastUsageAt
			reusedFlags[cred.Name] = true
			resetCredits[cred.Name] = rt.ResetCredits
		case plan.paused || plan.skipped:
			if plan.prevLoginRejected {
				loginRejected = true
				errText = plan.prevErr
				if errText == "" {
					errText = "login rejected; re-login required"
				}
			} else if plan.lastUsage != nil && freshReading(plan.lastUsageAt, now) {
				usage = plan.lastUsage
				usageAt = plan.lastUsageAt
				reusedFlags[cred.Name] = true
				rateLimFlags[cred.Name] = plan.prevRateLimited
				if plan.trusted {
					checkErr = plan.prevErr
					resetCredits[cred.Name] = plan.previousCredits
				} else {
					errText = plan.prevErr
				}
			} else {
				staleFlags[cred.Name] = true
				rateLimFlags[cred.Name] = plan.prevRateLimited
				errText = plan.prevErr
				if errText == "" && plan.paused {
					errText = "collection paused by provider backoff"
				}
			}
		default:
			u, uErr := res.usage, res.usageErr
			if uErr == nil && u != nil {
				t := now
				if embedded {
					// Imported external policy is historical. A confirmed reading
					// gives the embedded scheduler its own decision.
					rt.Applied = nil
				}
				c.noteFullLocked(cred.Name, u, now)
				if cred.Provider == ProviderCodex {
					// The reading is as old as this pass. What it says about resets is heard now.
					heard := c.nowFn()
					if b := c.bankLocked(rt, cred, heard); now.After(b.since) {
						c.takeBalanceLocked(cred.Name, b, u, res.resetCredits, heard)
						b.remember(u, now)
					}
				}
				rt.LastUsage = u
				rt.LastUsageAt = &t
				rt.FailureCount = 0
				rt.LoginRejected = false
				rt.RateLimited = false
				rt.Transient = false
				rt.OldWindow = false
				rt.LastError = ""
				rt.PausedUntil = nil
				rt.PausedAt = nil
				rt.RetryAt = nil
				usage = u
				usageAt = &t
				resetCredits[cred.Name] = res.resetCredits
				rt.ResetCredits = res.resetCredits
				if _, replaced := c.invalidated[cred.Name]; !replaced {
					c.appendHistoryLocked(cred.Name, cred.Provider, u, now)
				}
			} else {
				loginRejected = rt.LoginRejected
				rateLimFlags[cred.Name] = rt.RateLimited
				errText = uErr.Error()
				// Carry forward recent reading up to 30m for transient failures. Routing goes on
				// with it where the failure says nothing about the account.
				if !loginRejected && rt.LastUsage != nil && freshReading(rt.LastUsageAt, now) {
					usage = rt.LastUsage
					usageAt = rt.LastUsageAt
					reusedFlags[cred.Name] = true
					if rt.trusted(now) {
						checkErr, errText = errText, ""
						resetCredits[cred.Name] = plan.previousCredits
					}
				} else if !loginRejected {
					staleFlags[cred.Name] = true
				}
			}
		}

		mErrStr := ""
		if res.modelsErr != nil {
			mErrStr = res.modelsErr.Error()
		} else if len(res.models) == 0 && len(effectiveModels) > 0 {
			// CLIProxyAPI hides the entire catalog when we block "*" for a
			// pause or restore. Use the known IDs to compute the next policy
			// from fresh quota evidence, then confirm the unblocked catalog
			// below. An unexpected empty list or failed read stays unknown.
			hidden := !embedded && plan.previousPolicy != nil && slices.Contains(plan.previousPolicy.ExcludedModels, "*")
			if !hidden || usage == nil || !freshReading(usageAt, now) {
				mErrStr = "current model catalog is empty"
			}
		}
		inputs = append(inputs, AccountInput{
			Name:          cred.Name,
			Provider:      cred.Provider,
			Email:         cred.Email,
			Models:        effectiveModels,
			ModelsError:   mErrStr,
			Applied:       plan.previousPolicy,
			Usage:         usage,
			UsageAt:       usageAt,
			ResetCredits:  resetCredits[cred.Name],
			Error:         errText,
			CheckError:    checkErr,
			LoginRejected: loginRejected,
		})
	}
	c.mu.Unlock()

	decisionAt := c.nowFn()
	rules := c.liveOverrides(decisionAt)
	// Embedded mode only needs the final decision at publication. External
	// controllers also need a decision before patching the provider.
	var decByName map[string]Decision
	if !embedded && !settings.DryRun {
		decByName = make(map[string]Decision, len(inputs))
		for _, d := range ApplyOverrides(Decide(inputs, settings, decisionAt), rules, decisionAt) {
			decByName[d.Name] = d
		}
	}

	statuses := make([]AccountStatus, 0, len(inputs))
	for _, in := range inputs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cred := metaByName[in.Name]

		c.mu.Lock()
		rt := c.ensureRuntimeLocked(in.Name)
		prevApplied := rt.Applied
		pausedUntil := rt.PausedUntil
		c.mu.Unlock()

		var applyErr string
		applied := prevApplied
		if !settings.DryRun && !embedded {
			dec := decByName[in.Name]
			needPatch := prevApplied == nil || prevApplied.Priority != dec.Priority || !reflect.DeepEqual(prevApplied.ExcludedModels, dec.ExcludedModels)
			if needPatch {
				prio := dec.Priority
				excl := make([]string, len(dec.ExcludedModels))
				copy(excl, dec.ExcludedModels)
				if err := c.applyPolicy(ctx, membershipRev, CredentialPatch{
					Name:           cred.Name,
					Priority:       &prio,
					ExcludedModels: &excl,
				}); err != nil {
					applyErr = err.Error()
				} else {
					applied = &AppliedPolicy{
						Priority:       dec.Priority,
						ExcludedModels: excl,
						AppliedAt:      now.UTC().Format(time.RFC3339),
					}
					c.mu.Lock()
					if c.membershipRev != membershipRev {
						c.mu.Unlock()
						return nil
					}
					c.ensureRuntimeLocked(in.Name).Applied = applied
					c.mu.Unlock()
					// Re-read the credential's local catalog immediately when exclusions
					// changed so newly un-excluded models confirm in the same pass.
					if prevApplied != nil && !reflect.DeepEqual(prevApplied.ExcludedModels, dec.ExcludedModels) {
						if refreshed, rErr := c.mgmt.Models(ctx, cred.Name); rErr == nil && len(refreshed) > 0 {
							c.mu.Lock()
							if c.membershipRev != membershipRev {
								c.mu.Unlock()
								return nil
							}
							rt := c.ensureRuntimeLocked(in.Name)
							rt.KnownModels = mergeModelLists(rt.KnownModels, refreshed)
							in.Models = append([]string(nil), rt.KnownModels...)
							in.ModelsError = ""
							c.mu.Unlock()
						} else if slices.Contains(prevApplied.ExcludedModels, "*") {
							in.ModelsError = "waiting for the restored model catalog"
						}
					}
				}
			}
		}

		var usageAtStr *string
		if in.UsageAt != nil {
			s := in.UsageAt.UTC().Format(time.RFC3339)
			usageAtStr = &s
		}
		var pausedStr *string
		if pausedUntil != nil && pausedUntil.After(now) {
			s := pausedUntil.UTC().Format(time.RFC3339Nano)
			pausedStr = &s
		}

		statuses = append(statuses, AccountStatus{
			ID:               cred.Name,
			Name:             cred.Name,
			AuthIndex:        cred.AuthIndex,
			RuntimeOnly:      cred.RuntimeOnly,
			Provider:         cred.Provider,
			Email:            cred.Email,
			Models:           in.Models,
			ModelsError:      in.ModelsError,
			Usage:            in.Usage,
			UsageAt:          usageAtStr,
			Stale:            staleFlags[in.Name],
			Reused:           reusedFlags[in.Name],
			Error:            in.Error,
			CheckError:       in.CheckError,
			LoginRejected:    in.LoginRejected,
			RateLimited:      rateLimFlags[in.Name],
			PausedUntil:      pausedStr,
			WebSockets:       cred.WebSockets,
			ProxyUnavailable: cred.ProxyUnavailable,
			Cooldowns:        cred.Cooldowns,
			Applied:          applied,
			ApplyError:       applyErr,
			ResetCredits:     resetCredits[in.Name],
		})
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.accountMu.Lock()
	c.mu.Lock()
	if c.membershipRev != membershipRev {
		c.mu.Unlock()
		c.accountMu.Unlock()
		return nil
	}
	// Prune runtime entries for credentials removed from CLIProxyAPI.
	seenCreds := make(map[string]struct{}, len(creds))
	for _, cred := range creds {
		seenCreds[cred.Name] = struct{}{}
	}
	for name := range c.runtime {
		if _, ok := seenCreds[name]; !ok {
			delete(c.runtime, name)
		}
	}
	completedAt := c.nowFn()
	c.dropBanksLocked(creds, completedAt)
	nowISO := now.UTC().Format(time.RFC3339)
	completedISO := completedAt.UTC().Format(time.RFC3339)
	before := c.snapshot.Accounts
	settingsChangedMidPass := c.settingsRev != settingsRev
	c.snapshot = PoolSnapshot{
		Version:          1,
		Service:          c.serviceName,
		UpdatedAt:        nowISO,
		SettingsRevision: c.settingsRev,
		Settings:         clonePolicySettings(c.settings),
		Health: PoolHealth{
			Enabled:             true,
			InFlight:            false,
			LastAttemptAt:       nowISO,
			LastCompletedAt:     completedISO,
			LastSuccessAt:       completedISO,
			ConsecutiveFailures: 0,
			Stale:               false,
			NextScheduledAt:     c.snapshot.Health.NextScheduledAt,
		},
		Accounts:         statuses,
		ArchivedAccounts: c.archivesLocked(creds),
	}
	c.snapshotAt = now
	c.passFailedAt = time.Time{}
	// An account may have been replaced while a usage request was in flight.
	for name, removed := range c.invalidated {
		if removed {
			c.forgetAccountLocked(name)
		} else {
			c.invalidateLocked(name)
		}
	}
	statuses = c.snapshot.Accounts
	// Manual rules and labels may have changed while collecting. External
	// routes still require agreement with the last confirmed patch.
	for i := range statuses {
		statuses[i].DisplayName = c.metadata.DisplayNames[statuses[i].Name]
	}
	c.recomputeLocked(completedAt)
	if embedded {
		c.initialReady.Store(true)
	}
	statuses = c.snapshot.Accounts
	c.persistStateLocked()
	c.persistRuntimeLocked()
	completedWatches := c.evaluateWatchesLocked(statuses, completedAt)
	watchCb := c.watchCompleted
	leaders := Leaders(c.availabilityLocked(completedAt))
	changes := changesBetween(before, statuses, c.leaders, leaders, ActiveOverrides(c.overrides, completedAt), completedAt)
	c.leaders = leaders
	changedCb, refilledCb := c.poolChanged, c.refilled
	refilled := c.refilledModelsLocked()
	c.mu.Unlock()
	c.accountMu.Unlock()
	c.releaseHeld(ctx, activeCreds)
	if refilledCb != nil && len(refilled) > 0 {
		refilledCb(refilled)
	}
	if kind != checkResets { // That one was asked for by the loop this wakes.
		c.lookAgain()
	}
	if settingsChangedMidPass {
		c.TriggerSync()
	}
	if watchCb != nil {
		for _, wc := range completedWatches {
			watchCb(wc)
		}
	}
	if changedCb != nil && len(changes) > 0 {
		changedCb(changes)
	}
	return nil
}

// Snapshot returns the latest cached PoolSnapshot (zero upstream calls).
func (c *Controller) Snapshot() PoolSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	c.refreshOverridesLocked(now)
	cp := c.snapshot
	cp.Settings = clonePolicySettings(c.snapshot.Settings)
	cp.Accounts = append([]AccountStatus{}, c.snapshot.Accounts...)
	cp.ArchivedAccounts = slices.Clone(c.snapshot.ArchivedAccounts)
	cp.ProviderNames = maps.Clone(c.metadata.ProviderNames)
	for i := range cp.Accounts {
		a := &cp.Accounts[i]
		if a.Usage != nil {
			var at time.Time
			if a.UsageAt != nil {
				at, _ = time.Parse(time.RFC3339, *a.UsageAt)
			}
			a.Stale = a.Stale || !freshReading(&at, now) || expiredUsage(a.Usage, now.UnixMilli())
		}
		if a.Stale || a.Error != "" || a.Usage == nil {
			a.ResetCredits, a.ResetPlan = nil, nil
		} else if info := a.ResetCredits; info != nil && a.Usage.BankedResets > 0 && !currentResetCredits(info, now) {
			a.ResetCredits, a.ResetPlan = &ResetCreditsInfo{CheckedAt: info.CheckedAt, Error: "Reset credit metadata stale"}, nil
		}
	}
	if !c.snapshotAt.IsZero() {
		if now.Sub(c.snapshotAt) > StaleUsageMaxAge {
			cp.Health.Stale = true
		}
	} else if cp.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, cp.UpdatedAt); err == nil && now.Sub(t) > StaleUsageMaxAge {
			cp.Health.Stale = true
		}
	}
	return cp
}

func (c *Controller) historyCutoff(hours int) int64 {
	if hours < 1 {
		hours = 24
	}
	return c.nowFn().Add(-time.Duration(min(hours, 168)) * time.Hour).UnixMilli()
}

// historySegmentsLocked returns the two contiguous parts of the retained ring
// in observation order. The slices are borrowed until c.mu is released. If the
// clock stepped backward, callers must check the cutoff on each point.
func (c *Controller) historySegmentsLocked(cutoff int64) [2][]HistoryPoint {
	start := 0
	if c.histSorted {
		start = sort.Search(c.histCount, func(i int) bool {
			return c.histBuf[(c.histHead+i)%len(c.histBuf)].At >= cutoff
		})
	}
	if start == c.histCount {
		return [2][]HistoryPoint{}
	}
	head := (c.histHead + start) % len(c.histBuf)
	count := c.histCount - start
	first := min(count, len(c.histBuf)-head)
	return [2][]HistoryPoint{c.histBuf[head : head+first], c.histBuf[:count-first]}
}

// History returns recorded observations for one account within the last `hours` (1..168).
func (c *Controller) History(account string, hours int) []HistoryPoint {
	cutoff := c.historyCutoff(hours)
	c.mu.Lock()
	defer c.mu.Unlock()
	segments := c.historySegmentsLocked(cutoff)
	if !c.histSorted {
		// A backward clock step can leave older points inside either segment.
		out := []HistoryPoint{}
		for _, points := range segments {
			for i := range points {
				p := &points[i]
				if p.At >= cutoff && (account == "" || p.Account == account) {
					out = append(out, *p)
				}
			}
		}
		return out
	}
	if account == "" {
		out := make([]HistoryPoint, 0, len(segments[0])+len(segments[1]))
		out = append(out, segments[0]...)
		return append(out, segments[1]...)
	}
	// Allocate only the matching account's observations.
	count := 0
	for _, points := range segments {
		for i := range points {
			if points[i].Account == account {
				count++
			}
		}
	}
	out := make([]HistoryPoint, 0, count)
	if count == 0 {
		return out
	}
	for _, points := range segments {
		for i := range points {
			if points[i].Account == account {
				out = append(out, points[i])
			}
		}
	}
	return out
}

// PreviewPolicy evaluates candidate PolicySettings offline against cached readings.
func (c *Controller) PreviewPolicy(candidate PolicySettings) PolicyPreview {
	snap := c.Snapshot()
	now := c.nowFn()
	inputs := inputsOf(snap.Accounts)
	beforeByName := make(map[string]Decision, len(snap.Accounts))
	for _, a := range snap.Accounts {
		beforeByName[a.Name] = Decision{
			Name:           a.Name,
			Provider:       a.Provider,
			Email:          a.Email,
			State:          a.State,
			Priority:       a.Priority,
			ExcludedModels: a.ExcludedModels,
			Reason:         a.Reason,
			Manual:         a.Manual,
		}
	}
	after := ApplyOverrides(Decide(inputs, candidate, now), c.Overrides(), now)
	changes := []PolicyChange{}
	for _, d := range after {
		b := beforeByName[d.Name]
		if b.Priority != d.Priority || b.State != d.State || !reflect.DeepEqual(b.ExcludedModels, d.ExcludedModels) {
			changes = append(changes, PolicyChange{Account: d.Name, Before: b, After: d})
		}
	}
	return PolicyPreview{
		Settings:  candidate,
		Decisions: after,
		Changes:   changes,
	}
}

// UpdateSettings validates and saves updated PolicySettings with optimistic
// revision checking, then wakes the collector.
func (c *Controller) UpdateSettings(candidate PolicySettings, expectedRevision string) (string, error) {
	if candidate.IntervalSeconds < 30 || candidate.IntervalSeconds > 86400 {
		return "", errors.New("intervalSeconds must be between 30 and 86400")
	}
	if candidate.ResetWindowMinutes < 1 || candidate.ResetWindowMinutes > 1440 {
		return "", errors.New("resetWindowMinutes must be between 1 and 1440")
	}
	if candidate.ResetMinRemainingPercent < 1 || candidate.ResetMinRemainingPercent > 100 {
		return "", errors.New("resetMinRemainingPercent must be between 1 and 100")
	}
	if candidate.BankedResetLeadMinutes == 0 {
		candidate.BankedResetLeadMinutes = DefaultResetLeadMinutes
	}
	if candidate.BankedResetLeadMinutes < DefaultResetLeadMinutes || candidate.BankedResetLeadMinutes > MaxResetLeadMinutes {
		return "", fmt.Errorf("bankedResetLeadMinutes must be between %d and %d", DefaultResetLeadMinutes, MaxResetLeadMinutes)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if expectedRevision != "" && expectedRevision != c.settingsRev {
		return "", fmt.Errorf("settings revision conflict: expected %s, current %s", expectedRevision, c.settingsRev)
	}
	cloned := clonePolicySettings(candidate)
	if err := c.persistSettingsLocked(cloned); err != nil {
		return "", errors.New("unable to save pool settings")
	}
	c.settingsChangedLocked(cloned)
	return c.settingsRev, nil
}

// SetBankedResets switches the automatic use of banked resets. It saves these two settings and
// no others, so that config.yaml goes on deciding what nobody has saved here.
func (c *Controller) SetBankedResets(on bool, leadMinutes int) error {
	if leadMinutes < DefaultResetLeadMinutes || leadMinutes > MaxResetLeadMinutes {
		return fmt.Errorf("bankedResetLeadMinutes must be between %d and %d", DefaultResetLeadMinutes, MaxResetLeadMinutes)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.persistBankedSettingsLocked(on, leadMinutes); err != nil {
		return errors.New("unable to save pool settings")
	}
	next := clonePolicySettings(c.settings)
	next.UseBankedResets, next.BankedResetLeadMinutes = on, leadMinutes
	c.settingsChangedLocked(next)
	return nil
}

func (c *Controller) settingsChangedLocked(cloned PolicySettings) {
	c.settings = cloned
	c.settingsRev = hashSettings(cloned)
	c.snapshot.Settings = clonePolicySettings(cloned)
	c.snapshot.SettingsRevision = c.settingsRev
	if c.embedded {
		c.recomputeLocked(c.nowFn())
	}
	c.persistStateLocked()
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
	c.lookAgain()
}

func (c *Controller) recordPassFailure(now time.Time, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapshot.Health.ConsecutiveFailures++
	c.snapshot.Health.LastCompletedAt = now.UTC().Format(time.RFC3339)
	c.snapshot.Health.Error = err.Error()
	c.snapshot.Health.Stale = true
	c.passFailedAt = now
	for i := range c.snapshot.Accounts {
		c.snapshot.Accounts[i].Stale = true
	}
	c.rebuildAvailIndexLocked()
	c.log.Warn("pool_controller_pass_failed", "err", err, "consecutive", c.snapshot.Health.ConsecutiveFailures)
	c.persistStateLocked()
}

func (c *Controller) ensureRuntimeLocked(name string) *accountRuntimeState {
	rt, ok := c.runtime[name]
	if !ok {
		rt = &accountRuntimeState{}
		c.runtime[name] = rt
	}
	return rt
}

func (c *Controller) setHistoryLocked(pts []HistoryPoint) {
	if len(pts) > maxHistoryPoints {
		pts = pts[len(pts)-maxHistoryPoints:]
	}
	if len(pts) == 0 {
		c.histBuf = nil
		c.histHead = 0
		c.histCount = 0
		c.histSorted = true
		return
	}
	c.histBuf = pts
	c.histHead = 0
	c.histCount = len(pts)
	sorted := true
	for i := 1; i < len(pts); i++ {
		if pts[i].At < pts[i-1].At {
			sorted = false
			break
		}
	}
	c.histSorted = sorted
}

func (c *Controller) appendHistoryLocked(name string, prov Provider, u *Usage, now time.Time) {
	if since := now.Sub(c.histThinned); since >= thinEvery || since < 0 {
		c.thinHistoryLocked(now)
	}
	atMs := now.UnixMilli()
	pt := HistoryPoint{
		Account:  name,
		Provider: prov,
		At:       atMs,
		Scoped:   u.Scoped,
	}
	if session := sharedWindow(u, "session"); session != nil {
		pt.SessionUsed = new(session.UsedPercent)
		pt.SessionRst = session.ResetsAt
	}
	if weekly := sharedWindow(u, "weekly"); weekly != nil {
		pt.WeeklyUsed = new(weekly.UsedPercent)
		pt.WeeklyRst = weekly.ResetsAt
	}
	if u.Credits != nil && u.Credits.Balance != nil {
		pt.CreditBal = new(*u.Credits.Balance)
	}
	if len(u.Windows) > 0 && u.Windows[0].Kind != "model" {
		pt.Windows = u.Windows
		if prov == ProviderAntigravity {
			// Shared windows already record usage. Only keep model-specific
			// constraints here, without copying every model on every sample.
			pt.Scoped = nil
			for _, sc := range u.Scoped {
				if sc.UsedPercent >= FullPercent {
					pt.Scoped = append(pt.Scoped, sc)
				}
			}
		}
	}
	c.historyDirty = true
	cutoff := now.Add(-historyRetention).UnixMilli()

	// Check monotonicity against the newest recorded point.
	if c.histSorted && c.histCount > 0 {
		lastIdx := c.histHead + c.histCount - 1
		if lastIdx >= len(c.histBuf) {
			lastIdx -= len(c.histBuf)
		}
		if atMs < c.histBuf[lastIdx].At {
			c.histSorted = false
		}
	}

	if c.histSorted {
		// Evict expired points from the front in O(1) amortized time.
		bufLen := len(c.histBuf)
		for c.histCount > 0 && c.histBuf[c.histHead].At < cutoff {
			c.histBuf[c.histHead] = HistoryPoint{}
			c.histHead++
			if c.histHead == bufLen {
				c.histHead = 0
			}
			c.histCount--
		}
		if c.histCount == 0 {
			c.histHead = 0
		}
		// Append into ring buffer, growing lazily up to maxHistoryPoints.
		if c.histCount == len(c.histBuf) {
			if len(c.histBuf) < maxHistoryPoints {
				newCap := len(c.histBuf) * 2
				if newCap < 256 {
					newCap = 256
				}
				if newCap > maxHistoryPoints {
					newCap = maxHistoryPoints
				}
				next := make([]HistoryPoint, newCap)
				if c.histCount > 0 {
					first := c.histCount
					if c.histHead+first > len(c.histBuf) {
						first = len(c.histBuf) - c.histHead
					}
					copy(next, c.histBuf[c.histHead:c.histHead+first])
					if c.histCount > first {
						copy(next[first:], c.histBuf[:c.histCount-first])
					}
				}
				c.histBuf = next
				c.histHead = 0
			} else {
				// Ring is at maxHistoryPoints: overwrite oldest slot.
				c.histBuf[c.histHead] = pt
				c.histHead++
				if c.histHead == maxHistoryPoints {
					c.histHead = 0
				}
				return
			}
		}
		tail := c.histHead + c.histCount
		if tail >= len(c.histBuf) {
			tail -= len(c.histBuf)
		}
		c.histBuf[tail] = pt
		c.histCount++
		return
	}

	// Non-monotonic fallback: linearize, filter by retention, and keep newest maxHistoryPoints.
	linear := c.historySliceCopyLocked(c.histCount + 1)
	linear = append(linear, pt)
	keep := 0
	for i := range linear {
		if linear[i].At >= cutoff {
			linear[keep] = linear[i]
			keep++
		}
	}
	linear = linear[:keep]
	if len(linear) > maxHistoryPoints {
		linear = linear[len(linear)-maxHistoryPoints:]
	}
	c.setHistoryLocked(linear)
}

func (c *Controller) historySliceCopyLocked(capHint int) []HistoryPoint {
	if capHint < c.histCount {
		capHint = c.histCount
	}
	out := make([]HistoryPoint, c.histCount, capHint)
	if c.histCount == 0 {
		return out
	}
	bufLen := len(c.histBuf)
	first := c.histCount
	if c.histHead+first > bufLen {
		first = bufLen - c.histHead
	}
	copy(out, c.histBuf[c.histHead:c.histHead+first])
	if c.histCount > first {
		copy(out[first:], c.histBuf[:c.histCount-first])
	}
	return out
}

// Only absence means fresh state. Never silently discard a saved pause,
// archive or credit restriction when the file is unreadable.
func readPoolFile(dir, name string, dst any) error {
	raw, err := statefile.Read(filepath.Join(dir, name), 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || json.Unmarshal(raw, dst) != nil {
		return fmt.Errorf("check %s contents, owner and permissions", name)
	}
	return nil
}

func (c *Controller) loadStateLocked() error {
	dir := filepath.Join(c.stateDir, "state")
	var saved PoolSnapshot
	if err := readPoolFile(dir, "status.json", &saved); err != nil {
		return err
	}
	if len(saved.Accounts) > 0 || len(saved.ArchivedAccounts) > 0 {
		saved.Service = c.serviceName
		// Never inherit a stuck InFlight flag from a prior crash, and keep
		// current config settings until settings.json explicitly overrides them.
		saved.Health.InFlight = false
		saved.Health.Enabled = c.mgmt != nil
		saved.Settings = clonePolicySettings(c.settings)
		saved.SettingsRevision = c.settingsRev
		c.snapshot = saved
		if saved.UpdatedAt != "" {
			if t, err := time.Parse(time.RFC3339, saved.UpdatedAt); err == nil {
				c.snapshotAt = t
			}
		}
		for _, a := range saved.Accounts {
			rt := c.ensureRuntimeLocked(a.Name)
			if a.Usage != nil && !a.LoginRejected && !a.Stale {
				rt.LastUsage = a.Usage
				if a.UsageAt != nil {
					if t, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
						rt.LastUsageAt = &t
					}
				}
			}
			rt.LoginRejected = a.LoginRejected
			rt.RateLimited = a.RateLimited
			rt.LastError = cmp.Or(a.Error, a.CheckError)
			rt.Transient = a.Error == "" && a.CheckError != ""
			if len(a.Models) > 0 {
				rt.KnownModels = mergeModelLists(rt.KnownModels, a.Models)
			}
			if a.Applied != nil {
				rt.Applied = a.Applied
			}
		}
	}
	var hist []HistoryPoint
	if err := readPoolFile(dir, "history.json", &hist); err != nil {
		return err
	}
	c.setHistoryLocked(hist)
	c.thinHistoryLocked(c.nowFn())
	if err := readPoolFile(dir, "overrides.json", &c.overrides); err != nil {
		return err
	}
	return c.loadDurableExtensionsLocked()
}

func (c *Controller) ensureStateDirLocked() (string, bool) {
	if c.stateDir == "" {
		return "", false
	}
	dir := filepath.Join(c.stateDir, "state")
	if !c.stateDirReady {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", false
		}
		c.stateDirReady = true
	}
	return dir, true
}

func (c *Controller) persistOverridesLocked() error {
	if c.stateDir == "" {
		return nil
	}
	dir, ok := c.ensureStateDirLocked()
	b, err := json.MarshalIndent(c.overrides, "", "  ")
	if !ok || err != nil || writePoolAtomic(filepath.Join(dir, "overrides.json"), b) != nil {
		return errors.New("unable to save manual routing rules")
	}
	return nil
}

// Overrides returns the manual routing rules still in force.
func (c *Controller) Overrides() []Override {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ActiveOverrides(c.overrides, c.nowFn())
}

// OnOverrideEnded registers a listener for rules that end by themselves.
func (c *Controller) OnOverrideEnded(fn func(Override)) {
	c.mu.Lock()
	c.overrideEnded = fn
	c.mu.Unlock()
}

// SetOverrides replaces the manual routing rules and saves them. The decisions are redone
// over the last readings straight away, so every reader sees the change at once; the
// collector is then woken to apply it upstream.
func (c *Controller) SetOverrides(next []Override) error {
	return c.replaceOverrides(nil, next, false)
}

var ErrOverridesChanged = errors.New("routing rules changed, refresh and try again")

// CompareAndSetOverrides prevents simultaneous control listeners from silently
// restoring a pin or dropping a pause added during a read-modify-write.
func (c *Controller) CompareAndSetOverrides(previous, next []Override) error {
	return c.replaceOverrides(previous, next, true)
}

func (c *Controller) replaceOverrides(previous, next []Override, compare bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.nowFn()
	if compare && !slices.Equal(previous, ActiveOverrides(c.overrides, now)) {
		return ErrOverridesChanged
	}
	for _, rule := range next {
		if _, archived := c.metadata.Archives[rule.Account]; archived {
			return ErrOverridesChanged
		}
	}
	old := c.overrides
	c.overrides = ActiveOverrides(next, now)
	if err := c.persistOverridesLocked(); err != nil {
		c.overrides = old
		return err
	}
	c.recomputeLocked(now)
	c.persistStateLocked()
	c.TriggerSync()
	c.lookAgain()
	return nil
}

// inputsOf rebuilds the decision inputs from the accounts of a snapshot.
func inputsOf(accounts []AccountStatus) []AccountInput {
	inputs := make([]AccountInput, 0, len(accounts))
	for _, a := range accounts {
		var usageAt *time.Time
		if a.UsageAt != nil {
			if t, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
				usageAt = &t
			}
		}
		usage := a.Usage
		if a.Stale || usageAt == nil {
			usage = nil
		}
		inputs = append(inputs, AccountInput{
			Name:          a.Name,
			DisplayName:   a.DisplayName,
			Provider:      a.Provider,
			Email:         a.Email,
			Models:        a.Models,
			ModelsError:   a.ModelsError,
			Applied:       a.Applied,
			Usage:         usage,
			UsageAt:       usageAt,
			ResetCredits:  a.ResetCredits,
			Error:         a.Error,
			CheckError:    a.CheckError,
			LoginRejected: a.LoginRejected,
		})
	}
	return inputs
}

// liveOverrides drops the rules whose time is up, reports each one, and returns the rest.
func (c *Controller) liveOverrides(now time.Time) []Override {
	c.mu.Lock()
	kept, ended := DropOverrides(c.overrides, func(o Override) bool { return o.Expired(now) })
	if len(ended) > 0 {
		c.overrides = kept
		c.persistOverridesLocked()
	}
	notify := c.overrideEnded
	out := append([]Override(nil), kept...)
	c.mu.Unlock()
	if notify != nil {
		for _, o := range ended {
			notify(o)
		}
	}
	return out
}

func (c *Controller) persistStateLocked() {
	dir, ok := c.ensureStateDirLocked()
	if !ok {
		return
	}
	if b, err := json.MarshalIndent(c.snapshot, "", "  "); err == nil {
		_ = writePoolAtomic(filepath.Join(dir, "status.json"), b)
	}
	if c.historyDirty {
		var toMarshal []HistoryPoint
		switch {
		case c.histCount == 0:
			toMarshal = []HistoryPoint{}
		case c.histHead+c.histCount <= len(c.histBuf):
			toMarshal = c.histBuf[c.histHead : c.histHead+c.histCount]
		default:
			toMarshal = c.historySliceCopyLocked(c.histCount)
		}
		if b, err := json.Marshal(toMarshal); err == nil {
			if err := writePoolAtomic(filepath.Join(dir, "history.json"), b); err == nil {
				c.historyDirty = false
			}
		}
	}
}

func writePoolAtomic(target string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(target), ".conduit-state-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func expBackoff(base time.Duration, failures int) time.Duration {
	if failures <= 1 {
		return base
	}
	shift := failures - 1
	if shift > 6 {
		shift = 6
	}
	d := base << shift
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

func mergeModelLists(existing, fresh []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(fresh))
	for _, m := range existing {
		seen[m] = struct{}{}
	}
	for _, m := range fresh {
		seen[m] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func clonePolicySettings(s PolicySettings) PolicySettings {
	cp := s
	cp.CodexCreditModels = append([]string{}, s.CodexCreditModels...)
	return cp
}

func hashSettings(s PolicySettings) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func (c *Controller) recomputeLocked(now time.Time) {
	accounts := make([]AccountStatus, len(c.snapshot.Accounts))
	copy(accounts, c.snapshot.Accounts)
	banks := make([]*resetBank, len(accounts))
	for i := range accounts {
		if b := c.bankOfLocked(c.runtime[accounts[i].Name], now); b != nil && accounts[i].Provider == ProviderCodex {
			banks[i], accounts[i].LastReset, accounts[i].ResetCredits = b, b.Last, b.unspent(accounts[i].ResetCredits)
		}
		// The rules for credits, and with them what counts as used up, may have changed.
		name := accounts[i].Name
		spends := slices.ContainsFunc(ActiveOverrides(c.overrides, now), func(o Override) bool {
			return o.Kind == OverridePin && o.Account == name && o.AllowCredits
		})
		accounts[i].Usage = countStop(accounts[i].Usage, catalogOf(accounts[i].Models, accounts[i].ModelsError), spends, c.settings)
	}
	decisions := ApplyOverrides(Decide(inputsOf(accounts), c.settings, now), c.overrides, now)
	byName := make(map[string]Decision, len(decisions))
	for _, d := range decisions {
		byName[d.Name] = d
	}
	for i := range accounts {
		if d, ok := byName[accounts[i].Name]; ok {
			accounts[i].State = d.State
			accounts[i].Priority = d.Priority
			accounts[i].ExcludedModels = d.ExcludedModels
			accounts[i].Reason = d.Reason
			accounts[i].Manual = d.Manual
			accounts[i].ResetPlan = d.ResetPlan
			if b := banks[i]; b != nil && d.ResetPlan != nil {
				if d.ResetPlan.Due(now) && b.settles(d.ResetPlan.ID, b.lastMinutes(c.settings, now), accounts[i].Usage, now) {
					accounts[i].ResetPlan = d.ResetPlan.settling()
				}
				b.doubt = accounts[i].ResetPlan.Doubt
			}
		}
	}
	c.snapshot.Accounts = accounts
	c.rebuildAvailIndexLocked()
}
