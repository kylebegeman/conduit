package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

var start = time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

const private = "private@example.invalid"

// What the messages below say about the fixture's Codex account, or its Claude one.
var (
	login       = signInAgain(pool.ProviderCodex)
	reset       = resetsSoon(pool.ProviderCodex)
	unavailable = NobodyLeft(pool.ProviderCodex)
	available   = RunningAgain(pool.ProviderCodex)
	recovered   = modelBack(pool.ProviderCodex)
	credits     = modelOnCredits(pool.ProviderCodex)
	paidRisk    = paidOn(pool.ProviderClaude)
	staleUsage  = unchecked(pool.ProviderClaude)
)

func snapshot(now time.Time) pool.PoolSnapshot {
	ts := now.Format(time.RFC3339)
	return pool.PoolSnapshot{
		UpdatedAt: ts, Health: pool.PoolHealth{Enabled: true}, Settings: pool.DefaultPolicySettings(),
		Accounts: []pool.AccountStatus{{
			Provider: pool.ProviderCodex, Name: private, Email: private, DisplayName: private,
			State: pool.StateReady, Models: []string{private}, Reason: private,
			Usage: &pool.Usage{Provider: pool.ProviderCodex}, UsageAt: &ts,
		}},
	}
}

type fake struct {
	log   bytes.Buffer
	calls []string
	fail  string
}

func (f *fake) monitor(t *testing.T, dir string) *monitor {
	logger := slog.New(slog.NewTextHandler(&f.log, nil))
	return newMonitor(dir, logger, func(ctx context.Context, body string) error {
		if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
			t.Fatal("expected a live, time-limited delivery context")
		}
		f.calls = append(f.calls, body)
		if f.fail == body {
			return errors.New(private)
		}
		return nil
	})
}

func (f *fake) want(t *testing.T, expected ...string) {
	t.Helper()
	slices.Sort(f.calls)
	slices.Sort(expected)
	if !slices.Equal(f.calls, expected) {
		t.Fatalf("attempts = %q, want %q", f.calls, expected)
	}
	f.calls = nil
}

func TestResetRestartAndExpiry(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	s := snapshot(start)
	until := start.Add(time.Hour).UnixMilli()
	u := s.Accounts[0].Usage
	u.Weekly = &pool.UsageWindow{UsedPercent: 80, ResetsAt: &until}
	u.Scoped = []pool.ScopedLimit{{Model: private, UsedPercent: 50, ResetsAt: &until}}
	s.Settings.ResetWindowAlerts = false
	m.poll(t.Context(), s, nil, start)
	s.Settings.ResetWindowAlerts = true
	s.Settings.ResetWindowMinutes = 59
	m.poll(t.Context(), s, nil, start)
	s.Settings.ResetWindowMinutes = 60
	s.Accounts[0].Error = private
	m.poll(t.Context(), s, nil, start)
	f.want(t)
	s.Accounts[0].Error = ""
	m.poll(t.Context(), s, nil, start)
	f.want(t, reset)
	if len(m.Windows) != 2 {
		t.Fatal("expected separate weekly and scoped entries with the same reset")
	}
	m = f.monitor(t, dir)
	s.Accounts[0].DisplayName = "renamed"
	u.Weekly.UsedPercent = 81
	m.poll(t.Context(), s, nil, start)
	u.Weekly.UsedPercent = 30
	m.poll(t.Context(), s, nil, start)
	f.want(t)
	u.Scoped = append(u.Scoped, pool.ScopedLimit{Model: "another", ResetsAt: &until})
	m.poll(t.Context(), s, nil, start)
	f.want(t, reset)
	m.poll(t.Context(), snapshot(time.UnixMilli(until)), nil, time.UnixMilli(until))
	if len(m.Windows) != 0 {
		t.Fatal("expired reset entries survived")
	}
	f.want(t)
}

