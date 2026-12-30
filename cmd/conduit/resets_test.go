package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/ops"
	"github.com/kylebegeman/conduit/internal/pool"
)

const day = 24 * time.Hour

// bankedAccount has resets that end some way from the fixture's clock, or never for 0. Its week
// began six days and six hours ago, so 89% of it has passed.
func bankedAccount(name string, week float64, ends ...time.Duration) pool.AccountStatus {
	a := codexAccount(name, 100, pool.StateReady, 28, week)
	info := &pool.ResetCreditsInfo{CheckedAt: *a.UsageAt, AvailableCount: len(ends)}
	for i, end := range ends {
		r := pool.BankedReset{ID: fmt.Sprintf("%s-%d", strings.ToLower(name), i+1)}
		if end != 0 {
			r.ExpiresAt = fixtureNow.Add(end).Format(time.RFC3339)
		}
		info.Resets = append(info.Resets, r)
	}
	a.ResetCredits, a.Usage.BankedResets = info, len(ends)
	return a
}

// resetsOf is the server's reply about some accounts, with what the core has planned for them.
func resetsOf(automatic bool, accounts ...pool.AccountStatus) resetsReply {
	settings := pool.PolicySettings{UseBankedResets: automatic, BankedResetLeadMinutes: 60}
	for i, a := range accounts {
		accounts[i].ResetPlan = pool.PlanReset(a.Usage, a.ResetCredits, settings, fixtureNow)
	}
	return resetsReply{EvaluatedAt: fixtureNow.Format(time.RFC3339), Automatic: automatic, LeadMinutes: 60, Accounts: accounts, Titles: titlesOf(accounts)}
}

func resetsText(resets resetsReply, usage usageReply) string {
	var out strings.Builder
	writeResets(&out, resets, usage)
	return out.String()
}

func in(d time.Duration) string { return moment(fixtureNow.Add(d), fixtureNow) }

func TestResetsSayWhatHappensWithEach(t *testing.T) {
	spent := bankedAccount("Spent", 100, 2*day)
	spent.Usage.Weekly.ResetsAt = at(4 * day)
	unread, fresh := bankedAccount("Unread", 60, 3*day), bankedAccount("Fresh", 0, 5*day)
	unread.ResetCredits = &pool.ResetCreditsInfo{CheckedAt: *unread.UsageAt, AvailableCount: 1, Error: "Reset credit metadata unavailable"}
	fresh.Usage.Session, fresh.Usage.Weekly.ResetsAt = nil, at(6*day)
	fast := func() pool.AccountStatus {
		a := bankedAccount("Fast", 95, 38*time.Hour)
		a.Usage.Weekly.ResetsAt = at(4 * day)
		return a
	}
	accounts := func() []pool.AccountStatus {
		return []pool.AccountStatus{unread, bankedAccount("Endless", 95, 0), bankedAccount("Slow", 54, 11*day, 20*day), fresh, fast(), spent, bankedAccount("None", 95)}
	}

	off := resetsText(resetsOf(false, accounts()...), usageReply{})
	contains(t, "off", off, "ACCOUNT BANKED FIRST EXPIRES Codex Fast 1 "+in(38*time.Hour)+" Spent 1 "+in(2*day)+" Fresh 1 "+in(5*day)+" Slow 2 "+in(11*day)+" ",
		" Endless 1 Never ", " Unread ? Not confirmed ",
		"They are left to you. Use one: conduit resets use <account> To let Conduit use them before they expire: conduit resets auto on")
	if strings.Count(off, "resets auto on") != 1 || strings.Contains(off, "CONDUIT DOES") || strings.Contains(off, "None") {
		t.Errorf("off:\n%s", off)
	}

	on := resetsText(resetsOf(true, accounts()...), usageReply{})
	contains(t, "on", on, "FIRST EXPIRES WHAT CONDUIT DOES",
		"Fast 1 "+in(38*time.Hour)+" Uses it by "+clock(fixtureNow.Add(37*time.Hour), fixtureNow)+" ",
		"Spent 1 "+in(2*day)+" Uses it now: nothing is left",
		"Fresh 1 "+in(5*day)+" Leaves it: nothing is used",
		"Slow 2 "+in(11*day)+" Decides "+in(11*day-time.Hour),
		"Endless 1 Never Leaves it to you", "Unread ? Not confirmed Reads them again first",
		"Conduit uses one sooner when the account is used up and waiting would give back less, and not at all if nothing would come back by then.",
		"It decides from 1 hour before each one expires, so this can still change. A reset begins a new week: while enough is left, it would only move the next refill back.")
	if strings.Contains(on, "left to you.") || strings.Contains(on, "auto on") {
		t.Errorf("on:\n%s", on)
	}
	assertWidth(t, "on", on)
	// Its week begins again before that, so nobody knows yet, and the table says when it will be known.
	contains(t, "another week by then", resetsText(resetsOf(true, bankedAccount("Later", 95, 38*time.Hour)), usageReply{}),
		"Later 1 "+in(38*time.Hour)+" Decides "+in(37*time.Hour)+" Conduit decides from 1 hour before each one expires")

	// Without a doubt there is nothing to explain, and in a dry run nothing happens.
	if text := resetsText(resetsOf(true, fast()), usageReply{}); strings.Contains(text, "decides") {
		t.Errorf("explained a doubt nobody has:\n%s", text)
	}
	for _, automatic := range []bool{true, false} {
		dry := resetsOf(automatic, fast())
		dry.DryRun, dry.Accounts[0].ResetPlan = true, nil
		if text := resetsText(dry, usageReply{}); !strings.Contains(text, "Dry run is on, so none of them is used, not by hand either.") || strings.Contains(text, "CONDUIT DOES") || strings.Contains(text, "Use one") {
			t.Errorf("dry run:\n%s", text)
		}
	}
	// One that was used a moment ago holds back the next.
	settling := resetsOf(true, fast())
	settling.Accounts[0].ResetPlan.Doubt = pool.DoubtSettling
	contains(t, "settling", resetsText(settling, usageReply{}), "Waits: one was just used")
	// An external pool plans with its next check, not when the switch is turned.
	late := resetsOf(true, fast())
	late.Accounts[0].ResetPlan = nil
	contains(t, "before the next check", resetsText(late, usageReply{}), "Not decided yet")
}

