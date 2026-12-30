package pool

import (
	"context"
	"time"
)

// WaitForInitialCheck holds admission briefly while the embedded pool starts.
// A failed first attempt releases waiters without charging them. Once a pass
// publishes, Dispatch enforces fresh evidence without waiting for refreshes.
func (c *Controller) WaitForInitialCheck(ctx context.Context) bool {
	if c == nil || c.initialCheck == nil {
		return true
	}
	select {
	case <-c.initialCheck:
		return c.initialReady.Load() && ctx.Err() == nil
	default:
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-c.initialCheck:
		return c.initialReady.Load() && ctx.Err() == nil
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}

// Unconnected says what a request lacks before it is tried: none when no account is
// connected at all, other when there are accounts but none at this provider or with this
// model. It reads the published index, so asking costs a request next to nothing.
func (c *Controller) Unconnected(provider Provider, model string) (none, other bool) {
	if c == nil || !c.initialReady.Load() {
		return false, false
	}
	idx := c.availIdx.Load()
	if idx == nil {
		return true, false
	}
	if provider == "" || len(idx.byProvider[provider]) > 0 {
		return false, false
	}
	// Google accounts can offer another provider's models.
	for i := range idx.accounts {
		if idx.accounts[i].supportsModel(model) {
			return false, false
		}
	}
	return false, true
}

// Dispatch checks the runtime credential against the last published pool
// decision. SDK indexes identify file locations, not token generations.
func (c *Controller) Dispatch(name, index, provider, model string, preserve bool, now time.Time) (priority int, plan string, ok bool) {
	return c.dispatch(name, index, provider, model, preserve, now, false)
}

// DispatchRegisteredClaude uses the SDK's current per-login registration for
// model membership. Discovery can finish between pool passes. The existing
// reading must still pass every account, quota and exclusion check.
func (c *Controller) DispatchRegisteredClaude(name, index, model string, preserve bool, now time.Time) (priority int, plan string, ok bool) {
	return c.dispatch(name, index, string(ProviderClaude), model, preserve, now, true)
}

func (c *Controller) dispatch(name, index, provider, model string, preserve bool, now time.Time, registered bool) (priority int, plan string, ok bool) {
	if c == nil || index == "" {
		return
	}
	idx := c.indexAt(now)
	if idx == nil {
		return
	}
	p := idx.byDispatch[dispatchKey{provider: Provider(provider), name: name, authIndex: index}]
	if p == nil {
		return
	}
	a := &p.acct
	age := now.Sub(time.UnixMilli(p.usageAtMs))
	if len(a.Models) == 0 || a.ModelsError != "" || !p.hasUsageAt || age > StaleUsageMaxAge || age < -FutureClockSkewMax || a.Usage == nil || a.LoginRejected || a.ProxyUnavailable {
		return
	}
	d := evaluateAccount(p, model, now.UnixMilli(), nil, registered || p.supportsModel(model))
	if !d.Eligible || preserve && (d.CreditOnly || d.creditRisk) {
		return
	}
	return d.Priority, a.Usage.Plan, true
}

// EnableEmbeddedDispatch is called once before starting the collector. The
// scheduler consumes decisions directly. Writing exclusions back into the SDK
// would hide the very catalog we need to evaluate a later unpause or reset.
func (c *Controller) EnableEmbeddedDispatch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.embedded = true
	if c.mgmt != nil && c.initialCheck == nil {
		c.initialCheck = make(chan struct{})
	}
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
		// A new sign-in is usually the same account, and a reset it used a moment ago still counts.
		*rt = accountRuntimeState{owner: rt.owner, freed: rt.freed, held: rt.held}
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
	a.Usage, a.UsageAt, a.Applied, a.ResetCredits, a.ResetPlan = nil, nil, nil, nil, nil
	a.Models = nil
}
