package ops

import (
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

func TestDemoDayIsTheSameEveryTimeAndNewestFirst(t *testing.T) {
	now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
	first, second := demoDay(now), demoDay(now)
	if len(first) < 80 || len(first) != len(second) {
		t.Fatalf("requests = %d and %d", len(first), len(second))
	}
	seen := map[string]bool{}
	trouble := map[string]int{}
	for i, r := range first {
		if r.ID != second[i].ID || r.LatencyMs != second[i].LatencyMs || r.CompletedAt != second[i].CompletedAt {
			t.Fatalf("request %d differs between two runs", i)
		}
		if seen[r.ID] {
			t.Fatalf("%s appears twice", r.ID)
		}
		seen[r.ID] = true
		if i > 0 && r.CompletedAt > first[i-1].CompletedAt {
			t.Fatalf("request %d is newer than the one before it", i)
		}
		if r.Status != "success" {
			trouble[r.Status]++
		}
	}
	if trouble["failed"] != 1 || trouble["aborted"] != 1 {
		t.Fatalf("trouble = %v", trouble)
	}
	// The hand-written requests are the newest, so the page still opens on them.
	at, err := time.Parse(time.RFC3339, first[0].CompletedAt)
	if err != nil || now.Sub(at) < 20*time.Minute {
		t.Fatalf("the newest is %s old, %v", now.Sub(at), err)
	}
}

// The live controller keeps the state of the last good check and only marks the readings
// old. A demo that said "unknown" instead would hide what the page does with that.
func TestDemoStaleHasTheShapeOfALivePool(t *testing.T) {
	d := BuildDemoData("stale", time.Now())
	ready := 0
	for _, a := range d.Pool.Accounts {
		if !a.Stale {
			t.Fatalf("%s is not stale", a.Name)
		}
		if a.State == "ready" {
			ready++
		}
	}
	if ready == 0 || !d.Pool.Health.Stale {
		t.Fatalf("ready = %d, stale = %v", ready, d.Pool.Health.Stale)
	}
	for _, m := range d.Availability {
		if m.EligibleCount != 0 {
			t.Fatalf("%s can still run", m.ID)
		}
	}
	if len(d.ResetWindows) != 0 {
		t.Fatalf("reset windows = %v", d.ResetWindows)
	}
}

func TestOverrideEndedNamesTheAccount(t *testing.T) {
	for kind, want := range map[pool.OverrideKind][2]string{
		pool.OverridePin:   {"The pin on Codex · Reserve ended", "Codex is back to automatic."},
		pool.OverridePause: {"The pause on Codex · Reserve ended", "It is back in line."},
	} {
		ev := overrideEnded(pool.Override{Kind: kind, Provider: pool.ProviderCodex}, "Codex · Reserve", nil)
		if ev.Title != want[0] || ev.Detail != want[1] {
			t.Errorf("%s: %q, %q", kind, ev.Title, ev.Detail)
		}
	}
}
