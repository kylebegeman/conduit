package pool

import (
	"math"
	"testing"
	"time"
)

const day = 24 * time.Hour

func planUsage(used float64, resetsIn time.Duration) *Usage {
	at := quotaNow.Add(resetsIn).UnixMilli()
	return &Usage{Provider: ProviderCodex, Weekly: &UsageWindow{UsedPercent: used, ResetsAt: &at}}
}

func bankedInfo(expiresIn time.Duration) *ResetCreditsInfo {
	expires := quotaNow.Add(expiresIn).Format(time.RFC3339)
	return &ResetCreditsInfo{
		CheckedAt: quotaNow.Format(time.RFC3339), AvailableCount: 1, NextCreditID: "one", NextExpiresAt: expires,
		Resets: []BankedReset{{ID: "one", ExpiresAt: expires}},
	}
}

func automatic(lead int) PolicySettings {
	s := DefaultPolicySettings()
	s.UseBankedResets, s.BankedResetLeadMinutes = true, lead
	return s
}

func TestResetPlan(t *testing.T) {
	for _, tc := range []struct {
		name            string
		used            float64
		resets, expires time.Duration
		lead            int
		at              time.Duration // from now
		why, doubt      string
	}{
		{"five minutes before it expires", 60, 5 * day, 3 * day, 5, 3*day - 5*time.Minute, ResetExpiring, ""},
		{"a longer lead", 60, 5 * day, 3 * day, 360, 3*day - 6*time.Hour, ResetExpiring, ""},
		{"no lead saved yet", 60, 5 * day, 3 * day, 0, 3*day - 5*time.Minute, ResetExpiring, ""},
		{"inside the last minutes", 60, 5 * day, 2 * time.Minute, 5, 0, ResetExpiring, ""},
		{"nothing used", 0, 5 * day, 2 * time.Minute, 5, 0, ResetExpiring, DoubtNothingUsed},
		// Half used with a day to go: the week that is about to begin is worth more.
		{"it would move the week back", 50, day, 2 * time.Minute, 5, 0, ResetExpiring, DoubtLasts},
		{"used up, and it expires before the week resets", 100, 4 * day, 2 * day, 5, 0, ResetUsedUp, ""},
		{"used up with weeks to go", 100, 3 * day, 20 * day, 5, 20*day - 5*time.Minute, ResetExpiring, ""},
		{"used up, and it would expire a day into the next week", 100, 3 * day, 4 * day, 5, 0, ResetUsedUp, ""},
		{"used up an hour before the week resets", 100, time.Hour, day, 5, day - 5*time.Minute, ResetExpiring, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := PlanReset(planUsage(tc.used, tc.resets), bankedInfo(tc.expires), automatic(tc.lead), quotaNow)
			want := ResetPlan{ID: "one", ExpiresAt: quotaNow.Add(tc.expires).Format(time.RFC3339), At: quotaNow.Add(tc.at).Format(time.RFC3339), Why: tc.why, Doubt: tc.doubt}
			if plan == nil {
				t.Fatal("no plan")
			}
			got := *plan
			if got.last = want.last; got != want {
				t.Fatalf("plan = %+v, want %+v", got, want)
			}
			if due := tc.at == 0 && tc.doubt == ""; plan.Due(quotaNow) != due {
				t.Errorf("due = %v", !due)
			}
		})
	}
}

func TestResetPlanNeedsPermissionAndEvidence(t *testing.T) {
	u := planUsage(100, 4*day)
	off, dry := DefaultPolicySettings(), automatic(5)
	dry.DryRun = true
	unread, endless := bankedInfo(day), bankedInfo(day)
	unread.Error, endless.Resets[0].ExpiresAt = "unavailable", ""
	for name, plan := range map[string]*ResetPlan{
		"off by default":      PlanReset(u, bankedInfo(day), off, quotaNow),
		"a dry run":           PlanReset(u, bankedInfo(day), dry, quotaNow),
		"no reading":          PlanReset(nil, bankedInfo(day), automatic(5), quotaNow),
		"no balance":          PlanReset(u, nil, automatic(5), quotaNow),
		"an unread balance":   PlanReset(u, unread, automatic(5), quotaNow),
		"one without an end":  PlanReset(u, endless, automatic(5), quotaNow),
		"one that has ended":  PlanReset(u, bankedInfo(-time.Minute), automatic(5), quotaNow),
		"nothing banked here": PlanReset(u, &ResetCreditsInfo{CheckedAt: quotaNow.Format(time.RFC3339)}, automatic(5), quotaNow),
	} {
		if plan != nil || plan.Due(quotaNow) {
			t.Errorf("%s: %+v", name, plan)
		}
	}
	// The one that expires first goes first, whatever order the provider lists them in.
	two := bankedInfo(9 * day)
	two.Resets = append(two.Resets, BankedReset{ID: "sooner", ExpiresAt: quotaNow.Add(3 * day).Format(time.RFC3339)})
	if plan := PlanReset(planUsage(40, 6*day), two, automatic(5), quotaNow); plan == nil || plan.ID != "sooner" {
		t.Errorf("first to expire = %+v", plan)
	}
}

