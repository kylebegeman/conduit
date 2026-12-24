package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// The log is read days later, so it tells the time and never a distance.
func TestActivitySaysWhatChangedAndWhen(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("CET", 3600)
	defer func() { time.Local = local }()
	const when, at = "2026-12-25T04:21:00Z", "Fri Dec 25, 5:21 AM CET"
	leader := func(cause pool.Cause, until string) pool.Change {
		return pool.Change{Kind: pool.ChangeLeader, Provider: pool.ProviderClaude, Account: "Claude · Work", From: "Claude · Studio", Cause: cause, Until: until}
	}
	credits := func(spend pool.CreditModels) pool.Change {
		return pool.Change{Kind: pool.ChangeCredits, Provider: pool.ProviderCodex, Account: "Codex · Reserve", Resets: when, Period: "week", Spend: spend}
	}
	usedUp := func(resets, period string) pool.Change {
		return pool.Change{Kind: pool.ChangeUsedUp, Provider: pool.ProviderXAI, Account: "xAI · Grok", Resets: resets, Period: period}
	}
	const moved, onCredits, isUsedUp = "Claude moved to Work", "Codex · Reserve is on credits", "xAI · Grok is used up"
	for _, tc := range []struct {
		change        pool.Change
		title, detail string
	}{
		{leader(pool.CauseUsedUp, when), moved, "Studio is used up until " + at + "."},
		{leader(pool.CauseUsedUp, ""), moved, "Studio is used up."},
		{leader(pool.CauseNearlyFull, when), moved, "Studio is resting until " + at + ": its 5-hour window is nearly full."},
		{leader(pool.CauseWindowFull, when), moved, "Studio is resting until " + at + ": its 5-hour window is used up."},
		{leader(pool.CauseSignedOut, ""), moved, "Studio is signed out."},
		{leader(pool.CausePaused, ""), moved, "Studio is paused."},
		{leader(pool.CausePaused, when), moved, "Studio is paused until " + at + "."},
		{leader(pool.CauseUnread, ""), moved, "Conduit could not read Studio's usage."},
		{leader(pool.CausePaidOn, ""), moved, "Studio is held back because paid extra usage is on."},
		{leader(pool.CausePaidUnknown, ""), moved, "Studio is held back because Conduit cannot tell whether paid extra usage is off."},
		{leader(pool.CauseCooling, when), moved, "Studio is cooling down until " + at + "."},
		{leader(pool.CauseSooner, when), moved, "Work resets sooner, " + at + ", so it goes first."},
		{leader("", ""), moved, ""},
		{pool.Change{Kind: pool.ChangeLeader, Provider: pool.ProviderClaude, Account: "Claude · Work"}, moved, ""},
		{pool.Change{Kind: pool.ChangeStopped, Provider: pool.ProviderClaude, From: "Claude · Studio", Cause: pool.CauseUsedUp, Until: when}, "No Claude account can take requests", "Studio is used up until " + at + "."},
		{pool.Change{Kind: pool.ChangeStopped, Provider: pool.ProviderClaude, From: "Claude · Studio", Cause: pool.CauseSetAside}, "No Claude account can take requests", "Studio is set aside, because another account is pinned."},
		{pool.Change{Kind: pool.ChangeStopped, Provider: pool.ProviderClaude}, "No Claude account can take requests", ""},
		{pool.Change{Kind: pool.ChangeRunning, Provider: pool.ProviderClaude, Account: "Claude · Work"}, "Claude is running again", "Work takes new requests."},
		{pool.Change{Kind: pool.ChangeBack, Provider: pool.ProviderClaude, Account: "Claude · Work"}, "Claude · Work is back", ""},
		{pool.Change{Kind: pool.ChangeSignedOut, Provider: pool.ProviderClaude, Account: "Claude · Work"}, "Claude · Work is signed out", "Sign in again from the dashboard, or run conduit login claude."},
		{usedUp(when, "week"), isUsedUp, "Its week resets " + at + "."},
		{usedUp(when, "month"), isUsedUp, "Its month resets " + at + "."},
		{usedUp(when, ""), isUsedUp, "It resets " + at + "."},
		{usedUp("", "week"), isUsedUp, ""},
		{credits(pool.CreditModels{Known: true, Names: []string{"gpt-6-luna", "gpt-5.6-luna"}}), onCredits, "Only gpt-6-luna and gpt-5.6-luna may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{Known: true, Names: []string{"a", "b", "c"}}), onCredits, "Only a, b and c may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{Known: true, Names: []string{"a"}}), onCredits, "Only a may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{Known: true, Names: strings.Fields("a b c d e")}), onCredits, "Only 5 of its models may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{Known: true, Every: true}), onCredits, "Every model may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{Known: true}), onCredits, "No model may spend them. Its week resets " + at + "."},
		{credits(pool.CreditModels{}), onCredits, "Its week resets " + at + "."},
	} {
		if ev := changeEvent(tc.change, nil); ev.Title != tc.title || ev.Detail != tc.detail {
			t.Errorf("%+v:\n%q, %q\nwant %q, %q", tc.change, ev.Title, ev.Detail, tc.title, tc.detail)
		}
	}
}

func TestDemoActivityReadsLikeTheLiveOne(t *testing.T) {
	for _, scenario := range []string{"healthy", "credits", "attention", "stale", "fleet"} {
		found := 0
		for _, ev := range BuildDemoData(scenario, time.Now()).Activity {
			for _, engine := range []string{"stepped back", "resets in", "weekly", "models allowed", "credits,"} {
				if strings.Contains(ev.Detail, engine) {
					t.Errorf("%s: %q", scenario, ev.Detail)
				}
			}
			for _, sentence := range []string{"Pro Max resets sooner, ", "Backup is resting until ", "Only gpt-6-luna and gpt-5.6-luna may spend them. Its week resets "} {
				if strings.HasPrefix(ev.Detail, sentence) {
					found++
				}
			}
		}
		if found != 3 {
			t.Errorf("%s: %d of the 3 changes say why", scenario, found)
		}
	}
}