// The reply about resets leaves out an account whose usage could not be read. Nobody knows what
// that one has, so the list may not say that there is nothing.
func TestNoResetsIsNotTheSameAsUnread(t *testing.T) {
	const none = "No account has a banked reset.\n"
	empty := codexAccount("Empty", 100, pool.StateReady, 10, 20)
	claude := codexAccount("Studio", 100, pool.StateReady, 10, 20)
	claude.Provider, claude.UsageAt = pool.ProviderClaude, nil
	if text := resetsText(resetsOf(true), reply(empty, claude)); text != none {
		t.Errorf("nothing banked: %q", text)
	}
	if text := resetsText(resetsOf(false), usageReply{}); text != none {
		t.Errorf("without a usage reply: %q", text)
	}
	for name, change := range map[string]func(*pool.AccountStatus){
		"a failed check":              func(a *pool.AccountStatus) { a.Error = "usage: upstream HTTP 429" },
		"an old reading":              func(a *pool.AccountStatus) { a.Stale = true },
		"no reading":                  func(a *pool.AccountStatus) { a.Usage, a.UsageAt = nil, nil },
		"a reading without the count": func(a *pool.AccountStatus) { a.Usage.ResetCountUnknown = true },
		"a balance not read yet":      func(a *pool.AccountStatus) { a.Usage.BankedResets = 2 },
	} {
		a := codexAccount("Old", 100, pool.StateReady, 10, 20)
		change(&a)
		contains(t, name, resetsText(resetsOf(false), reply(empty, a)), "Codex Old ? Not confirmed They are left to you.")
	}
}

func TestResetsMentionTheLastOneUsed(t *testing.T) {
	used := func(a pool.AccountStatus, before time.Duration, use pool.ResetUse) pool.AccountStatus {
		use.At = fixtureNow.Add(-before).Format(time.RFC3339)
		a.LastReset = &use
		return a
	}
	older := used(bankedAccount("Older", 20, 9*day), 30*day, pool.ResetUse{Window: "weekly", Refilled: 90})
	contains(t, "by itself", resetsText(resetsOf(false, older, used(bankedAccount("Newer", 3), 3*time.Hour, pool.ResetUse{Automatic: true, Window: "weekly", Refilled: 62.6})), usageReply{}),
		"Older 1 ", "The last one was used 3h ago on Codex · Newer, by Conduit itself. 63% of the week came back.")
	text := resetsText(resetsOf(false, used(bankedAccount("Only", 3), 20*time.Second, pool.ResetUse{Window: "session", Refilled: 80})), usageReply{})
	if text != "No account has a banked reset.\nThe last one was used just now on Codex · Only, by hand. 80% of the 5-hour window came back.\n" {
		t.Errorf("the last one: %q", text)
	}
}