func TestLoginAndResetRetryIndependently(t *testing.T) {
	dir := t.TempDir()
	f := fake{fail: login}
	m := f.monitor(t, dir)
	s := snapshot(start)
	until := start.Add(time.Hour).UnixMilli()
	s.Accounts[0].Usage.Session = &pool.UsageWindow{UsedPercent: 10, ResetsAt: &until}
	rejected := pool.AccountStatus{Provider: pool.ProviderCodex, Name: private + "1", State: pool.StateSignedOut, Error: private}
	s.Accounts = append(s.Accounts, rejected)
	rejected.Name += "2"
	s.Accounts = append(s.Accounts, rejected)
	m.poll(t.Context(), s, nil, start)
	f.want(t, login, reset)
	m.poll(t.Context(), s, nil, start.Add(15*time.Second))
	f.want(t)
	f.fail = ""
	m = f.monitor(t, dir)
	m.poll(t.Context(), s, nil, start.Add(time.Minute))
	f.want(t, login)
	m.poll(t.Context(), s, nil, start.Add(2*time.Minute))
	f.want(t)
	s.Accounts[1].State = pool.StateReady
	s.Accounts[1].Error = ""
	s.Accounts[1].Usage, s.Accounts[1].UsageAt = &pool.Usage{}, s.Accounts[0].UsageAt
	m.poll(t.Context(), s, nil, start.Add(3*time.Minute))
	s.Accounts[1].LoginRejected = true
	m.poll(t.Context(), s, nil, start.Add(4*time.Minute))
	f.want(t, login)
	checkPrivacy(t, m, &f)
}

func TestRetryDeadlineAndResolveBeforeRetry(t *testing.T) {
	f := fake{fail: unavailable}
	m := f.monitor(t, t.TempDir())
	s := snapshot(start)
	s.Accounts[0].State = pool.StateExhausted
	m.poll(t.Context(), s, nil, start)
	m.poll(t.Context(), s, nil, start.Add(30*time.Second))
	f.want(t, unavailable)
	m.poll(t.Context(), s, nil, start.Add(time.Minute))
	f.want(t, unavailable)
	m.poll(t.Context(), snapshot(start), nil, start.Add(2*time.Minute))
	f.want(t) // No recovery for an outage that never reached the desktop.
}

func checkPrivacy(t *testing.T, m *monitor, f *fake) {
	t.Helper()
	data, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data)+f.log.String(), private) {
		t.Fatal("private input reached notification state or logs")
	}
	if runtime.GOOS == "windows" {
		return // Windows uses ACLs instead of POSIX permission bits.
	}
	for path, mode := range map[string]os.FileMode{m.path: 0o600, filepath.Dir(m.path): 0o700} {
		if stat, err := os.Stat(path); err != nil || stat.Mode().Perm() != mode {
			t.Fatalf("expected mode %o on %s, got %v, %v", mode, path, stat, err)
		}
	}
}

func TestWatchRemovedByControllerAndRetriedAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	f := fake{fail: recovered}
	m := f.monitor(t, dir)
	w := []pool.ModelWatch{{Model: private, CreatedAt: start.Format(time.RFC3339), Note: private}}
	s := snapshot(start)
	s.Accounts[0].State = pool.StateExhausted
	m.poll(t.Context(), s, w, start)
	f.want(t, unavailable)
	checkPrivacy(t, m, &f)

	// A successful controller pass removes the watch before this poll.
	m = f.monitor(t, dir)
	now := start.Add(time.Minute)
	m.poll(t.Context(), snapshot(now), nil, now)
	f.want(t, available, recovered)
	checkPrivacy(t, m, &f)
	f.fail = ""
	m.poll(t.Context(), snapshot(now), nil, now.Add(15*time.Second))
	f.want(t)
	m = f.monitor(t, dir)
	rebuilding := snapshot(now)
	rebuilding.Accounts[0].Stale = true
	rebuilding.Accounts[0].Usage = nil
	rebuilding.Accounts[0].Models = nil
	m.poll(t.Context(), rebuilding, nil, now.Add(30*time.Second))
	f.want(t)
	m.poll(t.Context(), snapshot(now), nil, now.Add(time.Minute))
	f.want(t, recovered)
	m = f.monitor(t, dir)
	m.poll(t.Context(), snapshot(now), nil, now.Add(2*time.Minute))
	f.want(t)
	if len(m.Watches) != 0 {
		t.Fatal("completed watch survived successful delivery")
	}
}

