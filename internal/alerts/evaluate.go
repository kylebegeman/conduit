// Package alerts evaluates notification rules against Conduit's cached readings.
package alerts

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Rule describes one condition and its delivery preferences.
type Rule struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Enabled         bool     `json:"enabled"`
	Kind            string   `json:"kind"`
	Provider        string   `json:"provider"`
	Account         string   `json:"account"`
	Pinned          bool     `json:"pinned"`
	Threshold       float64  `json:"threshold"`
	CooldownMinutes int      `json:"cooldownMinutes"`
	Recovery        bool     `json:"recovery"`
	Desktop         bool     `json:"desktop"`
	Webhooks        []string `json:"webhooks"`
	QuietStart      string   `json:"quietStart,omitempty"`
	QuietEnd        string   `json:"quietEnd,omitempty"`
}

// Observation is one subject's current condition. An unknown observation
// provides no evidence for either an alert or a recovery.
type Observation struct {
	Provider string
	Account  string
	Known    bool
	Active   bool
	Value    *float64
}

type conditionScope int

const (
	perAccount conditionScope = iota
	codexAccount
	perProvider
	global
)

var conditionSpecs = map[string]struct {
	scope conditionScope
	max   float64 // zero for conditions without a threshold
}{
	"low_credits":         {codexAccount, 1e9},
	"depletion":           {codexAccount, 1440},
	"weekly_usage":        {perAccount, 100},
	"session_usage":       {perAccount, 100},
	"reset_available":     {codexAccount, 0},
	"reset_expiring":      {codexAccount, 8760},
	"reset_confirmed":     {perAccount, 0},
	"account_unavailable": {perAccount, 0},
	"pool_exhausted":      {perProvider, 0},
	"credit_spend":        {codexAccount, 0},
	"stale_pool":          {global, 0},
	"error_rate":          {global, 100},
}

func validateCondition(r Rule) error {
	spec, ok := conditionSpecs[r.Kind]
	if !ok {
		return errors.New("unknown alert condition")
	}
	if r.Provider != "" && !pool.IsValidProvider(r.Provider) {
		return errors.New("unknown alert provider")
	}
	if r.Account != strings.TrimSpace(r.Account) || strings.IndexFunc(r.Account, unicode.IsControl) >= 0 {
		return errors.New("invalid alert account")
	}
	if r.Account != "" && r.Pinned {
		return errors.New("choose an account or the current pin")
	}
	switch spec.scope {
	case codexAccount:
		if r.Provider != "" && r.Provider != string(pool.ProviderCodex) {
			return errors.New("this condition requires Codex")
		}
	case perProvider:
		if r.Account != "" || r.Pinned {
			return errors.New("pool exhaustion only supports provider scope")
		}
	case global:
		if r.Provider != "" || r.Account != "" || r.Pinned {
			return errors.New("global conditions cannot have a scope")
		}
	}
	if spec.max == 0 {
		if r.Threshold != 0 {
			return errors.New("this condition has no threshold")
		}
	} else if !(r.Threshold > 0 && r.Threshold <= spec.max) {
		return errors.New("alert threshold out of range")
	}
	return nil
}

// Evaluate reads only its arguments. The caller controls which rules are
// enabled and tracks transitions, cooldowns and delivery.
func Evaluate(r Rule, snap pool.PoolSnapshot, history []pool.HistoryPoint, traffic []telemetry.RequestRecord, now time.Time) []Observation {
	ctx := newEvalContext(snap, history, traffic, now)
	return ctx.evaluate(r)
}

type accountHistoryKey struct {
	provider pool.Provider
	account  string
}

type cachedUsageTime struct {
	at time.Time
	ok bool
}

// evalContext shares parsed timestamps, 1h history slices, pool availability,
// and traffic error counts across all enabled rules evaluated in one Observe pass.
type evalContext struct {
	snap    pool.PoolSnapshot
	history []pool.HistoryPoint
	traffic []telemetry.RequestRecord
	now     time.Time

	healthChecked bool
	health        Observation

	usageReady bool
	usageTimes []cachedUsageTime

	recentReady   bool
	recentByAcct  map[accountHistoryKey][]*pool.HistoryPoint
	tailReady     []bool
	tailByAcctIdx [][]*pool.HistoryPoint

	availReady bool
	availByID  map[string]pool.ModelAvailability

	errRateReady bool
	errTotal     int
	errFailed    int
}

