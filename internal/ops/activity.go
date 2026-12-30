package ops

import (
	"cmp"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// changeEvent words a pool change for the activity log. The log is read days later, so it
// names the account, the reason and the time, instead of pointing at the current state.
func changeEvent(c pool.Change, names pool.ProviderNames) telemetry.ActivityEvent {
	provider := names.Label(c.Provider)
	// "Claude moved to Work", not "Claude moved to Claude · Work".
	short := func(name string) string {
		return strings.TrimPrefix(name, pool.ProviderNames(nil).Label(c.Provider)+" · ")
	}
	ev := telemetry.ActivityEvent{Severity: "info", Category: "routing"}
	switch c.Kind {
	case pool.ChangeLeader:
		ev.Title, ev.Detail = fmt.Sprintf("%s moved to %s", provider, short(c.Account)), causeSentence(c, short)
	case pool.ChangeStopped:
		ev.Severity, ev.Title, ev.Detail = "error", fmt.Sprintf("No %s account can take requests", provider), causeSentence(c, short)
	case pool.ChangeRunning:
		ev.Title, ev.Detail = fmt.Sprintf("%s is running again", provider), short(c.Account)+" takes new requests."
	case pool.ChangeUsedUp:
		ev.Category, ev.Severity, ev.Title = "account", "warn", c.Account+" is used up"
		ev.Detail = resetSentence(c)
	case pool.ChangeCredits:
		ev.Category, ev.Severity, ev.Title = "account", "warn", c.Account+" is on credits"
		ev.Detail = strings.TrimSpace(spendSentence(c.Spend) + " " + resetSentence(c))
	case pool.ChangeSignedOut:
		ev.Category, ev.Severity, ev.Title = "account", "error", c.Account+" is signed out"
		ev.Detail = fmt.Sprintf("Sign in again from the dashboard, or run conduit login %s.", c.Provider)
	case pool.ChangeBack:
		ev.Category, ev.Title = "account", c.Account+" is back"
	}
	return ev
}

// causeSentence says why requests left an account. It is empty when Conduit does not know.
func causeSentence(c pool.Change, short func(string) string) string {
	if c.From == "" {
		return ""
	}
	from, until := short(c.From), ""
	if c.Until != "" {
		until = " until " + localTime(c.Until)
	}
	switch c.Cause {
	case pool.CauseUsedUp:
		return from + " is used up" + until + "."
	case pool.CauseNearlyFull:
		return from + " is resting" + until + ": its 5-hour window is nearly full."
	case pool.CauseWindowFull:
		return from + " is resting" + until + ": its 5-hour window is used up."
	case pool.CauseSignedOut:
		return from + " is signed out."
	case pool.CausePaused:
		return from + " is paused" + until + "."
	case pool.CauseSetAside:
		return from + " is set aside" + until + ", because another account is pinned."
	case pool.CauseUnread:
		return "Conduit could not read " + from + "'s usage."
	case pool.CausePaidOn:
		return from + " is held back because paid extra usage is on."
	case pool.CausePaidUnknown:
		return from + " is held back because Conduit cannot tell whether paid extra usage is off."
	case pool.CauseCooling:
		return from + " is cooling down" + until + "."
	case pool.CauseSooner:
		return short(c.Account) + " resets sooner, " + localTime(c.Until) + ", so it goes first."
	case pool.CauseBanked:
		return "A banked reset refills " + short(c.Account) + " " + localTime(c.Until) + ", so it goes first."
	}
	return ""
}

func resetSentence(c pool.Change) string {
	switch {
	case c.Resets == "":
		return ""
	case c.Period == "":
		return "It resets " + localTime(c.Resets) + "."
	}
	return "Its " + c.Period + " resets " + localTime(c.Resets) + "."
}

// maxNamedModels keeps a line of the log a line.
const maxNamedModels = 4

// spendSentence follows a title that ends in "is on credits".
func spendSentence(spend pool.CreditModels) string {
	names := spend.Names
	switch n := len(names); {
	case !spend.Known:
		return ""
	case spend.Every:
		return "Every model may spend them."
	case n == 0:
		return "No model may spend them."
	case n == 1:
		return "Only " + names[0] + " may spend them."
	case n > maxNamedModels:
		return fmt.Sprintf("Only %d of its models may spend them.", n)
	default:
		return "Only " + strings.Join(names[:n-1], ", ") + " and " + names[n-1] + " may spend them."
	}
}

// overrideEnded words a pin or a pause that ran out by itself.
func overrideEnded(o pool.Override, account string, names pool.ProviderNames) telemetry.ActivityEvent {
	ev := telemetry.ActivityEvent{Severity: "info", Category: "policy", Title: "The pause on " + account + " ended", Detail: "It is back in line."}
	if o.Kind == pool.OverridePin {
		ev.Title, ev.Detail = "The pin on "+account+" ended", names.Label(o.Provider)+" is back to automatic."
	}
	return ev
}

// accountName is what a person calls an account, for the log. Files are for machines.
func (s *Server) accountName(id string) string {
	if s.pool != nil {
		return titleOf(s.pool.Snapshot().Titles(), id)
	}
	return titleOf(nil, id)
}

// titleOf falls back to the name of the file for an account that is no longer there.
func titleOf(titles map[string]string, file string) string {
	return cmp.Or(titles[file], strings.TrimSuffix(file, ".json"))
}

// localTime writes a rule's end by the clock of the computer Conduit runs on, and names the
// time zone, because the reader's own clock can be another.
func localTime(iso string) string {
	at, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	return at.Local().Format("Mon Jan 2, 3:04 PM MST")
}

func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + s[n:]
}