// Before anybody says yes, they read what it means for this account.
func TestWhatAResetDoesToAnAccount(t *testing.T) {
	month := bankedAccount("Month", 60, 3*day)
	month.Usage.Weekly.PeriodSeconds, month.Usage.Weekly.ResetsAt = int64(30*day/time.Second), at(20*day)
	session := bankedAccount("Session", 0, 3*day)
	session.Usage.Session.UsedPercent = 95
	quiet := bankedAccount("Quiet", 0, 3*day)
	quiet.Usage.Session.UsedPercent = 50
	undated := bankedAccount("Undated", 40, 3*day)
	undated.Usage.Weekly.ResetsAt, undated.Usage.Session = nil, nil
	waits := bankedAccount("Waits", 100, 20*day)
	waits.Usage.Weekly.ResetsAt = at(time.Hour)
	endless, paused := bankedAccount("Endless", 100, 0), bankedAccount("Paused", 100, 2*day)
	endless.Usage.Weekly.ResetsAt, paused.Usage.Weekly.ResetsAt = at(time.Hour), at(5*day)
	paused.Manual = &pool.ManualRule{Kind: "paused"}
	aWeek := "A new week begins, so the account next refills about a week from now, on " + fixtureNow.Add(7*day).Local().Format("Mon, Jan 2")
	for _, tc := range []struct {
		a     pool.AccountStatus
		pick  int
		wants []string // The paragraphs, one by one.
	}{
		{bankedAccount("Fast", 95, 38*time.Hour), 0, []string{
			"Codex · Fast has 1 banked reset, which expires " + in(38*time.Hour) + " (fast-1). This uses it.",
			"95% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(18*time.Hour) + ".",
			"This cannot be undone.",
		}},
		{bankedAccount("Slow", 54, 11*day, 20*day), 0, []string{
			"Codex · Slow has 2 banked resets. This uses the one that expires first, " + in(11*day) + " (slow-1).",
			"54% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(18*time.Hour) + ".",
			"That gives back less than waiting would: 54% of the week is used and 89% of it has passed. At this pace the rest lasts until the week resets by itself.",
			"This cannot be undone.",
		}},
		{waits, 0, []string{
			"Codex · Waits has 1 banked reset, which expires " + in(20*day) + " (waits-1). This uses it.",
			"100% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(time.Hour) + ".",
			"It can wait: the week resets by itself in 1h, and this one keeps until " + clock(fixtureNow.Add(20*day), fixtureNow) + ".",
			"This cannot be undone.",
		}},
		{endless, 0, []string{
			"Codex · Endless has 1 banked reset, which does not expire (endless-1). This uses it.",
			"100% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(time.Hour) + ".",
			"It can wait: the week resets by itself in 1h, and this one does not expire.",
			"This cannot be undone.",
		}},
		// Paused, it is lost in two days all the same.
		{paused, 0, []string{
			"Codex · Paused has 1 banked reset, which expires " + in(2*day) + " (paused-1). This uses it.",
			"100% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(5*day) + ".",
			"This cannot be undone.",
		}},
		{undated, 0, []string{
			"Codex · Undated has 1 banked reset, which expires " + in(3*day) + " (undated-1). This uses it.",
			"40% of the week comes back. " + aWeek + ".",
			"This cannot be undone.",
		}},
		{month, 0, []string{
			"Codex · Month has 1 banked reset, which expires " + in(3*day) + " (month-1). This uses it.",
			"60% of the month comes back, and 28% of the 5-hour window. A new month begins, so the account next refills about a month from now, on " + fixtureNow.Add(30*day).Local().Format("Mon, Jan 2") + ", instead of " + in(20*day) + ".",
			"This cannot be undone.",
		}},
		{session, 0, []string{
			"Codex · Session has 1 banked reset, which expires " + in(3*day) + " (session-1). This uses it.",
			"95% of the 5-hour window comes back. The week is still full, so it goes on as it is.",
			"This cannot be undone.",
		}},
		{quiet, 0, []string{
			"Codex · Quiet has 1 banked reset, which expires " + in(3*day) + " (quiet-1). This uses it.",
			"50% of the 5-hour window comes back. The week is still full, so it goes on as it is.",
			"This cannot be undone.",
		}},
		{bankedAccount("Two", 95, 3*day, 0), 1, []string{
			"Codex · Two has 2 banked resets. This uses the one that does not expire (two-2).",
			"95% of the week comes back, and 28% of the 5-hour window. " + aWeek + ", instead of " + in(18*time.Hour) + ".",
			"This cannot be undone.",
		}},
	} {
		got := append([]string{whichReset(tc.a, tc.a.DisplayName, tc.a.ResetCredits.Resets[tc.pick], fixtureNow)}, resetEffect(tc.a, fixtureNow)...)
		if strings.Join(got, "\n") != strings.Join(tc.wants, "\n") {
			t.Errorf("%s:\ngot\n%s\nwant\n%s", tc.a.DisplayName, strings.Join(got, "\n"), strings.Join(tc.wants, "\n"))
		}
	}
	// One that is stopped before its credits can wait as well as one with nothing left.
	for used, waits := range map[float64]bool{100: true, 98: true, 99: true} {
		stopped := bankedAccount("Stopped", used, 10*day)
		soon := fixtureNow.Add(54 * time.Minute).UnixMilli()
		stopped.Usage.Weekly.ResetsAt, stopped.Usage.Weekly.FullSince = &soon, fixtureNow.Add(-day).UnixMilli()
		if said := strings.Join(resetEffect(stopped, fixtureNow), " "); strings.Contains(said, "It can wait: the week resets by itself") != waits {
			t.Errorf("at %v%%: %s", used, said)
		}
	}
	// A trace of use is still something, and no reading is not the same as nothing used.
	trace := bankedAccount("Trace", 0.3, 3*day)
	contains(t, "a trace", strings.Join(resetEffect(trace, fixtureNow), " "), "1% of the week comes back")
	trace.Stale = true
	if got := resetEffect(trace, fixtureNow); got != nil {
		t.Errorf("an old reading says %q", got)
	}
}