func newEvalContext(snap pool.PoolSnapshot, history []pool.HistoryPoint, traffic []telemetry.RequestRecord, now time.Time) *evalContext {
	return &evalContext{
		snap:    snap,
		history: history,
		traffic: traffic,
		now:     now,
	}
}

func (c *evalContext) staleHealth() Observation {
	if !c.healthChecked {
		c.health = stalePool(c.snap, c.now)
		c.healthChecked = true
	}
	return c.health
}

func (c *evalContext) accountUsageTime(idx int) (time.Time, bool) {
	if !c.usageReady {
		c.usageTimes = make([]cachedUsageTime, len(c.snap.Accounts))
		for i := range c.snap.Accounts {
			at, ok := usageTime(&c.snap.Accounts[i], c.now)
			c.usageTimes[i] = cachedUsageTime{at: at, ok: ok}
		}
		c.usageReady = true
	}
	u := c.usageTimes[idx]
	return u.at, u.ok
}

func (c *evalContext) recentPointsFor(idx int, a *pool.AccountStatus, at time.Time) []*pool.HistoryPoint {
	if !c.recentReady {
		c.recentReady = true
		c.tailReady = make([]bool, len(c.snap.Accounts))
		c.tailByAcctIdx = make([][]*pool.HistoryPoint, len(c.snap.Accounts))
		start, end := c.now.Add(-time.Hour).UnixMilli(), c.now.UnixMilli()
		c.recentByAcct = make(map[accountHistoryKey][]*pool.HistoryPoint, len(c.snap.Accounts))
		for i := range c.history {
			p := &c.history[i]
			if p.At >= start && p.At <= end {
				key := accountHistoryKey{provider: p.Provider, account: p.Account}
				c.recentByAcct[key] = append(c.recentByAcct[key], p)
			}
		}
	}
	if c.tailReady[idx] {
		return c.tailByAcctIdx[idx]
	}
	c.tailReady[idx] = true
	raw := c.recentByAcct[accountHistoryKey{provider: a.Provider, account: a.Name}]
	tail := recentTail(raw, at, c.now, readingGap(c.snap.Settings.IntervalSeconds))
	c.tailByAcctIdx[idx] = tail
	return tail
}

func (c *evalContext) availabilityMap() map[string]pool.ModelAvailability {
	if !c.availReady {
		c.availReady = true
		avail := pool.ComputeAvailability(c.snap.Accounts, c.now)
		c.availByID = make(map[string]pool.ModelAvailability, len(avail))
		for _, m := range avail {
			c.availByID[m.ID] = m
		}
	}
	return c.availByID
}

func (c *evalContext) errorCounts() (total, failed int) {
	if !c.errRateReady {
		c.errRateReady = true
		for i := range c.traffic {
			rec := &c.traffic[i]
			// Count final upstream outcomes once, excluding local refusals and
			// client disconnects even if the request had one or more attempts.
			if rec.Status != "success" && rec.Status != "failed" {
				continue
			}
			at, err := time.Parse(time.RFC3339, rec.CompletedAt)
			if err != nil || at.After(c.now) || c.now.Sub(at) > 5*time.Minute {
				continue
			}
			c.errTotal++
			if rec.Status == "failed" {
				c.errFailed++
			}
		}
	}
	return c.errTotal, c.errFailed
}

func (c *evalContext) evaluate(r Rule) []Observation {
	if validateCondition(r) != nil {
		return nil
	}
	if r.Kind == "error_rate" {
		total, failed := c.errorCounts()
		if total < 10 {
			return []Observation{{}}
		}
		rate := 100 * float64(failed) / float64(total)
		return []Observation{{Known: true, Active: rate >= r.Threshold, Value: &rate}}
	}
	health := c.staleHealth()
	if r.Kind == "stale_pool" {
		return []Observation{health}
	}
	fresh := health.Known && !health.Active
	if r.Kind == "pool_exhausted" {
		return c.poolExhaustion(r.Provider, fresh)
	}
	if conditionSpecs[r.Kind].scope == codexAccount {
		r.Provider = string(pool.ProviderCodex)
	}
	var out []Observation
	for i := range c.snap.Accounts {
		a := &c.snap.Accounts[i]
		if !pool.IsValidProvider(string(a.Provider)) || r.Provider != "" && r.Provider != string(a.Provider) ||
			r.Account != "" && r.Account != a.Name || r.Pinned && (a.Manual == nil || a.Manual.Kind != "pinned") {
			continue
		}
		var o Observation
		if fresh && !a.Stale {
			o = c.accountCondition(r, i, a)
		}
		o.Provider, o.Account = string(a.Provider), a.Name
		if out == nil {
			out = make([]Observation, 0, len(c.snap.Accounts)-i)
		}
		out = append(out, o)
	}
	return out
}

