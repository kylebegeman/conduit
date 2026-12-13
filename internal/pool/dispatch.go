package pool

import "time"

// Dispatch checks the runtime credential against the last published pool
// decision. SDK indexes identify file locations, not token generations.
func (c *Controller) Dispatch(name, index, provider, model string, preserve bool, now time.Time) (priority int, plan string, ok bool) {
	if c == nil || index == "" {
		return
	}
	idx := c.indexAt(now)
	if idx == nil {
		return
	}
	for _, p := range idx.byProvider[Provider(provider)] {
		a := &p.acct
		if a.Name != name || a.AuthIndex != index {
			continue
		}
		age := now.Sub(time.UnixMilli(p.usageAtMs))
		if len(a.Models) == 0 || a.ModelsError != "" || !p.hasUsageAt || age > StaleUsageMaxAge || age < -FutureClockSkewMax || a.Usage == nil || a.LoginRejected || a.ProxyUnavailable {
			return
		}
		d := evaluatePreparedAccount(p, model, now.UnixMilli(), nil)
		if !d.Eligible || preserve && d.CreditOnly {
			return
		}
		return d.Priority, a.Usage.Plan, true
	}
	return
}

// EnableEmbeddedDispatch is called once before starting the collector. The
// scheduler consumes decisions directly. Writing exclusions back into the SDK
// would hide the very catalog we need to evaluate a later unpause or reset.
func (c *Controller) EnableEmbeddedDispatch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.embedded = true
	// Startup revokes cached authorization, not a provider's backoff or
	// the operator's recheck deadline. Only a new login resets those.
	for _, rt := range c.runtime {
		rt.LastUsage, rt.LastUsageAt, rt.ResetCredits, rt.KnownModels = nil, nil, nil, nil
	}
	for i := range c.snapshot.Accounts {
		clearReading(&c.snapshot.Accounts[i])
	}
	c.rebuildAvailIndexLocked()
}

// InvalidateCredential blocks a reused file name immediately, even if the
// replacement races a collection pass or has the same SDK index.
func (c *Controller) InvalidateCredential(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked(name)
	c.rebuildAvailIndexLocked()
}

func (c *Controller) invalidateLocked(name string) {
	if c.inFlight {
		if c.invalidated == nil {
			c.invalidated = make(map[string]bool)
		}
		c.invalidated[name] = false
	}
	if rt := c.runtime[name]; rt != nil {
		*rt = accountRuntimeState{}
	}
	for i := range c.snapshot.Accounts {
		a := &c.snapshot.Accounts[i]
		if a.Name == name {
			clearReading(a)
		}
	}
}

func clearReading(a *AccountStatus) {
	a.Stale = true
	a.Usage, a.UsageAt, a.Applied, a.ResetCredits = nil, nil, nil, nil
	a.Models = nil
}
