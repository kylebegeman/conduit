package ops

import (
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// weekOf finds an account's week: the one reported for the whole account, or the fullest
// family of models where the provider reports each on its own.
func weekOf(account pool.AccountStatus) *pool.UsageWindow {
	if account.Usage == nil {
		return nil
	}
	week := account.Usage.Weekly
	for _, w := range account.Usage.Windows {
		if w.Kind == "weekly" && (week == nil || w.UsedPercent > week.UsedPercent) {
			week = &pool.UsageWindow{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt}
		}
	}
	return week
}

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
			if weekOf(account) == nil {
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

// Conduit uses up one account at a time, so in a large pool only the generated account in
// front has been drawn down lately. Otherwise forty paces add up, and nothing lasts a day.
func TestDemoCrowdWaitsItsTurn(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	data := BuildDemoData("fleet", now)
	moved := map[pool.Provider]int{}
	for _, account := range data.Pool.Accounts[8:] {
		week := func(p pool.HistoryPoint) float64 {
			if p.WeeklyUsed != nil {
				return *p.WeeklyUsed
			}
			for _, window := range p.Windows {
				if window.Kind == "weekly" {
					return window.UsedPercent
				}
			}
			return 0
		}
		points := data.HistoryByAcct[account.ID]
		if last, before := week(points[len(points)-1]), week(points[len(points)-5]); last > before {
			moved[account.Provider]++
		}
	}
	for provider, n := range moved {
		if n > 1 {
			t.Errorf("%d generated %s accounts were used in the last hour", n, provider)
		}
	}
}

func TestDemoCrowdIsTheSameOnEveryRun(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	first, second := BuildDemoData("fleet", now), BuildDemoData("fleet", now)
	for i, account := range first.Pool.Accounts {
		other := second.Pool.Accounts[i]
		if account.ID != other.ID || account.State != other.State || weekOf(account).UsedPercent != weekOf(other).UsedPercent {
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
			if week, before := weekOf(account), weekOf(was); account.State != was.State || week.UsedPercent != before.UsedPercent || *week.ResetsAt != *before.ResetsAt {
				t.Errorf("after %d minutes %s changed by itself", minute, account.ID)
			}
			if *account.UsageAt != d.Pool.Health.LastSuccessAt || history[len(history)-1].At != read.UnixMilli() {
				t.Errorf("after %d minutes the reading of %s and its history disagree", minute, account.ID)
			}
		}
	}
	// Who can run what stays as it was drawn as well, in every scenario.
	for _, scenario := range []string{"healthy", "credits", "attention", "stale", "fleet"} {
		was := buildDemoData(scenario, drawn, nil, drawn).Availability
		for minute := range 11 {
			for i, model := range buildDemoData(scenario, drawn, nil, drawn.Add(time.Duration(minute)*time.Minute)).Availability {
				if model.State != was[i].State || model.EligibleCount != was[i].EligibleCount {
					t.Errorf("%s: after %d minutes %s went from %s to %s", scenario, minute, model.ID, was[i].State, model.State)
					break
				}
			}
		}
	}
	later := drawn.Add(9 * time.Minute)
	if d := buildDemoData("stale", drawn, nil, later); !d.Pool.Health.Stale || d.Pool.Health.LastSuccessAt != drawn.Add(-46*time.Minute).Format(time.RFC3339Nano) {
		t.Errorf("the stale demo read itself again: %+v", d.Pool.Health)
	}
}

// Readers judge a reading by evaluatedAt, which is a whole second. A reading a fraction later
// is one from the future, and nobody could take requests until the second is over.
func TestDemoReadingsAreNeverAheadOfTheirPage(t *testing.T) {
	drawn := time.Date(2026, 12, 11, 12, 0, 0, 940_000_000, time.UTC)
	connected := []demoConnection{{Provider: pool.ProviderClaude, At: drawn.Add(4 * time.Minute)}}
	for _, scenario := range []string{"healthy", "fleet", "empty"} {
		for wait := time.Duration(0); wait < 8*time.Minute; wait += 7300 * time.Millisecond {
			at := drawn.Add(wait)
			var with []demoConnection
			if !at.Before(connected[0].At) {
				with = connected
			}
			d := buildDemoData(scenario, drawn, with, at)
			page := at.Truncate(time.Second)
			for _, account := range d.Pool.Accounts {
				if account.UsageAt == nil {
					continue
				}
				if read, err := time.Parse(time.RFC3339, *account.UsageAt); err != nil || read.After(page) || read.Nanosecond() != 0 {
					t.Fatalf("%s after %s: %s was read at %s, and the page is from %s", scenario, wait, account.ID, *account.UsageAt, page)
				}
			}
			for i, model := range pool.ComputeAvailability(d.Pool.Accounts, page) {
				if model.EligibleCount != d.Availability[i].EligibleCount {
					t.Fatalf("%s after %s: %s has %d accounts, and %d by the page's clock", scenario, wait, model.ID, d.Availability[i].EligibleCount, model.EligibleCount)
				}
			}
			for name, points := range d.HistoryByAcct {
				if last := points[len(points)-1].At; last%1000 != 0 || last > page.UnixMilli() {
					t.Fatalf("%s after %s: the last reading of %s is at %d", scenario, wait, name, last)
				}
			}
		}
	}
}
