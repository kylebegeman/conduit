package ops

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// changeEvent words a pool change for the activity log. The log is read days later, so it
// names the account and the reason instead of pointing at the current state.
func changeEvent(c pool.Change, names pool.ProviderNames) telemetry.ActivityEvent {
	provider := names.Label(c.Provider)
	// "Claude moved to Work", not "Claude moved to Claude · Work".
	short := func(name string) string {
		return strings.TrimPrefix(name, pool.ProviderNames(nil).Label(c.Provider)+" · ")
	}
	ev := telemetry.ActivityEvent{Severity: "info", Category: "routing", Detail: sentence(c.Reason)}
	switch c.Kind {
	case pool.ChangeLeader:
		ev.Title = fmt.Sprintf("%s moved to %s", provider, short(c.Account))
		if c.From != "" && c.Reason != "" {
			ev.Detail = fmt.Sprintf("%s stepped back: %s", short(c.From), c.Reason)
		}
	case pool.ChangeStopped:
		ev.Severity, ev.Title = "error", fmt.Sprintf("No %s account can take requests", provider)
	case pool.ChangeRunning:
		ev.Title, ev.Detail = fmt.Sprintf("%s is running again", provider), short(c.Account)+" takes new requests."
	case pool.ChangeUsedUp:
		ev.Category, ev.Severity, ev.Title = "account", "warn", c.Account+" is used up"
	case pool.ChangeCredits:
		ev.Category, ev.Severity, ev.Title = "account", "warn", c.Account+" is on credits"
	case pool.ChangeSignedOut:
		ev.Category, ev.Severity, ev.Title = "account", "error", c.Account+" is signed out"
		ev.Detail = fmt.Sprintf("Sign in again from the dashboard, or run conduit login %s.", c.Provider)
	case pool.ChangeBack:
		ev.Category, ev.Title = "account", c.Account+" is back"
	}
	return ev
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
		snap := s.pool.Snapshot()
		for _, a := range snap.Accounts {
			if a.Name == id || a.ID == id {
				return accountLabel(a)
			}
		}
		for _, a := range snap.ArchivedAccounts {
			if a.Name == id && a.DisplayName != "" {
				return a.DisplayName
			}
		}
	}
	return strings.TrimSuffix(id, ".json")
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