func stalePool(snap pool.PoolSnapshot, now time.Time) Observation {
	h := snap.Health
	if h.Stale || h.Error != "" || h.ConsecutiveFailures > 0 {
		return Observation{Known: true, Active: true}
	}
	updated := snap.UpdatedAt
	if updated == "" {
		updated = h.LastSuccessAt
	}
	at, err := time.Parse(time.RFC3339, updated)
	if err != nil || at.After(now) {
		// In particular, startup before the first completed pass is unknown.
		return Observation{}
	}
	return Observation{Known: true, Active: now.Sub(at) > pool.StaleUsageMaxAge}
}

// AccountStatus.UsageAt ages independently of the controller's last pass.
func usageTime(a *pool.AccountStatus, now time.Time) (time.Time, bool) {
	if a.Stale || a.Error != "" || a.LoginRejected || a.State == pool.StateSignedOut || a.State == pool.StateUnknown ||
		a.UsageAt == nil || a.Usage == nil || a.Usage.Provider != a.Provider {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, *a.UsageAt)
	if err != nil || at.After(now) || now.Sub(at) > pool.StaleUsageMaxAge {
		return time.Time{}, false
	}
	for _, w := range []*pool.UsageWindow{a.Usage.Session, a.Usage.Weekly} {
		if w != nil && w.ResetsAt != nil && *w.ResetsAt <= now.UnixMilli() {
			return time.Time{}, false
		}
	}
	return at, true
}

func (c *evalContext) accountCondition(r Rule, idx int, a *pool.AccountStatus) Observation {
	now := c.now
	// A rejected login usually has no usage reading at all.
	if r.Kind == "account_unavailable" && (a.LoginRejected || a.State == pool.StateSignedOut || a.ProxyUnavailable) {
		return Observation{Known: true, Active: true}
	}
	at, ok := c.accountUsageTime(idx)
	if !ok {
		return Observation{}
	}
	u := a.Usage
	if u.ResetCountUnknown && (r.Kind == "reset_available" || r.Kind == "reset_expiring") {
		return Observation{}
	}
	switch r.Kind {
	case "account_unavailable":
		return Observation{Known: true}
	case "weekly_usage", "session_usage":
		used, ok := usedPercent(u, strings.TrimSuffix(r.Kind, "_usage"), at, now)
		if !ok {
			return Observation{}
		}
		return Observation{Known: true, Active: used >= r.Threshold, Value: &used}
	case "reset_available":
		if u.BankedResets < 0 {
			return Observation{}
		}
		count := float64(u.BankedResets)
		return Observation{Known: true, Active: count > 0, Value: &count}
	case "reset_expiring":
		return resetExpiry(a, now, r.Threshold)
	case "reset_confirmed":
		used, ok := usedPercent(u, "weekly", at, now)
		if !ok {
			return Observation{}
		}
		return weeklyRefill(c.recentPointsFor(idx, a, at), used)
	case "low_credits", "credit_spend", "depletion":
		if u.Credits == nil || u.Credits.Unlimited || !validBalance(u.Credits.Balance) {
			return Observation{}
		}
		balance := *u.Credits.Balance
		if r.Kind == "low_credits" {
			return Observation{Known: true, Active: balance <= r.Threshold, Value: &balance}
		}
		points := c.recentPointsFor(idx, a, at)
		if len(points) < 2 {
			return Observation{}
		}
		prev, last := points[len(points)-2], points[len(points)-1]
		if !validBalance(prev.CreditBal) || last.CreditBal == nil || *last.CreditBal != balance {
			return Observation{}
		}
		if r.Kind == "credit_spend" {
			spent := max(0, *prev.CreditBal-balance)
			return Observation{Known: true, Active: spent > 0, Value: &spent}
		}
		// Positive evidence of a refill or a sustained pause in spending
		// resolves the forecast. One flat reading can just be reporting lag.
		if balance > *prev.CreditBal || (u.Weekly != nil && weeklyRefill(points, u.Weekly.UsedPercent).Active) || stoppedSpending(points, balance) {
			return Observation{Known: true}
		}
		return depletion(points, r.Threshold)
	}
	return Observation{}
}

func stoppedSpending(points []*pool.HistoryPoint, balance float64) bool {
	if balance == 0 || len(points) < 3 {
		return false
	}
	end := points[len(points)-1].At
	for i := len(points) - 2; i >= 0; i-- {
		p := points[i]
		if !validBalance(p.CreditBal) || *p.CreditBal != balance {
			return false
		}
		if i <= len(points)-3 && end-p.At >= (5*time.Minute).Milliseconds() {
			return true
		}
	}
	return false
}

