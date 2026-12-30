package pool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// weekOfUse is what the nth account reports at a time: 5-hour windows that begin at a moment
// of its own, and a week that resets once.
func weekOfUse(n int, start, now time.Time) *Usage {
	minutes := int(now.Sub(start).Minutes()) + n*37
	session, week := float64(minutes%300)/3.5, float64((minutes+n*251)%10080)/110
	ends := func(period, at int) *int64 {
		ms := now.Add(time.Duration(period-at%period) * time.Minute).UnixMilli()
		return &ms
	}
	switch n % 4 {
	case 0:
		return &Usage{Provider: ProviderClaude, Session: &UsageWindow{UsedPercent: session, ResetsAt: ends(300, minutes)}, Weekly: &UsageWindow{UsedPercent: week, ResetsAt: ends(10080, minutes)}, Scoped: []ScopedLimit{{"Fable", week / 2, nil}}}
	case 1:
		// This one stops naming its window for an hour after each reset.
		u := &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: week, ResetsAt: ends(10080, minutes)}}
		if minutes%300 >= 60 {
			u.Session = &UsageWindow{UsedPercent: session, ResetsAt: ends(300, minutes)}
		}
		return u
	case 2:
		return &Usage{Provider: ProviderAntigravity, Scoped: []ScopedLimit{{"gemini-argon-1", min(100, session*1.5), nil}}, Windows: []SubscriptionWindow{
			{ID: "gemini-argon-5h", Kind: "session", UsedPercent: session}, {ID: "gemini-carbon-5h", Kind: "session", UsedPercent: session / 3}, {ID: "gemini-argon-weekly", Kind: "weekly", UsedPercent: week}}}
	default:
		return &Usage{Provider: ProviderXAI, Windows: []SubscriptionWindow{{ID: "weekly", Kind: "weekly", UsedPercent: week}}}
	}
}

