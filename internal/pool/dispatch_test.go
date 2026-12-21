package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestEmbeddedInitialCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := quotaNow
		cred := `{"name":"test","provider":"codex","auth_index":"test-index"}`
		c := quotaController(t, &now, &cred, []string{"gpt-test"}, func(quotaRequest) string {
			now = now.Add(2 * time.Second)
			return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}}`
		})
		eligible := func() bool {
			_, _, ok := c.Dispatch("test", "test-index", "codex", "gpt-test", true, now)
			return ok
		}
		start := time.Now()
		if c.WaitForInitialCheck(t.Context()) || time.Since(start) != 5*time.Second || eligible() {
			t.Fatal("initial wait must be bounded and cannot authorize dispatch")
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		wait := func(ctx context.Context) <-chan bool {
			done := make(chan bool, 1)
			go func() { done <- c.WaitForInitialCheck(ctx) }()
			return done
		}
		left, staying := wait(ctx), wait(t.Context())
		synctest.Wait()
		cancel()
		if <-left || len(staying) != 0 || eligible() {
			t.Fatal("cancellation must only release its own waiter")
		}
		quotaPass(t, c, true)
		if !<-staying || !eligible() || c.WaitForInitialCheck(ctx) {
			t.Fatal("only live requests should proceed after publication")
		}
		h := c.Snapshot().Health
		if h.LastAttemptAt != quotaNow.Format(time.RFC3339) || h.LastCompletedAt != now.Format(time.RFC3339) || h.LastSuccessAt != h.LastCompletedAt {
			t.Fatalf("incorrect collection times: %+v", h)
		}
		quotaPass(t, c, true)
		if !c.WaitForInitialCheck(t.Context()) || time.Since(start) != 5*time.Second {
			t.Fatal("later collections should not repeat the initial wait")
		}
	})
}

func TestEmbeddedInitialCheckFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := quotaNow
		const cred = `{"name":"test","provider":"codex","auth_index":"test-index"}`
		credentials := cred + "," + cred
		c := quotaController(t, &now, &credentials, []string{"gpt-test"}, func(quotaRequest) string {
			return `{"status_code":429}`
		})
		start := time.Now()
		done := make(chan bool, 1)
		go func() { done <- c.WaitForInitialCheck(t.Context()) }()
		synctest.Wait()
		if err := c.RunPass(t.Context(), true); err == nil || <-done || c.WaitForInitialCheck(t.Context()) || !time.Now().Equal(start) {
			t.Fatal("failed collection must release callers immediately without admission")
		}
		credentials = cred
		quotaPass(t, c, true)
		if !c.WaitForInitialCheck(t.Context()) {
			t.Fatal("a later successful collection should end startup")
		}
		if _, _, ok := c.Dispatch("test", "test-index", "codex", "gpt-test", false, now); ok {
			t.Fatal("startup must not override an account backoff")
		}
	})
}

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

func TestRegisteredClaudeStillRequiresAllowance(t *testing.T) {
	now := quotaNow
	cred := `{"name":"claude","provider":"claude","auth_index":"test-index"}`
	c := quotaController(t, &now, &cred, []string{"claude-haiku-5-5"}, func(quotaRequest) string {
		return `{"status_code":200,"body":{"five_hour":{"utilization":10},"seven_day":{"utilization":20},"extra_usage":{"is_enabled":false},"limits":[{"kind":"weekly_scoped","percent":100,"scope":{"model":{"display_name":"Opus"}}}]}}`
	})
	quotaPass(t, c, true)
	if _, _, ok := c.Dispatch("claude", "test-index", "claude", "claude-sonnet-99", false, now); ok {
		t.Fatal("an unknown model needs a live registration")
	}
	for _, tc := range []struct {
		model string
		when  time.Time
		want  bool
	}{
		{"claude-sonnet-99", now, true},
		{"claude-opus-99", now, false},
		{"claude-sonnet-99", now.Add(StaleUsageMaxAge + time.Second), false},
	} {
		if _, _, ok := c.DispatchRegisteredClaude("claude", "test-index", tc.model, false, tc.when); ok != tc.want {
			t.Errorf("registered %s at %v eligible = %v", tc.model, tc.when, ok)
		}
	}
}