func validPercent(v float64) bool { return v >= 0 && v <= 100 }

func validBalance(v *float64) bool { return v != nil && *v >= 0 && !math.IsInf(*v, 0) }

// Match the controller's per-kind summary for multi-window providers. A
// monthly subscription or a model-only bucket is not a weekly allowance.
func usedPercent(u *pool.Usage, kind string, at, now time.Time) (float64, bool) {
	if u.Provider == pool.ProviderAntigravity || u.Provider == pool.ProviderXAI {
		worst := -1.0
		for _, w := range u.Windows {
			if w.Kind != kind {
				continue
			}
			if !validPercent(w.UsedPercent) || w.StartsAt != nil && *w.StartsAt > at.UnixMilli() ||
				w.ResetsAt != nil && *w.ResetsAt <= now.UnixMilli() {
				return 0, false
			}
			worst = max(worst, w.UsedPercent)
		}
		return worst, worst >= 0
	}
	w := u.Weekly
	if kind == "session" {
		w = u.Session
	}
	if w == nil {
		return 0, false
	}
	return w.UsedPercent, validPercent(w.UsedPercent)
}

func resetExpiry(a *pool.AccountStatus, now time.Time, threshold float64) Observation {
	count, info := a.Usage.BankedResets, a.ResetCredits
	if count == 0 && (info == nil || info.AvailableCount == 0) {
		return Observation{Known: true}
	}
	if info == nil || info.Error != "" || info.AvailableCount < 1 || info.AvailableCount > count {
		return Observation{}
	}
	// Trusted for as long as a usage reading, as the controller does.
	checked, err := time.Parse(time.RFC3339, info.CheckedAt)
	if err != nil || checked.After(now) || now.Sub(checked) > pool.StaleUsageMaxAge {
		return Observation{}
	}
	// The list can leave some out, those that the plan cannot use for one. Nobody knows when they
	// end, so then only an end that is near says something.
	whole := info.AvailableCount == count
	if info.NextExpiresAt == "" && len(info.Resets) > 0 {
		return Observation{Known: whole} // None of them expires.
	}
	expires, err := time.Parse(time.RFC3339, info.NextExpiresAt)
	if err != nil || !expires.After(now) {
		return Observation{}
	}
	hours := expires.Sub(now).Hours()
	if hours > threshold && !whole {
		return Observation{}
	}
	return Observation{Known: true, Active: hours <= threshold, Value: &hours}
}

// Readings further apart than this say nothing about the time between them. A gateway that
// checks less often gets more, so that one missed check is no gap yet. The dashboard's
// forecast uses the same rule (gapFor in web/src/capacity.ts).
func readingGap(intervalSeconds int) time.Duration {
	return max(15*time.Minute, time.Duration(intervalSeconds)*time.Second*5/2)
}

// recentTail extracts the uninterrupted tail from an account's 1h history
// points (never mutating caller's history slice). The snapshot rounds UsageAt
// down to seconds, while history stores ms.
func recentTail(points []*pool.HistoryPoint, at, now time.Time, maxGap time.Duration) []*pool.HistoryPoint {
	if len(points) < 2 {
		return nil
	}
	// Sort a local slice of pointers (caller's history slice is untouched).
	slices.SortFunc(points, func(x, y *pool.HistoryPoint) int { return cmp.Compare(x.At, y.At) })
	end := now.UnixMilli()
	last := points[len(points)-1]
	if last.At/1000 != at.Unix() || end-last.At > maxGap.Milliseconds() {
		return nil
	}
	for i := len(points) - 1; i > 0; i-- {
		gap := points[i].At - points[i-1].At
		if gap == 0 {
			// Conflicting observations at one timestamp cannot establish order.
			return points[i+1:]
		}
		if gap > maxGap.Milliseconds() {
			return points[i:]
		}
	}
	return points
}