func TestTemporarySaveFailureDoesNotReplay(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	// Use a regular file in place of the directory to simulate a write error.
	blocked := filepath.Dir(m.path)
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := snapshot(start)
	s.Accounts[0].State = pool.StateExhausted
	m.poll(t.Context(), s, nil, start)
	f.want(t, unavailable)
	if !m.saveFailed {
		t.Fatal("expected state write to fail")
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	m.poll(t.Context(), s, nil, start.Add(time.Minute))
	checkPrivacy(t, m, &f)
	m = f.monitor(t, dir)
	m.poll(t.Context(), s, nil, start.Add(2*time.Minute))
	f.want(t)
}

func TestWatchNeedsFreshEligibleRouteAndCreditConsent(t *testing.T) {
	var f fake
	m := f.monitor(t, t.TempDir())
	s := snapshot(start)
	w := []pool.ModelWatch{{Model: private, CreatedAt: s.UpdatedAt}}
	s.Accounts[0].State = pool.StateCredits
	m.poll(t.Context(), s, w, start)
	f.want(t, onlyCredits(pool.ProviderCodex))
	w[0].AllowCredits = true
	s.Accounts[0].Applied = &pool.AppliedPolicy{ExcludedModels: []string{"*"}}
	m.poll(t.Context(), s, w, start)
	f.want(t, unavailable) // The credits are out of reach too now.
	s.Accounts[0].Applied = nil
	s.Accounts[0].ProxyUnavailable = true
	m.poll(t.Context(), s, w, start)
	s.Accounts[0].ProxyUnavailable = false
	bad := start.Add(2 * time.Minute).Format(time.RFC3339)
	s.Accounts[0].UsageAt = &bad
	m.poll(t.Context(), s, w, start)
	f.want(t)
	s.Accounts[0].UsageAt = &s.UpdatedAt
	m.poll(t.Context(), s, w, start)
	m.poll(t.Context(), s, w, start)
	m.poll(t.Context(), s, nil, start)
	f.want(t, credits)

	// Cancellation while ineligible must not produce a later recovery.
	w[0].AllowCredits = false
	m.poll(t.Context(), s, w, start)
	m.poll(t.Context(), s, nil, start)
	m.poll(t.Context(), snapshot(start), nil, start)
	f.want(t, available)
}

func TestCanceledWatchDuringOutage(t *testing.T) {
	var f fake
	m := f.monitor(t, t.TempDir())
	s := snapshot(start)
	s.Health.Stale = true
	w := []pool.ModelWatch{{Model: private, CreatedAt: s.UpdatedAt}}
	m.poll(t.Context(), s, w, start)
	m.poll(t.Context(), s, nil, start.Add(time.Minute))
	m.poll(t.Context(), snapshot(start), nil, start.Add(2*time.Minute))
	f.want(t)
}

func TestCanceledOrDisabledPollIsInert(t *testing.T) {
	var f fake
	m := f.monitor(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := snapshot(start)
	s.Accounts[0].State = pool.StateSignedOut
	m.poll(ctx, s, nil, start)
	s.Health.Enabled = false
	m.poll(t.Context(), s, nil, start)
	f.want(t)
	if _, err := os.Stat(m.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("inactive poll touched notification state")
	}
}

func TestUnhealthyPoolAndRecoveryNeedEvidence(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	s := snapshot(start)
	s.Health.Stale = true
	s.Health.Error = private
	s.Accounts[0].State = pool.StateSignedOut
	m.poll(t.Context(), s, nil, start)
	m.poll(t.Context(), s, nil, start.Add(failureDelay-time.Second))
	f.want(t)
	now := start.Add(failureDelay)
	m = f.monitor(t, dir)
	m.poll(t.Context(), s, nil, now)
	f.want(t, CannotCheck)
	m = f.monitor(t, dir)
	for _, bad := range []string{"", "invalid", now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)} {
		s = snapshot(now)
		s.UpdatedAt = bad
		m.poll(t.Context(), s, nil, now)
	}
	f.want(t)
	m.poll(t.Context(), snapshot(now), nil, now)
	f.want(t, CanCheck)
	s = snapshot(now)
	s.Health.ConsecutiveFailures = 3
	m.poll(t.Context(), s, nil, now)
	f.want(t, CannotCheck)
	checkPrivacy(t, m, &f)
}

func TestPaidRiskAndUsageGrace(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	s := snapshot(start)
	a := &s.Accounts[0]
	a.Provider, a.Usage.Provider = pool.ProviderClaude, pool.ProviderClaude
	a.Usage.ExtraUsageEnabled = new(true)
	m.poll(t.Context(), s, nil, start)
	m = f.monitor(t, dir)
	m.poll(t.Context(), s, nil, start.Add(failureDelay-time.Second))
	f.want(t)
	m.poll(t.Context(), s, nil, start.Add(failureDelay))
	f.want(t, paidRisk)
	a.Usage.ExtraUsageEnabled = new(false)
	a.Error = private
	m.poll(t.Context(), s, nil, start.Add(6*time.Minute))
	now := start.Add(pool.StaleUsageMaxAge + time.Minute)
	s.UpdatedAt = now.Format(time.RFC3339)
	m.poll(t.Context(), s, nil, now)
	f.want(t, staleUsage)
	a.Error = ""
	a.UsageAt = &s.UpdatedAt
	m.poll(t.Context(), s, nil, now)
	f.want(t, paidOff(pool.ProviderClaude), checkedAgain(pool.ProviderClaude))

	a.Usage = nil
	a.UsageAt = nil
	until := now.Add(time.Hour).Format(time.RFC3339)
	a.PausedUntil = &until
	m.poll(t.Context(), s, nil, now)
	m.poll(t.Context(), s, nil, now.Add(failureDelay))
	f.want(t)
	m.poll(t.Context(), s, nil, now.Add(pool.StaleUsageMaxAge))
	f.want(t, paidUnknown(pool.ProviderClaude), staleUsage)
}

func TestBoundedMemoryAndInvalidFile(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.path, []byte(private), 0o644); err != nil {
		t.Fatal(err)
	}
	m = f.monitor(t, dir)
	s := snapshot(start)
	for i := range maxAccounts + 1 {
		s.Accounts = append(s.Accounts, pool.AccountStatus{
			Name: fmt.Sprint(i), Provider: pool.ProviderCodex, State: pool.StateSignedOut,
		})
	}
	var watches []pool.ModelWatch
	for i := range maxWatches + 1 {
		watches = append(watches, pool.ModelWatch{Model: fmt.Sprint(i), CreatedAt: s.UpdatedAt})
	}
	until := start.Add(time.Hour).UnixMilli()
	for i := range maxWindows + 1 {
		s.Accounts[0].Usage.Scoped = append(s.Accounts[0].Usage.Scoped, pool.ScopedLimit{
			Model: fmt.Sprint(i), ResetsAt: &until,
		})
	}
	m.poll(t.Context(), s, watches, start)
	f.want(t, login, reset)
	checkPrivacy(t, m, &f)
	m = f.monitor(t, dir)
	if len(m.Windows) != maxWindows || len(m.Watches) != maxWatches || len(m.Accounts) != maxAccounts {
		t.Fatal("state was not bounded or could not be reloaded")
	}
	m.poll(t.Context(), s, watches, start)
	f.want(t)
}

