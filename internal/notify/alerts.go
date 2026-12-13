package notify

import (
	"slices"
	"strconv"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// Desktop notifications can appear on a locked screen. Keep all text static,
// even for strings such as model IDs that normally look harmless.
const (
	stalePool   = "Pool updates are stale or failing. Check Conduit before relying on saved availability."
	freshPool   = "Conduit is receiving fresh pool updates again."
	login       = "An account needs a new sign-in. Open Conduit to reconnect it."
	staleUsage  = "Account usage readings are stale. Check sign-in and connectivity in Conduit."
	freshUsage  = "Fresh account usage readings are available again."
	paidRisk    = "Paid extra usage may be enabled. Check your provider settings to avoid extra charges."
	paidSafe    = "A fresh reading confirms paid extra usage is disabled."
	unavailable = "A provider has no available plan routes. Check limits and credit settings in Conduit."
	available   = "A provider has a plan route available again."
	reset       = "Unused allowance resets soon. Review limits and routing in Conduit."
	recovered   = "A watched model is available again. Review routing in Conduit."
	credits     = "A watched model is available on credits only. Review costs before using it."
)

const failureDelay = 5 * time.Minute

type sendNotice func(string) bool

func (i *incident) update(active bool, since, now time.Time, delay time.Duration, alert, recovery string, send sendNotice) {
	if !active {
		if !i.Reported || send(recovery) {
			*i = incident{}
		}
		return
	}
	if i.Since == 0 || i.Since > now.UnixMilli() {
		i.Since = since.UnixMilli()
	}
	if !i.Reported && now.Sub(time.UnixMilli(i.Since)) >= delay {
		i.Reported = send(alert)
	}
}

func recent(t, now time.Time) bool {
	return !t.IsZero() && now.Sub(t) <= pool.StaleUsageMaxAge && t.Sub(now) <= pool.FutureClockSkewMax
}

func (m *memory) observe(snap pool.PoolSnapshot, watches []pool.ModelWatch, now time.Time, send sendNotice) {
	for id, until := range m.Windows {
		if until <= now.UnixMilli() {
			delete(m.Windows, id)
		}
	}

	h := snap.Health
	updated, _ := time.Parse(time.RFC3339, snap.UpdatedAt)
	fresh := recent(updated, now) && !h.Stale && h.Error == "" && h.ConsecutiveFailures == 0
	delay := failureDelay
	if h.ConsecutiveFailures >= 3 {
		delay = 0
	}
	m.Health.update(!fresh, now, now, delay, stalePool, freshPool, send)

	active := m.rememberWatches(watches)
	// RecentRecoveries supplies the completion time as CreatedAt. Enforce
	// its lifetime even for retry state loaded from an earlier version.
	for id, w := range m.Watches {
		if w.CreatedAt <= now.Add(-pool.StaleUsageMaxAge).UnixMilli() {
			delete(m.Watches, id)
		}
	}
	if !fresh {
		// Do not let a cancellation during an outage turn into a recovery
		// later. Only a previously confirmed, failed delivery warrants retry.
		for id, w := range m.Watches {
			if !active[id] && w.RetryUntil <= now.UnixMilli() {
				delete(m.Watches, id)
			}
		}
		return
	}

	// Recheck age on every tick. Stored flags alone do not age between passes.
	accounts := slices.Clone(snap.Accounts)
	next := make(map[string]account)
	for i := range accounts {
		a := &accounts[i]
		id := key(string(a.Provider), a.Name)
		state := m.Accounts[id]
		var at time.Time
		if a.UsageAt != nil {
			at, _ = time.Parse(time.RFC3339, *a.UsageAt)
		}
		a.Stale = a.Stale || a.Usage == nil || a.Error != "" || !recent(at, now) || a.LoginRejected
		if len(next) < maxAccounts {
			state.observe(*a, at, now, send)
			if state != (account{}) {
				next[id] = state
			}
		}
	}
	m.Accounts = next
	if snap.Settings.ResetWindowAlerts {
		for _, w := range pool.ComputeResetWindows(accounts, snap.Settings, now) {
			if len(m.Windows) >= maxWindows {
				break
			}
			id := key(string(w.Provider), w.Account, w.Window, w.Label, strconv.FormatInt(w.ResetsAt, 10))
			if _, known := m.Windows[id]; !known && send(reset) {
				m.Windows[id] = w.ResetsAt
			}
		}
	}
	m.routes(accounts, active, updated, now, send)
}

func (a *account) observe(status pool.AccountStatus, at, now time.Time, send sendNotice) {
	if status.LoginRejected || status.State == pool.StateSignedOut {
		a.Login = a.Login || send(login)
		return // Sign-out cannot establish that usage or billing has recovered.
	}
	if !status.Stale {
		a.Login = false
	}
	if at.IsZero() || at.After(now) {
		at = now
	}
	a.Usage.update(status.Stale, at, now, pool.StaleUsageMaxAge, staleUsage, freshUsage, send)
	if status.Provider == pool.ProviderClaude {
		risk := status.Stale || status.Usage == nil || status.Usage.ExtraUsageEnabled == nil || *status.Usage.ExtraUsageEnabled
		delay := failureDelay
		if status.PausedUntil != nil {
			// Honor a scheduled retry, but repeated backoff must not hide risk forever.
			if until, err := time.Parse(time.RFC3339, *status.PausedUntil); err == nil && now.Before(until) {
				delay = pool.StaleUsageMaxAge
			}
		}
		a.Paid.update(risk, now, now, delay, paidRisk, paidSafe, send)
	}
}

// A controller pass removes completed watches. Remember the watches we see,
// even during startup, before looking for a confirmed eligible route.
func (m *memory) rememberWatches(watches []pool.ModelWatch) map[string]bool {
	active := make(map[string]bool)
	for _, w := range watches {
		id := key(w.Model)
		prev, known := m.Watches[id]
		if !known && len(m.Watches) >= maxWatches {
			continue
		}
		created, err := time.Parse(time.RFC3339, w.CreatedAt)
		if err != nil || w.Model == "" {
			continue
		}
		active[id] = true
		if !known || prev.CreatedAt != created.UnixMilli() || prev.AllowCredits != w.AllowCredits {
			m.Watches[id] = watch{CreatedAt: created.UnixMilli(), AllowCredits: w.AllowCredits}
		}
	}
	return active
}

func (m *memory) routes(accounts []pool.AccountStatus, active map[string]bool, updated, now time.Time, send sendNotice) {
	type routes struct{ ready, uncertain bool }
	providers := make(map[pool.Provider]routes)
	for i := range accounts {
		a := &accounts[i]
		r := providers[a.Provider]
		unconfirmed := a.Stale || a.ModelsError != "" || a.ApplyError != ""
		if a.State != pool.StateSignedOut && (unconfirmed || a.State == pool.StateUnknown || (a.State == pool.StateReady && len(a.Models) == 0)) {
			r.uncertain = true
		}
		providers[a.Provider] = r
		// ComputeAvailability treats an empty catalog as unrestricted.
		// A desktop recovery needs a positive match in a current catalog.
		a.Stale = unconfirmed || a.ProxyUnavailable || len(a.Models) == 0
	}

	eligible := make(map[string]string)
	for _, model := range pool.ComputeAvailability(accounts, now) {
		if model.State == "available" {
			providers[model.Provider] = routes{ready: true}
		}
		if len(m.Watches) > 0 && (model.State == "available" || model.State == "restricted") {
			eligible[key(model.ID)] = model.State
		}
	}
	next := make(map[string]bool)
	for p, r := range providers {
		if !pool.IsValidProvider(string(p)) {
			continue
		}
		id := key(string(p))
		reported := m.Unavailable[id]
		switch {
		case r.ready && reported:
			reported = !send(available)
		case !r.ready && !r.uncertain && !reported:
			reported = send(unavailable)
		}
		if reported {
			next[id] = true
		}
	}
	m.Unavailable = next
	for id, w := range m.Watches {
		state := eligible[id]
		ready := state == "available" || (w.AllowCredits && state == "restricted")
		if !w.Reported && ready && updated.UnixMilli() >= w.CreatedAt {
			body := recovered
			if state == "restricted" {
				body = credits
			}
			w.Reported = send(body)
			// On restart the embedded controller invalidates cached usage
			// before its first pass. Allow time to reconfirm a failed alert.
			if !w.Reported {
				w.RetryUntil = w.CreatedAt + pool.StaleUsageMaxAge.Milliseconds()
			}
			m.Watches[id] = w
		}
		if !active[id] && (w.Reported || w.RetryUntil <= now.UnixMilli()) {
			// Disappearance without a confirmed route is a cancellation.
			delete(m.Watches, id)
		}
	}
}