func TestPickingAReset(t *testing.T) {
	two, over := bankedAccount("Two", 60, 3*day, 9*day), bankedAccount("Over", 60, -time.Minute, 9*day)
	unread, out := bankedAccount("Unread", 60, 3*day), bankedAccount("Out", 60, 3*day)
	unread.ResetCredits = nil
	out.Usage, out.ResetCredits, out.LoginRejected = nil, nil, true
	for _, tc := range []struct {
		a             pool.AccountStatus
		id, want, err string
	}{
		{two, "", "two-1", ""},
		{two, "two-2", "two-2", ""},
		{two, "gone", "", `Two has no banked reset "gone". It has two-1 and two-2`},
		{over, "", "over-2", ""},
		{over, "over-1", "", `Over has no banked reset "over-1". It has over-2`},
		{bankedAccount("None", 60), "", "", "None has no banked reset"},
		{bankedAccount("None", 60), "one", "", "None has no banked reset"},
		{unread, "", "", "the banked resets of Unread are not confirmed"},
		{unread, "known", "known", ""}, // Conduit looks again before it uses one.
		{out, "", "", "Out is signed out, so its banked resets cannot be read. Sign in again: conduit login codex"},
	} {
		r, err := pickReset(tc.a, strings.TrimSuffix(tc.a.Name, ".json"), tc.id, fixtureNow)
		if r.ID != tc.want || (err == nil) != (tc.err == "") || err != nil && !strings.HasPrefix(err.Error(), tc.err) {
			t.Errorf("%s %q = %q, %v", tc.a.Name, tc.id, r.ID, err)
		}
	}
}