func TestNativeCommandArgumentsOnly(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/fake;tcp:host=invalid")
	t.Setenv("SECRET", private)
	const body = "quotes \" $(false) ' &"
	for _, platform := range []string{"darwin", "linux"} {
		cmd := command(t.Context(), platform, body) // Inspect only. Never execute.
		if cmd.Args[len(cmd.Args)-1] != body || strings.Contains(strings.Join(cmd.Args[:len(cmd.Args)-1], " "), body) {
			t.Fatalf("body was not passed as one argument: %q", cmd.Args)
		}
		env := strings.Join(cmd.Env, " ")
		if strings.Contains(env, private) || strings.Contains(env, "tcp:") {
			t.Fatal("unexpected child environment")
		}
		want := map[string]string{"darwin": "/usr/bin/osascript", "linux": "/usr/bin/notify-send"}
		if cmd.Path != want[platform] {
			t.Fatalf("unexpected utility %q", cmd.Path)
		}
	}
}

func TestRecoveryRetryExpiresAtOriginalDeadline(t *testing.T) {
	dir := t.TempDir()
	f := fake{fail: recovered}
	m := f.monitor(t, dir)
	w := []pool.ModelWatch{{Model: private, CreatedAt: start.Format(time.RFC3339)}}
	for _, now := range []time.Time{start, start.Add(29 * time.Minute)} {
		m.poll(t.Context(), snapshot(now), w, now)
		f.want(t, recovered)
	}
	m = f.monitor(t, dir)
	f.fail = ""
	now := start.Add(pool.StaleUsageMaxAge)
	m.poll(t.Context(), snapshot(now), nil, now)
	f.want(t)
	if len(m.Watches) != 0 {
		t.Fatal("expired watch retained after restart")
	}
}