func TestResetPlanWindows(t *testing.T) {
	// The 5-hour window decides only where nothing of the week is gone.
	session := quotaNow.Add(2 * time.Hour).UnixMilli()
	u := planUsage(0, 5*day)
	u.Session = &UsageWindow{UsedPercent: 80, ResetsAt: &session}
	if plan := PlanReset(u, bankedInfo(time.Minute), automatic(5), quotaNow); plan.Doubt != "" {
		t.Errorf("only the 5-hour window is used: %+v", plan)
	}
	u.Weekly.UsedPercent = 10
	if plan := PlanReset(u, bankedInfo(time.Minute), automatic(5), quotaNow); plan.Doubt != DoubtLasts {
		t.Errorf("a full window in a week that lasts: %+v", plan)
	}
	// A month is judged as a month. Ten days in, a third of it has passed.
	month := planUsage(40, 20*day)
	month.Weekly.PeriodSeconds = int64((30 * day) / time.Second)
	if plan := PlanReset(month, bankedInfo(time.Minute), automatic(5), quotaNow); plan.Doubt != "" {
		t.Errorf("a month = %+v", plan)
	}
	month.Weekly.UsedPercent = 30
	if plan := PlanReset(month, bankedInfo(time.Minute), automatic(5), quotaNow); plan.Doubt != DoubtLasts {
		t.Errorf("a slow month = %+v", plan)
	}
}

// The rules above are shortcuts. This plays the weeks forward hour by hour instead, for an
// account that is used as fast as it was this week, and checks that they pick the better one.
func TestResetRulesAgreeWithPlayingItOut(t *testing.T) {
	const week = 7 * 24.0
	// served is how many weeks of allowance an account gives until a while from now, when it is
	// spent at a pace and a reset is used after some hours, or never. Ending at several moments
	// of the week evens out where each calendar happens to stand.
	served := func(pace, spent, left, use float64) float64 {
		const step = 0.25
		total := 0.0
		for end := 6 * week; end < 7*week; end += 12 {
			have, next, done := 1-spent, left, false
			for at := 0.0; at < end; at += step {
				if !done && use >= 0 && at >= use {
					have, done, next = 1, true, at+week
				}
				if at >= next {
					have, next = 1, next+week
				}
				take := math.Min(have, pace*step)
				have -= take
				total += take
			}
		}
		return total / 14
	}
	hours := func(h float64) time.Duration { return time.Duration(h * float64(time.Hour)) }
	checked := 0
	for took := 24.0; took < week; took += 24 { // How long the week's allowance lasted.
		left := week - took
		for expires := 12.0; expires <= 2*week; expires += 12 {
			w := resetWindow{kind: "weekly", used: 100, resetsAt: quotaNow.Add(hours(left)), period: 7 * day}
			got := worthNow(w, quotaNow, quotaNow.Add(hours(expires)))
			now := served(1/took, 1, left, 0)
			// Later means the next time it runs out, or the last moment if that comes first.
			later := served(1/took, 1, left, math.Min(expires, left+took))
			if diff := now - later; math.Abs(diff) < 0.04 {
				continue // Too close for hours to tell apart.
			} else if got != (diff > 0) && !(diff > 0 && left/week < minEarlyGain+0.05) {
				t.Errorf("lasted %vh, expires in %vh: now gives %.2f weeks and later %.2f, chose now = %v", took, expires, now, later, got)
			}
			checked++
		}
	}
	for used := 0.1; used < 1; used += 0.1 {
		for passed := 0.1; passed < 1; passed += 0.1 {
			if math.Abs(used-passed) < 0.05 {
				continue
			}
			left := week * (1 - passed)
			pace := used / (week * passed)
			w := []resetWindow{{kind: "weekly", used: used * 100, resetsAt: quotaNow.Add(hours(left)), period: 7 * day}}
			// At the pace so far a reset that is not worth it changes nothing. When things speed
			// up from here, it costs.
			for _, faster := range []float64{1, 3} {
				gain := served(pace*faster, used, left, 0) - served(pace*faster, used, left, -1)
				ok, _ := worthUsing(w, quotaNow)
				if ok && gain < -0.03 || !ok && gain > 0.03 && faster == 1 {
					t.Errorf("%.0f%% used, %.0f%% of the week over, pace ×%v: using it gives %.2f weeks, chose it = %v", used*100, passed*100, faster, gain, ok)
				}
				checked++
			}
		}
	}
	if checked < 150 {
		t.Fatalf("only %d cases were compared", checked)
	}
}