func TestFindingTheAccountToRefill(t *testing.T) {
	work, mine := bankedAccount("Work", 60, 3*day), bankedAccount("Mine", 60, 3*day)
	claude, grok := codexAccount("Work", 100, pool.StateReady, 0, 0), codexAccount("Grok", 100, pool.StateReady, 0, 0)
	claude.Name, claude.ID, claude.Provider, claude.DisplayName = "claude-work.json", "claude-work.json", pool.ProviderClaude, "Claude · Work"
	grok.Provider, grok.DisplayName = pool.ProviderXAI, "xAI · Grok"
	work.Email, claude.Email = "me@example.test", "me@example.test"
	// An exact ID wins, even over an account that somebody gave that name.
	mine.DisplayName = "claude-work.json"
	resets, usage := resetsOf(false, work, mine), reply(work, mine, claude, grok, codexAccount("Plain", 100, pool.StateReady, 0, 0))
	for query, want := range map[string]string{
		"Work.json": "Work.json", "codex · work": "Work.json",
		// Claude has a Work and this address too, but no reset to use here.
		"Work": "Work.json", "me@example.test": "Work.json",
		"Plain": "Plain.json",
	} {
		if a, err := findResetAccount(resets, usage, query); err != nil || a.Name != want {
			t.Errorf("%s = %s, %v", query, a.Name, err)
		}
		if a, err := findResetAccount(resets, usageReply{}, query); query != "Plain" && (err != nil || a.Name != want) {
			t.Errorf("%s without a usage reply = %s, %v", query, a.Name, err)
		}
	}
	for query, want := range map[string]string{
		"claude-work.json": "Conduit can use banked resets on Codex accounts only. Anthropic shows Claude resets only to its own software, so use one on Claude's own page",
		"Grok":             "Conduit can use banked resets on Codex accounts only. xAI offers no public way to use a reset safely, so use one on Grok's own page",
		"nobody":           `no account matches "nobody"`,
		" ":                "account is required",
	} {
		if a, err := findResetAccount(resets, usage, query); err == nil || err.Error() != want {
			t.Errorf("%s = %s, %v", query, a.Name, err)
		}
	}
}

func TestTheTimeBeforeAReset(t *testing.T) {
	for text, want := range map[string]int{"5m": 5, "5m1s": 6, "1h": 60, "90m": 90, "1h30m": 90, "1d": 1440, "48h": 2880, "2d": 2880} {
		if got, err := parseLead(text); err != nil || got != want {
			t.Errorf("%s = %d, %v", text, got, err)
		}
	}
	for text, want := range map[string]string{
		"": "--before takes", "soon": "--before takes", "d": "--before takes", "1.5d": "--before takes", "5": "--before takes", "99999d": "--before takes",
		"0": "choose between", "4m59s": "choose between", "-1h": "choose between", "-1d": "choose between", "48h1s": "choose between", "3d": "choose between", "9000h": "choose between",
	} {
		if got, err := parseLead(text); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q = %d, %v", text, got, err)
		}
	}
	for minutes, want := range map[int]string{5: "5 minutes", 60: "1 hour", 90: "90 minutes", 2880: "48 hours"} {
		if got := leadText(minutes); got != want {
			t.Errorf("%d = %q", minutes, got)
		}
	}
}

func TestAutomaticUseIsConfirmedWithItsTime(t *testing.T) {
	said := func(raw string) string {
		var out strings.Builder
		writeAutomatic(&out, []byte(raw))
		return out.String()
	}
	contains(t, "on", said(`{"summary":"Conduit uses banked resets before they expire","automatic":true,"leadMinutes":60}`),
		"Conduit uses banked resets before they expire: 1 hour before the end, or sooner when an account is used up and waiting would give back less.",
		"Conduit has to be running then, and its computer awake. If it sleeps, choose a longer time: conduit resets auto on --before 12h")
	if text := said(`{"summary":"S","automatic":true,"leadMinutes":1440}`); strings.Contains(text, "--before") {
		t.Errorf("suggests a shorter time as a longer one:\n%s", text)
	}
	if text := said(`{"summary":"Banked resets are left to you","automatic":false,"leadMinutes":5}`); text != "Banked resets are left to you. The time is kept for later: 5 minutes before the end.\n" {
		t.Errorf("off: %q", text)
	}
}

