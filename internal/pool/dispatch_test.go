package pool

import (
	"bytes"
	"encoding/json"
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

func TestEmbeddedRestartRetainsBackoffButRetiresExternalExclusions(t *testing.T) {
	now := quotaNow
	cred := `{"name":"test","provider":"codex","auth_index":"test-index"}`
	reads := 0
	fixture := quotaController(t, &now, &cred, []string{"gpt-test"}, func(quotaRequest) string {
		reads++
		if reads == 1 {
			return `{"status_code":429}`
		}
		return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}}`
	})
	dir := t.TempDir()
	restart := func() *Controller {
		c := NewController(fixture.mgmt, DefaultPolicySettings(), dir, false, nil, fixture.nowFn)
		c.EnableEmbeddedDispatch()
		return c
	}
	c := restart()
	c.ensureRuntimeLocked("test").Applied = &AppliedPolicy{ExcludedModels: []string{"*"}}
	first := quotaPass(t, c, true)
	if !first.RateLimited || first.PausedUntil == nil {
		t.Fatal("missing backoff")
	}
	now = now.Add(time.Minute)
	c = restart()
	if got := quotaPass(t, c, true); !got.RateLimited || reads != 1 || got.PausedUntil == nil {
		t.Fatalf("restart bypassed provider backoff: reads %d status %+v", reads, got)
	}
	now = now.Add(10 * time.Minute)
	quotaPass(t, c, true)
	if _, _, ok := c.Dispatch("test", "test-index", "codex", "gpt-test", false, now); !ok || reads != 2 {
		t.Fatalf("historical exclusions still active: %+v", c.Availability(now))
	}
}

func TestEmbeddedPinExpiresWithoutCollection(t *testing.T) {
	now := quotaNow
	c := NewController(nil, DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
	c.EnableEmbeddedDispatch()
	stamp := now.Format(time.RFC3339)
	for _, a := range overrideInputs(now) {
		c.snapshot.Accounts = append(c.snapshot.Accounts, AccountStatus{Name: a.Name, Provider: a.Provider, Models: a.Models, AuthIndex: "idx", Usage: a.Usage, UsageAt: &stamp})
	}
	until := now.Add(time.Minute)
	c.SetOverrides([]Override{{Kind: OverridePin, Account: "codex-spent.json", Provider: ProviderCodex, AllowCredits: true, Until: until.Format(time.RFC3339)}})
	check := func(name string, want bool) {
		t.Helper()
		if _, _, ok := c.Dispatch(name, "idx", "codex", "gpt-6-astra", false, now); ok != want {
			t.Fatalf("dispatch %s at %s = %v", name, now, ok)
		}
	}
	check("codex-spent.json", true)
	check("codex-a.json", false)
	now = until
	// The availability endpoint may be the first reader after expiry.
	got := c.AppendAvailabilityJSON(nil, now)
	want, err := json.Marshal(c.Availability(now))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("first availability response after expiry disagrees with routing")
	}
	check("codex-spent.json", false)
	check("codex-a.json", true)
	if c.Snapshot().Accounts[0].Manual != nil || len(c.Overrides()) != 0 {
		t.Fatal("expired pin visible")
	}
}