func TestHistoryHoldsAWeekOfFortyAccounts(t *testing.T) {
	const accounts = 40
	dir := t.TempDir()
	start := time.Date(2026, 12, 1, 0, 1, 7, 0, time.UTC)
	now := start
	c := NewController(nil, DefaultPolicySettings(), dir, false, nil, func() time.Time { return now })
	every := time.Duration(DefaultPolicySettings().IntervalSeconds) * time.Second
	type reading struct {
		account string
		at      int64
	}
	around := map[reading]bool{} // The readings before and after each drop.
	last := map[string]HistoryPoint{}
	most := 0
	c.mu.Lock()
	for ; now.Sub(start) < 9*24*time.Hour; now = now.Add(every) {
		for n := range accounts {
			name := fmt.Sprintf("account-%02d", n)
			u := weekOfUse(n, start, now)
			c.appendHistoryLocked(name, u.Provider, u, now)
			point := c.histBuf[(c.histHead+c.histCount-1)%len(c.histBuf)]
			if before, ok := last[name]; ok && useDropped(&before, &point) {
				around[reading{name, before.At}], around[reading{name, point.At}] = true, true
			}
			last[name] = point
		}
		most = max(most, c.histCount)
	}
	now = now.Add(-every)
	c.persistStateLocked()
	c.mu.Unlock()
	t.Logf("at most %d readings", most)
	if most >= maxHistoryPoints {
		t.Errorf("the history was full at %d, so readings were lost by age", most)
	}

	points := c.History("", 168)
	byAccount := map[string][]HistoryPoint{}
	kept := map[reading]bool{}
	for i, p := range points {
		if i > 0 && p.At < points[i-1].At {
			t.Fatalf("reading %d is out of order", i)
		}
		byAccount[p.Account] = append(byAccount[p.Account], p)
		kept[reading{p.Account, p.At}] = true
	}
	if len(byAccount) != accounts {
		t.Fatalf("%d accounts have a history", len(byAccount))
	}
	age := func(at int64) time.Duration { return now.Sub(time.UnixMilli(at)) }
	for name, own := range byAccount {
		if oldest := age(own[0].At); oldest < 7*24*time.Hour-time.Hour-every {
			t.Errorf("%s: the oldest reading is %s old", name, oldest)
		}
		recent, quarters, hours := 0, map[int64]int{}, map[int64]int{}
		for _, p := range own {
			// A pass runs every 15 minutes, so a reading can wait that long to be thinned.
			switch old := age(p.At); {
			case old <= historyComplete:
				recent++
			case old > historyComplete+thinEvery && old <= historyQuarterly && !around[reading{name, p.At}]:
				quarters[p.At/(15*time.Minute).Milliseconds()]++
			case old > historyQuarterly+thinEvery+time.Hour && !around[reading{name, p.At}]:
				hours[p.At/time.Hour.Milliseconds()]++
			}
		}
		if want := int(historyComplete/every) + 1; recent != want {
			t.Errorf("%s: %d readings in the last 8 hours, want %d", name, recent, want)
		}
		for step, seen := range map[string]map[int64]int{"quarter": quarters, "hour": hours} {
			for at, n := range seen {
				if n > 1 {
					t.Errorf("%s: %d readings in %s %d", name, n, step, at)
				}
			}
		}
		// Nobody has a hole in its week.
		for i := 1; i < len(own); i++ {
			limit := 2 * time.Hour
			if age(own[i-1].At) <= historyQuarterly {
				limit = 30 * time.Minute
			}
			if gap := time.Duration(own[i].At-own[i-1].At) * time.Millisecond; gap > limit {
				t.Errorf("%s: nothing for %s, %s ago", name, gap, age(own[i].At))
			}
		}
	}
	resets := 0
	for r := range around {
		if age(r.at) >= 7*24*time.Hour {
			continue
		}
		resets++
		if !kept[r] {
			t.Errorf("%s: the reading beside a reset %s ago is gone", r.account, age(r.at))
		}
	}
	if resets < 2*30*accounts/2 {
		t.Errorf("only %d readings beside a reset, the fixture is too quiet", resets)
	}

	// The file keeps its format, and opening it takes no more than the next pass would.
	saved, err := os.ReadFile(filepath.Join(dir, "state", "history.json"))
	if err != nil {
		t.Fatal(err)
	}
	again := NewController(nil, DefaultPolicySettings(), dir, false, nil, func() time.Time { return now })
	if n := len(again.History("", 168)); n < len(points)-accounts*8 {
		t.Errorf("%d readings after a restart, %d before", n, len(points))
	}
	var plain []map[string]any
	if json.Unmarshal(saved, &plain) != nil || len(plain) == 0 || plain[0]["account"] == nil || plain[0]["at"] == nil {
		t.Error("the file has another format")
	}
}

// An earlier release kept every reading, for as long as they fitted.
func TestHistoryFromDiskIsThinnedOnce(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var points []HistoryPoint
	for at := now.Add(-40 * time.Hour); !at.After(now); at = at.Add(3 * time.Minute) {
		used := float64(int(now.Sub(at).Minutes())%300) / 3 // Falls, so it drops at each reading but one.
		points = append(points, HistoryPoint{Account: "falls", Provider: ProviderCodex, At: at.UnixMilli(), SessionUsed: &used},
			HistoryPoint{Account: "flat", Provider: ProviderCodex, At: at.UnixMilli(), WeeklyUsed: new(20.0)})
	}
	// The clock was set back once, so two readings are in the wrong place.
	points[40], points[300] = points[300], points[40]
	raw, err := json.Marshal(points)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state", "history.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewController(nil, DefaultPolicySettings(), dir, false, nil, func() time.Time { return now })
	count := map[string]int{}
	all := c.History("", 168)
	for i, p := range all {
		if i > 0 && p.At < all[i-1].At {
			t.Fatal("still out of order")
		}
		count[p.Account]++
	}
	// 8 hours in full, 16 hours of quarters and 16 whole hours, and the two ends.
	if n := count["flat"]; n < 161+64+16 || n > 161+64+18 {
		t.Errorf("flat kept %d readings", n)
	}
	if n := count["falls"]; n < len(points)/2-10 {
		t.Errorf("falls kept %d of %d readings, all beside a drop", n, len(points)/2)
	}
	c.mu.Lock()
	c.thinHistoryLocked(now)
	c.mu.Unlock()
	if again := c.History("", 168); !reflect.DeepEqual(again, all) {
		t.Errorf("a second pass went from %d to %d readings", len(all), len(again))
	}
}
