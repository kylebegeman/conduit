package pool

import (
	"math"
	"slices"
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
		{"used up, and it expires right after the week resets", 100, 16 * time.Hour, 16*time.Hour + 10*time.Minute, 5, 0, ResetUsedUp, ""},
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
	plan := func(u *Usage) *ResetPlan { return PlanReset(u, bankedInfo(time.Minute), automatic(5), quotaNow) }
	// The 5-hour window is spent along with the week. What it lacks is not worth the week's date.
	session := quotaNow.Add(2 * time.Hour).UnixMilli()
	u := planUsage(0, 5*day)
	u.Session = &UsageWindow{UsedPercent: 80, ResetsAt: &session}
	if got := plan(u); got.Doubt != DoubtNothingUsed {
		t.Errorf("only the 5-hour window is used: %+v", got)
	}
	u.Weekly = nil
	if got := plan(u); got.Doubt != "" {
		t.Errorf("an account with no other window: %+v", got)
	}
	// A month is judged as a month. Ten days in, a third of it has passed.
	month := planUsage(40, 20*day)
	month.Weekly.PeriodSeconds = int64((30 * day) / time.Second)
	if got := plan(month); got.Doubt != "" {
		t.Errorf("a month = %+v", got)
	}
	month.Weekly.UsedPercent = 30
	if got := plan(month); got.Doubt != DoubtLasts {
		t.Errorf("a slow month = %+v", got)
	}
	if w, _ := judgedBy(month); w.kind != "monthly" {
		t.Errorf("a month is called %s", w.kind)
	}
}

// Kept for weeks means kept. Checks come every few minutes, and none may change its mind.
func TestResetPlanDoesNotWaver(t *testing.T) {
	for _, expires := range []time.Duration{7*day + 5*time.Minute, 8 * day, 20 * day} {
		u := planUsage(100, 3*day)
		u.Weekly.FullSince = quotaNow.UnixMilli()
		for at := time.Duration(0); at < 2*day; at += 3 * time.Minute {
			if plan := PlanReset(u, bankedInfo(expires), automatic(5), quotaNow.Add(at)); plan.Why != ResetExpiring || plan.Due(quotaNow.Add(at)) {
				t.Fatalf("expires in %s: after %s it is %+v", expires, at, plan)
			}
		}
	}
}

// How long the allowance lasted is what counts, not how long the account has sat idle since.
func TestResetPlanKnowsSinceWhenItIsUsedUp(t *testing.T) {
	u := planUsage(100, 36*time.Hour) // 5.5 days into its week, used up after 2.5.
	u.Weekly.FullSince = quotaNow.Add(-3 * day).UnixMilli()
	if plan := PlanReset(u, bankedInfo(4*day), automatic(5), quotaNow); plan.Why != ResetExpiring {
		t.Errorf("it runs out again in time: %+v", plan)
	}
	u.Weekly.FullSince = quotaNow.UnixMilli()
	if plan := PlanReset(u, bankedInfo(4*day), automatic(5), quotaNow); plan.Why != ResetUsedUp {
		t.Errorf("it would not: %+v", plan)
	}
}

func TestResetPlanWithALongLead(t *testing.T) {
	plan := func(used float64, resets, expires time.Duration) *ResetPlan {
		return PlanReset(planUsage(used, resets), bankedInfo(expires), automatic(48*60), quotaNow)
	}
	if got := plan(60, 5*day, 47*time.Hour); !got.Due(quotaNow) {
		t.Errorf("a real gain is due: %+v", got)
	}
	// One percent right after a refill is no reason to spend the next one two days early.
	got := plan(1, 7*day-time.Hour, 47*time.Hour)
	if got.Due(quotaNow) || got.At != quotaNow.Add(47*time.Hour-resetFinal).Format(time.RFC3339) || got.Doubt != "" {
		t.Errorf("next to nothing = %+v", got)
	}
	if got = plan(1, 7*day-time.Hour, 9*time.Minute); !got.Due(quotaNow) {
		t.Errorf("next to nothing, in the last minutes = %+v", got)
	}
}

// played is an account whose pace, week and resets are given. Its allowance is spent hour by
// hour, and uses says whether a reset goes at a moment.
type played struct {
	pace    float64       // Weeks of allowance that are wanted in a week.
	passed  time.Duration // How much of its week is over.
	expires []time.Duration
}

