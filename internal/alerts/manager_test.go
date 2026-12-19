package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

func openTestManager(t *testing.T, dir string) *Manager {
	t.Helper()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func testConfig(m *Manager) Config {
	return Config{
		Revision: m.View(true).Revision,
		Webhooks: []Webhook{{ID: "home", Name: "Home sink", URL: "https://example.com/hooks/private-url?token=hidden", Secret: "a-private-signing-secret"}},
		Rules:    []Rule{{ID: "low", Name: "Private rule name", Enabled: true, Kind: "low_credits", Provider: "codex", Pinned: true, Threshold: 10000, CooldownMinutes: 10, Recovery: true, Desktop: true, Webhooks: []string{"home"}}},
	}
}

func testReading(now time.Time, balance float64) pool.PoolSnapshot {
	at := now.UTC().Format(time.RFC3339)
	return pool.PoolSnapshot{UpdatedAt: at, Health: pool.PoolHealth{Enabled: true, LastSuccessAt: at},
		Accounts: []pool.AccountStatus{{
			ID: "pinned", Name: "private-account@example.test.json", Provider: pool.ProviderCodex, State: pool.StateCredits, UsageAt: &at,
			Manual: &pool.ManualRule{Kind: "pinned", AllowCredits: true},
			Usage:  &pool.Usage{Provider: pool.ProviderCodex, Weekly: &pool.UsageWindow{UsedPercent: 100}, Credits: &pool.CreditInfo{Balance: &balance, HasCredits: true}},
		}}}
}

func TestIncidentsSurviveRestartAndRespectUnknownRecoveryAndCooldown(t *testing.T) {
	dir := t.TempDir()
	m := openTestManager(t, dir)
	c := testConfig(m)
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(c); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale write: %v", err)
	}
	t0 := time.Now().UTC()
	observe := func(dt time.Duration, balance float64, stale bool) {
		t.Helper()
		now := t0.Add(dt)
		snap := testReading(now, balance)
		snap.Accounts[0].Stale = stale
		if err := m.Observe(snap, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	observe(0, 10001, false)
	if m.Count() != 0 {
		t.Fatal("premature alert")
	}
	observe(time.Minute, 10000, false)
	if v := m.View(false); len(v.Active) != 1 || len(v.History) != 1 || len(v.History[0].Deliveries) != 2 {
		t.Fatalf("initial alert %+v", v)
	}
	info, err := os.Stat(filepath.Join(dir, "state", "alerts.json"))
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected private state: %v %v", info, err)
	}
	m = openTestManager(t, dir)
	observe(2*time.Minute, 9900, false)
	observe(3*time.Minute, 20000, true)
	if m.Count() != 1 || len(m.View(true).History) != 1 {
		t.Fatal("restart or stale reading produced a duplicate or false recovery")
	}
	observe(4*time.Minute, 22000, false)
	v := m.View(true)
	if m.Count() != 0 || len(v.History) != 2 || v.History[0].Phase != "recovered" || len(v.History[0].Deliveries) != 2 || v.History[1].Deliveries[0].Status != "canceled" {
		t.Fatalf("recovery %+v", v)
	}
	observe(5*time.Minute, 9500, false)
	if m.Count() != 0 || len(m.View(true).History) != 2 {
		t.Fatal("ignored cooldown")
	}
	observe(11*time.Minute, 9500, false)
	observe(32*time.Minute, 9200, false)
	if m.Count() != 1 || len(m.View(true).History) != 3 {
		t.Fatal("did not fire exactly once when cooldown elapsed")
	}
	pin := testReading(t0, 9200)
	pin.Accounts[0].Manual = nil
	if err := m.Observe(pin, nil, nil, t0); err != nil || m.Count() != 0 || len(m.View(true).History) != 3 {
		t.Fatal("unpin left a phantom incident or reported a recovery")
	}
}

func TestConfigWriteOnlySecretsAndQueuedWorkIsolation(t *testing.T) {
	dir := t.TempDir()
	m := openTestManager(t, dir)
	c := testConfig(m)
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := m.Observe(testReading(now, 1), nil, nil, now); err != nil {
		t.Fatal(err)
	}
	v := m.View(true)
	if len(v.History) != 1 || v.Webhooks[0].Host != "example.com" {
		t.Fatal("missing event or host")
	}
	data, _ := json.Marshal(v)
	body := string(payload(v.History[0]))
	for _, s := range []string{"private-url", "hidden", "a-private-signing-secret"} {
		if strings.Contains(string(data)+body, s) {
			t.Fatal("private destination data in response")
		}
	}
	for _, s := range []string{"Home sink", "example.com", "private-account", "Private rule name", "example.test", "10000"} {
		if s != "10000" && strings.Contains(body, s) {
			t.Fatal("local data leaked to webhook")
		}
		if strings.Contains(desktopMessage(v.History[0]), s) {
			t.Fatal("local data leaked to desktop")
		}
	}
	if !strings.Contains(body, `"value":1`) || !strings.Contains(body, `"phase":"firing"`) {
		t.Fatal("missing webhook action or value")
	}
	c = testConfig(m)
	c.Webhooks[0].URL = ""
	c.Webhooks[0].Secret = ""
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	m = openTestManager(t, dir)
	j, ok := m.nextJob(now, map[string]bool{"": true})
	if !ok || j.hook.Secret == "" || j.hook.URL == "" {
		t.Fatal("lost destination on unrelated edit")
	}
	c = testConfig(m)
	c.Webhooks[0].URL = "https://example.net/new"
	c.Webhooks[0].Secret = ""
	if err := m.Save(c); err == nil {
		t.Fatal("reused signing key for changed endpoint")
	}
	c.Webhooks[0].Secret = "different-signing-secret"
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	if _, ok = m.nextJob(now, map[string]bool{"": true}); ok {
		t.Fatal("old event routed to a replacement URL")
	}
	if err := m.finish(result{id: j.event.ID, hookID: j.hook.ID, success: true}, now); err != nil {
		t.Fatal(err)
	}
	if m.View(true).History[0].Deliveries[1].Status != "canceled" {
		t.Fatal("late completion undid cancellation")
	}
	c = testConfig(m)
	c.Rules[0].Enabled = false
	if err := m.Save(c); err != nil || m.Count() != 0 {
		t.Fatal("disable failed")
	}
	if _, ok = m.nextJob(now, nil); ok {
		t.Fatal("disabled rule still delivering")
	}
}

func TestDeliveryRetriesAndTestRateLimit(t *testing.T) {
	dir := t.TempDir()
	m := openTestManager(t, dir)
	if err := m.Save(testConfig(m)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	v := m.View(true)
	if err := m.Test(v.Revision, "home", now); err != nil {
		t.Fatal(err)
	}
	if err := m.Test(v.Revision, "home", now); !errors.Is(err, ErrRate) {
		t.Fatal("test spam allowed")
	}
	for n, delay := range []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute, 0} {
		m = openTestManager(t, dir)
		j, ok := m.nextJob(now, nil)
		if !ok || j.event.Phase != "test" {
			t.Fatal("missing attempt", n)
		}
		if err := m.finish(result{id: j.event.ID, hookID: j.hook.ID, code: 503, retry: true}, now); err != nil {
			t.Fatal(err)
		}
		d := m.View(false).History[0].Deliveries[0]
		if d.Attempts != n+1 || d.HTTPStatus != 503 {
			t.Fatalf("lost attempt %+v", d)
		}
		if delay > 0 && (d.Status != "retrying" || !d.NextAttemptAt.Equal(now.Add(delay))) {
			t.Fatalf("retry %+v", d)
		}
		if delay == 0 && (d.Status != "failed" || d.NextAttemptAt != nil) {
			t.Fatalf("permanent failure %+v", d)
		}
		if _, ok := m.nextJob(now, nil); ok {
			t.Fatal("retried too early")
		}
		now = now.Add(delay)
	}
	if err := m.Test(v.Revision, "home", now); err != nil {
		t.Fatal(err)
	}
	j, _ := m.nextJob(now, nil)
	if err := m.finish(result{id: j.event.ID, hookID: j.hook.ID, code: 204, success: true}, now); err != nil {
		t.Fatal(err)
	}
	if m.View(false).History[0].Deliveries[0].Status != "delivered" {
		t.Fatal("success not recorded")
	}
}

func TestUnsafeConfigurationAndFailedSaveLeaveStateUntouched(t *testing.T) {
	dir := t.TempDir()
	m := openTestManager(t, dir)
	initial := m.View(true).Revision
	for _, bad := range []func(*Config){
		func(c *Config) { c.Webhooks = nil },
		func(c *Config) { c.Rules = nil },
		func(c *Config) { c.Rules = append(c.Rules, c.Rules[0]) },
		func(c *Config) { c.Webhooks = append(c.Webhooks, c.Webhooks[0]) },
		func(c *Config) { c.Rules[0].Threshold = -1 },
		func(c *Config) { c.Rules[0].Kind = "unsupported" },
		func(c *Config) { c.Rules[0].Name = "  " },
		func(c *Config) { c.Rules[0].CooldownMinutes = -1 },
		func(c *Config) { c.Rules[0].ID = "../escape" },
		func(c *Config) { c.Rules[0].Webhooks = []string{"missing"} },
		func(c *Config) { c.Webhooks[0].URL = "http://localhost/private" },
		func(c *Config) { c.Webhooks[0].Secret = "short" },
	} {
		c := testConfig(m)
		bad(&c)
		if m.Save(c) == nil {
			t.Fatal("accepted invalid config")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("block directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(m.Save(testConfig(m)), ErrStorage) || initial != m.View(true).Revision {
		t.Fatal("failed save was published")
	}
}

func TestDeliveryWorkerExpiresOldWorkOffline(t *testing.T) {
	m := openTestManager(t, t.TempDir())
	if err := m.Save(testConfig(m)); err != nil {
		t.Fatal(err)
	}
	if err := m.Test(m.View(true).Revision, "home", time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, nil, nil, slog.Default()) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if m.View(true).History[0].Deliveries[0].Status == "failed" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("expired pending job not retired")
}

func TestDelayedRecoveryCanceledDuringCooldown(t *testing.T) {
	for _, unpin := range []bool{false, true} {
		m := openTestManager(t, t.TempDir())
		c := testConfig(m)
		if err := m.Save(c); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		for i, balance := range []float64{100, 11000} {
			at := now.Add(time.Duration(i) * time.Minute)
			if err := m.Observe(testReading(at, balance), nil, nil, at); err != nil {
				t.Fatal(err)
			}
		}
		e := m.View(true).History[0]
		if e.Phase != "recovered" {
			t.Fatal("expected a recovery")
		}
		if err := m.finish(result{id: e.ID, hookID: "home", code: 429, retry: true}, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		at := now.Add(time.Minute + time.Second)
		snap := testReading(at, 250)
		if unpin {
			snap.Accounts[0].Manual = nil
		}
		if err := m.Observe(snap, nil, nil, at); err != nil {
			t.Fatal(err)
		}
		if _, ok := m.nextJob(at.Add(time.Hour), nil); ok {
			t.Fatal("stale recovery remained queued")
		}
		for _, d := range m.View(true).History[0].Deliveries {
			if d.Status != "canceled" {
				t.Fatal("uncanceled recovery", d)
			}
		}
	}
}

func TestRejectCorruptDeliveryState(t *testing.T) {
	for _, corrupt := range []func(*state){
		func(s *state) { s.History[0].Deliveries[0].WebhookID = "gone" },
		func(s *state) { s.History[0].Deliveries[0].Attempts = -1 },
		func(s *state) { s.History = append(s.History, s.History[0]) },
	} {
		dir := t.TempDir()
		m := openTestManager(t, dir)
		if err := m.Save(testConfig(m)); err != nil {
			t.Fatal(err)
		}
		if err := m.Test(m.View(true).Revision, "home", time.Now()); err != nil {
			t.Fatal(err)
		}
		corrupt(&m.state)
		if err := m.commit(m.state); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir); !errors.Is(err, ErrStorage) {
			t.Fatal("loaded corrupt state")
		}
	}
}

func TestQuietHoursKeepHistoryAndMutePendingRetries(t *testing.T) {
	m := openTestManager(t, t.TempDir())
	c := testConfig(m)
	for _, bad := range []string{"", "9:15", "26:00", "22:00"} {
		c.Rules[0].QuietStart, c.Rules[0].QuietEnd = "22:00", bad
		if err := m.Save(c); err == nil {
			t.Fatalf("accepted invalid end time %q", bad)
		}
	}
	c.Rules[0].QuietEnd = "07:00"
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	at := func(h, minute int) time.Time { return time.Date(2026, 12, 14, h, minute, 0, 0, time.Local) }
	for _, h := range []int{0, 6, 7, 12, 21, 22, 23} {
		if c.Rules[0].quiet(at(h, 0)) != (h < 7 || h >= 22) {
			t.Fatalf("bad schedule at %d", h)
		}
	}
	observe := func(now time.Time, balance float64) {
		if err := m.Observe(testReading(now, balance), nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	observe(at(6, 0), 5)
	if _, ok := m.nextJob(at(7, 0), nil); ok || m.Count() != 1 || m.View(true).History[0].Deliveries[0].Status != "muted" {
		t.Fatal("quiet alert was not recorded and muted")
	}
	observe(at(10, 0), 20000)
	observe(at(21, 59), 100)
	j, ok := m.nextJob(at(22, 0), nil)
	if !ok || !j.muted {
		t.Fatal("delivery escaped quiet hours")
	}
}

func TestAlertStateRequiresPrivateFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix file metadata")
	}
	dir := t.TempDir()
	m := openTestManager(t, dir)
	if err := m.Save(testConfig(m)); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(m.path, filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); !errors.Is(err, ErrStorage) {
		t.Error("loaded shared webhook credentials")
	}
}
