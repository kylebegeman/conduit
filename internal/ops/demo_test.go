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