func TestPrivateNotificationState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix metadata")
	}
	var f fake
	dir := t.TempDir()
	m := f.monitor(t, dir)
	m.Health.Reported = true
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(m.path, m.path+".other"); err != nil {
		t.Fatal(err)
	}
	if f.monitor(t, dir).Health.Reported {
		t.Error("restored shared notification state")
	}
}

func TestMessagesNameTheProviderAndNothingElse(t *testing.T) {
	for got, want := range map[string]string{
		signInAgain(pool.ProviderClaude):       "A Claude account needs you to sign in again.",
		unchecked(pool.ProviderXAI):            "An xAI account's usage has not been checked for 30 minutes.",
		checkedAgain(pool.ProviderAntigravity): "A Google account's usage can be checked again.",
		NobodyLeft(pool.ProviderClaude):        "No Claude account can take requests.",
		RunningAgain(pool.ProviderClaude):      "Claude can take requests again.",
		onlyCredits(pool.ProviderCodex):        "Codex can only run on credits now.",
		withoutCredits(pool.ProviderCodex):     "Codex can run without credits again.",
		paidOn(pool.ProviderClaude):            "A Claude account has paid extra usage on. Requests may cost money.",
		paidUnknown(pool.ProviderClaude):       "Conduit cannot tell whether a Claude account has paid extra usage on.",
		paidOff(pool.ProviderClaude):           "A Claude account has paid extra usage off.",
		resetsSoon(pool.ProviderCodex):         "A Codex account has allowance left that resets soon.",
		modelBack(pool.ProviderXAI):            "An xAI model you are waiting for can run again.",
		modelOnCredits(pool.ProviderCodex):     "A Codex model you are waiting for can run again, but only on credits.",
		// A file can say anything. Its words do not reach the lock screen.
		NobodyLeft(private):   "No account can take requests.",
		RunningAgain(private): "Conduit can take requests again.",
		Account(private):      "An account",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Running on credits and having nobody left are two different things to hear about.
func TestCreditsOnlyThenNobodyThenBack(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	step := func(state pool.AccountState, want ...string) {
		t.Helper()
		s := snapshot(start)
		s.Accounts[0].State = state
		m.poll(t.Context(), s, nil, start)
		m = f.monitor(t, dir)
		m.poll(t.Context(), s, nil, start)
		f.want(t, want...)
	}
	step(pool.StateCredits, onlyCredits(pool.ProviderCodex))
	step(pool.StateReady, withoutCredits(pool.ProviderCodex))
	step(pool.StateCredits, onlyCredits(pool.ProviderCodex))
	step(pool.StateExhausted, unavailable)
	step(pool.StateCredits)
	step(pool.StateReady, available)
	step(pool.StateReady)
	checkPrivacy(t, m, &f)
}

// Conduit used something up that cannot come back, so it says so, once.
func TestAutomaticResetIsTold(t *testing.T) {
	dir := t.TempDir()
	var f fake
	m := f.monitor(t, dir)
	s := snapshot(start)
	at := func(now time.Time, automatic bool) *pool.ResetUse {
		return &pool.ResetUse{ID: private, At: now.Format(time.RFC3339), Automatic: automatic}
	}
	s.Accounts[0].LastReset = at(start.Add(-time.Minute), false)
	m.poll(t.Context(), s, nil, start)
	f.want(t) // The reader did that one.
	s.Accounts[0].LastReset = at(start.Add(-2*time.Hour), true)
	m.poll(t.Context(), s, nil, start)
	f.want(t) // Old news.
	told := usedReset(pool.ProviderCodex)
	s.Accounts[0].LastReset = at(start.Add(-time.Minute), true)
	m.poll(t.Context(), s, nil, start)
	f.want(t, told)
	m.poll(t.Context(), s, nil, start.Add(time.Minute))
	m = f.monitor(t, dir)
	m.poll(t.Context(), s, nil, start.Add(2*time.Minute))
	f.want(t)
	s.Accounts[0].LastReset = at(start.Add(3*time.Minute), true)
	m.poll(t.Context(), s, nil, start.Add(3*time.Minute))
	f.want(t, told)
	if told != "Conduit used a banked reset. A Codex account is refilled." || strings.Contains(f.log.String(), private) {
		t.Errorf("said %q, logged %q", told, f.log.String())
	}
}
