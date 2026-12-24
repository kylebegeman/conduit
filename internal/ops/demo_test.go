package ops

import (
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

func TestDemoCrowdScenariosHaveTheStatedSizes(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for scenario, want := range map[string]int{"healthy": 8, "many": 24, "fleet": 40, "swarm": 64} {
		data := BuildDemoData(scenario, now)
		if got := len(data.Pool.Accounts); got != want {
			t.Errorf("%s: %d accounts, want %d", scenario, got, want)
		}
		seen := map[string]bool{}
		ready := map[pool.Provider]int{}
		for _, account := range data.Pool.Accounts {
			if seen[account.ID] {
				t.Errorf("%s: account id %q appears twice", scenario, account.ID)
			}
			seen[account.ID] = true
			if account.Usage == nil || account.Usage.Weekly == nil {
				t.Errorf("%s: %s has no weekly reading", scenario, account.ID)
			}
			if account.State == "ready" {
				ready[account.Provider]++
			}
			if len(data.HistoryByAcct[account.ID]) == 0 {
				t.Errorf("%s: %s has no recorded readings", scenario, account.ID)
			}
		}
		// A large pool is still a healthy one: every provider keeps accounts ready.
		for provider, total := range demoCrowds[scenario] {
			if ready[provider] < total/2 {
				t.Errorf("%s: only %d of %d %s accounts are ready", scenario, ready[provider], total, provider)
			}
		}
	}
}

func TestDemoCrowdIsTheSameOnEveryRun(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	first, second := BuildDemoData("fleet", now), BuildDemoData("fleet", now)
	for i, account := range first.Pool.Accounts {
		other := second.Pool.Accounts[i]
		if account.ID != other.ID || account.State != other.State || account.Usage.Weekly.UsedPercent != other.Usage.Weekly.UsedPercent {
			t.Fatalf("account %d differs between runs: %s/%s", i, account.ID, other.ID)
		}
	}
}

// A demo left open looks like a live pool: read every three minutes, with the same accounts,
// resets and requests behind it until the sample data is drawn again.
func TestDemoReadingsKeepUpWithTheClock(t *testing.T) {
	drawn := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	first := buildDemoData("healthy", drawn, nil, drawn)
	for minute := range 11 {
		at := drawn.Add(time.Duration(minute) * time.Minute)
		d := buildDemoData("healthy", drawn, nil, at)
		read, err := time.Parse(time.RFC3339Nano, d.Pool.Health.LastSuccessAt)
		next, err2 := time.Parse(time.RFC3339, d.Pool.Health.NextScheduledAt)
		if err != nil || err2 != nil || read.After(at) || at.Sub(read) >= 3*time.Minute || !next.After(at) {
			t.Errorf("after %d minutes the last check was %s and the next is %s", minute, d.Pool.Health.LastSuccessAt, d.Pool.Health.NextScheduledAt)
		}
		for i, account := range d.Pool.Accounts {
			was := first.Pool.Accounts[i]
			history := d.HistoryByAcct[account.ID]
			if account.State != was.State || account.Usage.Weekly.UsedPercent != was.Usage.Weekly.UsedPercent || *account.Usage.Weekly.ResetsAt != *was.Usage.Weekly.ResetsAt {
				t.Errorf("after %d minutes %s changed by itself", minute, account.ID)
			}
			if *account.UsageAt != d.Pool.Health.LastSuccessAt || history[len(history)-1].At != read.UnixMilli() {
				t.Errorf("after %d minutes the reading of %s and its history disagree", minute, account.ID)
			}
		}
	}
	later := drawn.Add(9 * time.Minute)
	if d := buildDemoData("stale", drawn, nil, later); !d.Pool.Health.Stale || d.Pool.Health.LastSuccessAt != drawn.Add(-46*time.Minute).Format(time.RFC3339Nano) {
		t.Errorf("the stale demo read itself again: %+v", d.Pool.Health)
	}
}
