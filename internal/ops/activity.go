package ops

import (
	"fmt"
	"strings"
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

func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + s[n:]
}