func TestBurnSaysWhenABankedResetIsUsed(t *testing.T) {
	spent := func(resetsIn, expiresIn time.Duration, n int) string {
		a := codexAccount("Spent", -100, pool.StateExhausted, 10, 100)
		ends := []time.Duration{expiresIn, expiresIn + day}[:n]
		b := bankedAccount("Spent", 100, ends...)
		a.Usage, a.ResetCredits = b.Usage, b.ResetCredits
		a.Usage.Weekly.ResetsAt = at(resetsIn)
		return burnText(reply(resetsOf(true, a).Accounts...), false)
	}
	contains(t, "now", spent(4*day, 2*day, 2), "2 banked resets ready to use. Conduit uses one now.")
	contains(t, "later", spent(time.Hour, 20*day, 1), "1 banked reset ready to use. The week resets by itself in 1h, so Conduit keeps it for later.")
	// Left to the owner, the advice goes by the same rule.
	byHand := func(resetsIn time.Duration) usageReply {
		a := bankedAccount("Hand", 100, 20*day)
		a.State, a.Usage.Weekly.ResetsAt = pool.StateExhausted, at(resetsIn)
		return reply(a)
	}
	soon := byHand(6 * day)
	soon.Accounts[0].ResetCredits = bankedAccount("Hand", 100, 2*day).ResetCredits
	contains(t, "by hand", burnText(soon, false), "1 banked reset ready to use. Use it: conduit resets use Hand.json")
	contains(t, "by hand, in an hour", burnText(byHand(time.Hour), false), "1 banked reset ready to use. The week resets by itself in 1h, so use it only if work cannot wait: conduit resets use Hand.json")
	// One without an end keeps for good, and one that was just used does not show yet.
	endless := byHand(time.Hour)
	endless.Accounts[0].ResetCredits = bankedAccount("Hand", 100, 0).ResetCredits
	contains(t, "without an end", burnText(endless, false), "The week resets by itself in 1h, so use it only if work cannot wait:")
	unseen := byHand(6 * day)
	unseen.Accounts[0].LastReset = &pool.ResetUse{ID: "older", At: fixtureNow.Add(-3 * time.Minute).Format(time.RFC3339), Window: "weekly", Refilled: 100}
	contains(t, "just used", burnText(unseen, false), "1 banked reset. One was used a short while ago, and OpenAI does not show it yet.")
	month := byHand(2 * day)
	month.Accounts[0].Usage.Weekly.PeriodSeconds = int64(30 * day / time.Second)
	contains(t, "by the month", burnText(month, false), "The month resets by itself in 2d, so")
	dry := byHand(6 * day)
	dry.DryRun = true
	contains(t, "in a dry run", burnText(dry, false), "1 banked reset, and none is used during a dry run.")
	// Counted, and named by nobody: that is no reset to recommend.
	unnamed := byHand(6 * day)
	unnamed.Accounts[0].ResetCredits = &pool.ResetCreditsInfo{CheckedAt: fixtureNow.Format(time.RFC3339), Error: "Reset credit metadata incomplete"}
	if text := burnText(unnamed, false) + resetsText(resetsOf(false, unnamed.Accounts...), unnamed); strings.Contains(text, "ready to use") || strings.Contains(text, "No account has a banked reset") {
		t.Errorf("counted, and not named:\n%s", text)
	}

	// Its own week ends last, and it still goes first. The table has to say why.
	placed := func(week float64) string {
		banked, soon := bankedAccount("Banked", week, 38*time.Hour), codexAccount("Soon", 99, pool.StateReady, 0, 50)
		banked.Usage.Weekly.ResetsAt, soon.Usage.Weekly.ResetsAt = at(4*day), at(2*day)
		return burnText(reply(append(resetsOf(true, banked).Accounts, soon)...), false)
	}
	contains(t, "worth using", placed(80), "1 Banked Ready 72% 20% in 4d Goes by its banked reset, which Conduit uses by "+clock(fixtureNow.Add(37*time.Hour), fixtureNow)+". 2 Soon")
	contains(t, "left alone", placed(20), "1 Banked Ready 72% 80% in 4d 2 Soon")
	far := resetsOf(true, bankedAccount("Far", 95, 11*day)).Accounts
	if text := burnText(reply(far...), false); strings.Contains(text, "banked") {
		t.Errorf("its own date comes first:\n%s", text)
	}
}

// compat.switchboard_api leaves plans and names out of the usage reply.
func TestResetsReadTheSameInSwitchboardMode(t *testing.T) {
	said := map[bool]string{}
	for _, on := range []bool{false, true} {
		srv := httptest.NewServer(ops.NewServer(ops.ServerOptions{
			Demo: true, NowFn: func() time.Time { return fixtureNow },
			Config: &config.FileConfig{Compat: config.CompatConfig{SwitchboardAPI: on}},
		}))
		if _, code, err := doControlMutation("POST", srv.URL, resetsPath, map[string]any{"op": "automatic", "on": true}); err != nil || code != 200 {
			t.Fatalf("automatic: %d, %v", code, err)
		}
		raw, err := controlGET(srv.URL, resetsPath)
		usage, ok := readUsage(srv.URL)
		srv.Close()
		if err != nil || !ok {
			t.Fatal("no reading")
		}
		said[on] = resetsText(readResets(srv.URL, raw), usage)
	}
	contains(t, "resets", said[false], "Pro #2 1 "+in(38*time.Hour)+" Leaves it: enough is left Pro Max 2 "+in(11*day))
	if said[true] != said[false] {
		t.Errorf("with the option:\n%s\nwithout it:\n%s", said[true], said[false])
	}
}