// out returns how many weeks of allowance it gave until long after the last reset is gone.
// Ending at each hour of a last week evens out where the calendars happen to stand.
func (p played) out(uses func(at time.Duration, u *Usage, left []BankedReset) bool) float64 {
	const step, until = time.Hour, 35 * day
	total, given := 0.0, 0.0
	have := math.Max(0, 1-p.pace*float64(p.passed)/float64(7*day))
	next, full := 7*day-p.passed, time.Duration(float64(7*day)/p.pace)-p.passed
	var left []BankedReset
	for i, e := range p.expires {
		left = append(left, BankedReset{ID: string(rune('a' + i)), ExpiresAt: quotaNow.Add(e).Format(time.RFC3339)})
	}
	for at := time.Duration(0); at < until; at += step {
		if at >= next {
			have, next = 1, next+7*day
		}
		for len(left) > 0 && at >= p.expires[len(p.expires)-len(left)] {
			left = left[1:]
		}
		if len(left) > 0 {
			u := planUsage((1-have)*100, next)
			if have <= 0 {
				u.Weekly.FullSince = quotaNow.Add(full).UnixMilli()
			}
			if uses(at, u, left) {
				left, have, next = left[1:], 1, at+7*day
			}
		}
		take := math.Min(have, p.pace*float64(step)/float64(7*day))
		if have -= take; take > 0 && have <= 1e-9 {
			have, full = 0, at+step
		}
		given += take
		if at >= until-7*day {
			total += given
		}
	}
	return total / float64(7*day/step)
}

// The rule is a shortcut. Here it decides for accounts of every kind, as the gateway would, and
// the weeks are played out. It must never do worse than leaving the resets alone, and has to
// come close to what somebody who knew the future could get.
func TestResetPlanPlayedOut(t *testing.T) {
	worst, compared := 0.0, 0
	for _, pace := range []float64{0.6, 0.95, 1.1, 1.5, 2, 3.5, 7} {
		for _, passed := range []time.Duration{0, day, 3 * day, 6 * day} {
			for _, expires := range [][]time.Duration{{12 * time.Hour}, {3 * day}, {6 * day}, {9 * day}, {13 * day}, {5 * day, 5 * day}, {10 * day, 10 * day, 10 * day}, {4 * day, 12 * day}} {
				p := played{pace, passed, expires}
				never := p.out(func(time.Duration, *Usage, []BankedReset) bool { return false })
				var used []time.Duration
				got := p.out(func(at time.Duration, u *Usage, left []BankedReset) bool {
					// An hour is too coarse for the last five minutes, so the lead is two of them.
					due := PlanReset(u, &ResetCreditsInfo{Resets: left}, automatic(120), quotaNow.Add(at)).Due(quotaNow.Add(at))
					if due {
						used = append(used, at)
					}
					return due
				})
				// Whoever knows the future tries every sixth hour, for one reset after the other.
				best, chosen := never, []time.Duration{}
				for range expires {
					top, moment := best, time.Duration(-1)
					for m := time.Duration(0); m < expires[len(expires)-1]; m += 6 * time.Hour {
						if gives := p.out(func(at time.Duration, _ *Usage, _ []BankedReset) bool { return at == m || slices.Contains(chosen, at) }); gives > top+1e-9 {
							top, moment = gives, m
						}
					}
					if moment < 0 {
						break
					}
					best, chosen = top, append(chosen, moment)
				}
				if got < never-0.03 {
					t.Errorf("%+v: %.2f weeks, and %.2f without a reset. Used at %v", p, got, never, used)
				}
				if worst = math.Max(worst, best-got); best-got > 0.2 {
					t.Errorf("%+v: %.2f weeks, and %.2f was possible at %v. Used at %v", p, got, best, chosen, used)
				}
				compared++
			}
		}
	}
	t.Logf("%d accounts, at most %.2f weeks short of the best", compared, worst)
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
	banked := account("banked", 40, 6*day, bankedInfo(day))
	names, by := order(DefaultPolicySettings(), soon, banked)
	if names[0] != "soon" || by["banked"].ResetPlan != nil {
		t.Fatalf("automatic use is off: %v, %+v", names, by["banked"])
	}
	names, by = order(automatic(5), soon, banked)
	if names[0] != "banked" || by["banked"].ResetPlan == nil || by["soon"].ResetPlan != nil || by["banked"].Reason != "banked reset in 24h; weekly resets in 6d" {
		t.Fatalf("automatic use is on: %v, %+v", names, by["banked"])
	}
	// Weeks away, the account's own date still decides.
	if names, by = order(automatic(5), soon, account("banked", 40, 6*day, bankedInfo(20*day))); names[0] != "soon" || by["banked"].Reason != "weekly resets in 6d" {
		t.Errorf("a reset far off: %v, %+v", names, by["banked"])
	}
	// One that would be left to expire refills nothing, so nothing is lost by going later.
	if names, by = order(automatic(5), soon, account("banked", 5, 4*day, bankedInfo(day))); names[0] != "soon" || by["banked"].ResetPlan.Doubt != DoubtLasts || by["banked"].Reason != "weekly resets in 4d" {
		t.Errorf("a reset that will not be used: %v, %+v", names, by["banked"])
	}
}

