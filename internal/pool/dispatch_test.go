package pool

import (
	"testing"
	"time"
)

func TestDispatchRequiresCurrentReading(t *testing.T) {
	now := time.Now()
	readAt := now.UTC().Format(time.RFC3339)
	c := NewController(nil, DefaultPolicySettings(), "", false, nil, nil)
	a := AccountStatus{Name: "test.json", AuthIndex: "idx", Provider: ProviderCodex, Models: []string{"fixture"}, UsageAt: &readAt, Usage: &Usage{Plan: "promax"}, State: StateReady, Priority: 90}
	c.snapshot.Accounts = []AccountStatus{a}
	publish := func() { c.snapshot.Accounts[0] = a; c.rebuildAvailIndexLocked() }
	publish()
	check := func(want, preserve bool, when time.Time) {
		t.Helper()
		rank, plan, ok := c.Dispatch(a.Name, "idx", "codex", "fixture", preserve, when)
		if want != ok || ok && (rank != a.Priority || plan != "promax") {
			t.Fatalf("rank=%d plan=%s ok=%v", rank, plan, ok)
		}
	}
	check(true, true, now)
	check(false, false, now.Add(StaleUsageMaxAge+time.Minute))
	check(false, false, now.Add(-FutureClockSkewMax-time.Minute))
	for _, change := range []func(*AccountStatus){
		func(b *AccountStatus) { b.AuthIndex = "wrong" },
		func(b *AccountStatus) { b.Provider = ProviderClaude },
		func(b *AccountStatus) { b.LoginRejected = true },
		func(b *AccountStatus) { b.Stale = true },
		func(b *AccountStatus) { b.ExcludedModels = []string{"*"} },
		func(b *AccountStatus) { b.ProxyUnavailable = true },
		func(b *AccountStatus) { b.Models = nil },
	} {
		publish()
		change(&c.snapshot.Accounts[0])
		c.rebuildAvailIndexLocked()
		check(false, false, now)
	}
	a.State = StateCredits
	publish()
	check(true, false, now)
	check(false, true, now)
	c.EnableEmbeddedDispatch()
	check(false, false, now)
	publish()
	c.InvalidateCredential(a.Name)
	check(false, false, now)
}