// What a banked reset is about to refill is lost if it is not used first.
func TestBurnOrderUsesAnAccountBeforeItsBankedReset(t *testing.T) {
	account := func(name string, used float64, resetsIn time.Duration, info *ResetCreditsInfo) AccountInput {
		return AccountInput{Name: name, Provider: ProviderCodex, Models: []string{"m"}, UsageAt: &quotaNow, Usage: planUsage(used, resetsIn), ResetCredits: info}
	}
	order := func(s PolicySettings, accounts ...AccountInput) (names []string, byName map[string]Decision) {
		byName = map[string]Decision{}
		for _, d := range Decide(accounts, s, quotaNow) {
			names, byName[d.Name] = append(names, d.Name), d
		}
		return names, byName
	}
	soon := account("soon", 10, 2*day, nil)
	banked := account("banked", 10, 6*day, bankedInfo(day))
	names, by := order(DefaultPolicySettings(), soon, banked)
	if names[0] != "soon" || by["banked"].ResetPlan != nil {
		t.Fatalf("automatic use is off: %v, %+v", names, by["banked"])
	}
	names, by = order(automatic(5), soon, banked)
	if names[0] != "banked" || by["banked"].ResetPlan == nil || by["soon"].ResetPlan != nil || by["banked"].Reason != "banked reset in 24h; weekly resets in 6d" {
		t.Fatalf("automatic use is on: %v, %+v", names, by["banked"])
	}
	// Weeks away, the account's own date still decides.
	if names, by = order(automatic(5), soon, account("banked", 10, 6*day, bankedInfo(20*day))); names[0] != "soon" || by["banked"].Reason != "weekly resets in 6d" {
		t.Errorf("a reset far off: %v, %+v", names, by["banked"])
	}
}

func TestLeaderChangeNamesTheBankedReset(t *testing.T) {
	at := func(name string, resetsIn time.Duration, info *ResetCreditsInfo) AccountStatus {
		read := quotaNow.Format(time.RFC3339)
		return AccountStatus{ID: name, Name: name, DisplayName: name, Provider: ProviderCodex, Models: []string{"m"}, Usage: planUsage(10, resetsIn), UsageAt: &read, ResetCredits: info}
	}
	decided := func(accounts ...AccountStatus) []AccountStatus {
		for _, d := range Decide(inputsOf(accounts), automatic(5), quotaNow) {
			for j := range accounts {
				if accounts[j].Name == d.Name {
					accounts[j].State, accounts[j].Priority, accounts[j].ExcludedModels, accounts[j].ResetPlan = d.State, d.Priority, d.ExcludedModels, d.ResetPlan
				}
			}
		}
		return accounts
	}
	before := decided(at("Soon", 2*day, nil), at("Banked", 6*day, nil))
	after := decided(at("Soon", 2*day, nil), at("Banked", 6*day, bankedInfo(day)))
	changes := changesBetween(before, after, map[Provider]string{ProviderCodex: "Soon"}, map[Provider]string{ProviderCodex: "Banked"}, nil, quotaNow)
	want := quotaNow.Add(day - 5*time.Minute).Format(time.RFC3339)
	if len(changes) != 1 || changes[0].Kind != ChangeLeader || changes[0].Cause != CauseBanked || changes[0].Until != want {
		t.Fatalf("changes = %+v, want until %s", changes, want)
	}
}