func TestLeaderChangeNamesTheBankedReset(t *testing.T) {
	at := func(name string, resetsIn time.Duration, info *ResetCreditsInfo) AccountStatus {
		read := quotaNow.Format(time.RFC3339)
		return AccountStatus{ID: name, Name: name, DisplayName: name, Provider: ProviderCodex, Models: []string{"m"}, Usage: planUsage(40, resetsIn), UsageAt: &read, ResetCredits: info}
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

// Shortly before the week begins again by itself, a used up account needs no reset. The time of
// this one comes just before that, and it can wait for two days after it.
func TestResetPlanLeavesTheLastHoursOfAWeekAlone(t *testing.T) {
	for _, tc := range []struct {
		resets, expires time.Duration
		lead            int
		due             bool
	}{
		{time.Hour, 48*time.Hour + 30*time.Minute, 48 * 60, false},
		{12 * time.Hour, 50 * time.Hour, 48 * 60, false},
		{30 * time.Hour, 50 * time.Hour, 48 * 60, true}, // A day would be lost.
		{time.Hour, 30 * time.Minute, 5, true},          // It is gone before the week begins.
	} {
		u := planUsage(100, tc.resets)
		u.Weekly.FullSince = quotaNow.Add(-3 * day).UnixMilli()
		if plan := PlanReset(u, bankedInfo(tc.expires), automatic(tc.lead), quotaNow); (plan.Why == ResetUsedUp) != tc.due {
			t.Errorf("week in %s, expires in %s: %+v", tc.resets, tc.expires, plan)
		}
	}
}

// A week that is spent in two days, two days of lead, and a reset that ends shortly after the
// week begins again. Kept, it would come back for a tenth of a week, after days of nothing.
func TestResetPlanDoesNotLetAnAccountSitIdle(t *testing.T) {
	for _, hours := range []int{48, 24, 12} {
		lead := time.Duration(hours) * time.Hour
		resets := 7*day - lead + 8*time.Hour
		u := planUsage(100, resets)
		u.Weekly.FullSince = quotaNow.UnixMilli()
		if plan := PlanReset(u, bankedInfo(resets+lead-4*time.Hour), automatic(hours*60), quotaNow); plan.Why != ResetUsedUp || !plan.Due(quotaNow) {
			t.Errorf("lead %s: %+v", lead, plan)
		}
	}
}

// While the models cannot be listed, nobody knows whether all of them may spend credits.
func TestAnUnknownCatalogStopsNobody(t *testing.T) {
	u := planUsage(98, 4*day)
	balance := 50.0
	u.Credits = &CreditInfo{HasCredits: true, Balance: &balance}
	u.Weekly.StopSince = quotaNow.UnixMilli()
	settings := automatic(5)
	for _, tc := range []struct {
		models, allowed []string
		counts          bool
	}{{nil, []string{"*"}, false}, {nil, []string{"model-*"}, false}, {nil, nil, true}, {[]string{"model-a"}, []string{"model-b"}, true}} {
		settings.CodexCreditModels = tc.allowed
		if full := countStop(u, tc.models, false, settings).Weekly.FullSince != 0; full != tc.counts {
			t.Errorf("models %v, allowed %v: used up %t", tc.models, tc.allowed, full)
		}
	}
}
