package notify

import (
	"slices"
	"strconv"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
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
	m.Health.update(!fresh, now, now, delay, CannotCheck, CanCheck, send)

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
			if _, known := m.Windows[id]; !known && send(resetsSoon(w.Provider)) {
				m.Windows[id] = w.ResetsAt
			}
		}
	}
	m.routes(accounts, active, updated, now, send)
}

func (a *account) observe(status pool.AccountStatus, at, now time.Time, send sendNotice) {
	var used time.Time
	if last := status.LastReset; last != nil && last.Automatic {
		used, _ = time.Parse(time.RFC3339, last.At)
	}
	switch {
	case !recent(used, now):
		a.Reset = 0
	case a.Reset != used.UnixMilli() && send(usedReset(status.Provider)):
		a.Reset = used.UnixMilli()
	}
	if status.LoginRejected || status.State == pool.StateSignedOut {
		a.Login = a.Login || send(signInAgain(status.Provider))
		return // Sign-out cannot establish that usage or billing has recovered.
	}
	if !status.Stale {
		a.Login = false
	}
	if at.IsZero() || at.After(now) {
		at = now
	}
	a.Usage.update(status.Stale, at, now, pool.StaleUsageMaxAge, unchecked(status.Provider), checkedAgain(status.Provider), send)
	if status.Provider == pool.ProviderClaude {
		unknown := status.Stale || status.Usage == nil || status.Usage.ExtraUsageEnabled == nil
		risk, alert := unknown || *status.Usage.ExtraUsageEnabled, paidOn(status.Provider)
		if unknown {
			alert = paidUnknown(status.Provider)
		}
		delay := failureDelay
		if status.PausedUntil != nil {
			// Honor a scheduled retry, but repeated backoff must not hide risk forever.
			if until, err := time.Parse(time.RFC3339, *status.PausedUntil); err == nil && now.Before(until) {
				delay = pool.StaleUsageMaxAge
			}
		}
		a.Paid.update(risk, now, now, delay, alert, paidOff(status.Provider), send)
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
	type routes struct{ ready, credits, uncertain bool }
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

	eligible := make(map[string]pool.ModelAvailability)
	for _, model := range pool.ComputeAvailability(accounts, now) {
		r := providers[model.Provider]
		r.ready = r.ready || model.State == "available"
		r.credits = r.credits || model.State == "restricted"
		providers[model.Provider] = r
		if len(m.Watches) > 0 && (model.State == "available" || model.State == "restricted") {
			eligible[key(model.ID)] = model
		}
	}
	next := make(map[string]bool)
	for p, r := range providers {
		if !pool.IsValidProvider(string(p)) {
			continue
		}
		// Running on credits only has an entry of its own beside the first, so that losing
		// the credits as well is told, and what is over is named.
		id, creditsID := key(string(p)), key(string(p), "credits")
		reported, onCredits := m.Unavailable[id], m.Unavailable[creditsID]
		switch {
		case r.ready && reported:
			body := RunningAgain(p)
			if onCredits {
				body = withoutCredits(p)
			}
			reported = !send(body)
		case r.ready || r.uncertain:
		case r.credits && !reported:
			reported = send(onlyCredits(p))
			onCredits = reported
		case !r.credits && (!reported || onCredits):
			if send(NobodyLeft(p)) {
				reported, onCredits = true, false
			}
		}
		if reported {
			next[id] = true
			if onCredits {
				next[creditsID] = true
			}
		}
	}
	m.Unavailable = next
	for id, w := range m.Watches {
		model := eligible[id]
		ready := model.State == "available" || (w.AllowCredits && model.State == "restricted")
		if !w.Reported && ready && updated.UnixMilli() >= w.CreatedAt {
			body := modelBack(model.Provider)
			if model.State == "restricted" {
				body = modelOnCredits(model.Provider)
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