// Manual resets can precede the scheduled date. Only the newest pair can
// signal a refill, never a countdown or an earlier edge.
func weeklyRefill(points []*pool.HistoryPoint, used float64) Observation {
	if len(points) < 2 {
		return Observation{}
	}
	prev, last := points[len(points)-2], points[len(points)-1]
	if last.WeeklyUsed == nil || *last.WeeklyUsed != used || prev.WeeklyUsed == nil || !validPercent(*prev.WeeklyUsed) ||
		prev.WeeklyRst != nil && *prev.WeeklyRst <= prev.At || last.WeeklyRst != nil && *last.WeeklyRst <= last.At {
		return Observation{}
	}
	// A provider dropping its most-used model family from the response
	// can lower the summary without refilling any allowance.
	for _, w := range prev.Windows {
		if w.Kind != "weekly" || w.UsedPercent != *prev.WeeklyUsed {
			continue
		}
		found := false
		for _, next := range last.Windows {
			if next.Kind == w.Kind && next.ID == w.ID {
				found = true
				break
			}
		}
		if !found {
			return Observation{}
		}
	}
	return Observation{Known: true, Active: *prev.WeeklyUsed-used >= 50}
}

func sameWindow(before, after *int64, at int64) bool {
	if before == nil || after == nil {
		return before == after
	}
	return *before == *after && *before > at
}

func refilled(before, after *float64) bool {
	return before != nil && after != nil && *before > *after
}

func fullWeek(p *pool.HistoryPoint) bool {
	return p.WeeklyUsed != nil && *p.WeeklyUsed == pool.FullPercent
}

// Project from the most recent continuous decline only. A single charge,
// even a large one, does not establish a sustained rate.
func depletion(points []*pool.HistoryPoint, threshold float64) Observation {
	last := points[len(points)-1]
	first := last
	drops := 0
	for i := len(points) - 2; i >= 0; i-- {
		p := points[i]
		// When weekly allowance is exhausted a session reset can't return
		// Codex to plan usage. Only a weekly refill breaks that trend.
		sessionMatters := !fullWeek(p) || !fullWeek(first)
		if !validBalance(p.CreditBal) || *p.CreditBal <= *first.CreditBal ||
			!sameWindow(p.WeeklyRst, first.WeeklyRst, first.At) || refilled(p.WeeklyUsed, first.WeeklyUsed) ||
			sessionMatters && (!sameWindow(p.SessionRst, first.SessionRst, first.At) || refilled(p.SessionUsed, first.SessionUsed)) {
			break
		}
		drops++
		first = p
	}
	span := float64(last.At-first.At) / 60_000
	if drops < 2 || span < 5 {
		return Observation{}
	}
	minutes := *last.CreditBal / (*first.CreditBal - *last.CreditBal) * span
	if math.IsInf(minutes, 0) {
		return Observation{}
	}
	beforeDepletion := func(reset *int64) bool {
		return reset != nil && minutes >= float64(*reset-last.At)/60_000
	}
	if beforeDepletion(last.WeeklyRst) || (!fullWeek(last) && beforeDepletion(last.SessionRst)) {
		return Observation{}
	}
	return Observation{Known: true, Active: minutes <= threshold, Value: &minutes}
}

func (c *evalContext) poolExhaustion(provider string, fresh bool) []Observation {
	// Use the routing engine's catalog, exclusions, cooldowns and credit
	// eligibility. A confirmed route settles the question even when another
	// account is stale. Without one, every potential route must be accounted for.
	var models map[string]pool.ModelAvailability
	if fresh {
		models = c.availabilityMap()
	}
	type routes struct{ eligible, uncertain bool }
	byProvider := make(map[pool.Provider]routes, 4)
	var out []Observation
	for i := range c.snap.Accounts {
		a := &c.snap.Accounts[i]
		if !pool.IsValidProvider(string(a.Provider)) || provider != "" && provider != string(a.Provider) {
			continue
		}
		state, seen := byProvider[a.Provider]
		if !seen {
			out = append(out, Observation{Provider: string(a.Provider)})
		}
		if a.Stale || !fresh {
			state.uncertain = true
		} else if a.State != pool.StateSignedOut && !a.LoginRejected {
			_, current := c.accountUsageTime(i)
			if !current || a.ModelsError != "" || a.ApplyError != "" || a.ProxyUnavailable ||
				len(a.Models) == 0 && a.State != pool.StateExhausted && a.State != pool.StateSessionLimited {
				state.uncertain = true
			}
			for _, id := range a.Models {
				m, found := models[id]
				if !found || m.State == "unknown" {
					state.uncertain = true
				} else if m.Provider == a.Provider && (m.EligibleCount > 0 || m.CreditCount > 0) {
					state.eligible = true
				}
			}
		}
		byProvider[a.Provider] = state
	}
	for i := range out {
		state := byProvider[pool.Provider(out[i].Provider)]
		out[i].Known = state.eligible || !state.uncertain
		out[i].Active = out[i].Known && !state.eligible
	}
	return out
}
