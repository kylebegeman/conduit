package pool

import (
	"fmt"
	"strings"
	"time"
)

// Manual routing rules. They sit above the automatic burn order and never change how an
// account is classified: a pin makes one account the only one its provider may use, and
// a pause takes one account out of rotation. Each can end by itself.

// OverrideKind names a manual routing rule.
type OverrideKind string

const (
	// OverridePin routes a whole provider through one account.
	OverridePin OverrideKind = "pin"
	// OverridePause takes one account out of rotation.
	OverridePause OverrideKind = "pause"
)

// priorityPinned sits above every automatic band, so a pinned account is always first.
const priorityPinned = 200

// Override is one manual routing rule, set from the dashboard, the control API or the CLI.
type Override struct {
	Kind     OverrideKind `json:"kind"`
	Account  string       `json:"account"`
	Provider Provider     `json:"provider"`
	// AllowCredits (pins only) lets the pinned account spend credits on every model once
	// its included allowance is used up, whatever the global credit rule says.
	AllowCredits bool `json:"allowCredits,omitempty"`
	// Since is when the rule was set; Until is when it ends by itself. An empty Until
	// means the rule stays until it is turned off. Both are RFC 3339.
	Since string `json:"since,omitempty"`
	Until string `json:"until,omitempty"`
}

// ManualRule says how a manual rule bears on one account.
type ManualRule struct {
	// Kind is "pinned", "paused", or "sidelined" (set aside by a pin on another account).
	Kind string `json:"kind"`
	// By names the pinned account that sidelined this one.
	By           string `json:"by,omitempty"`
	AllowCredits bool   `json:"allowCredits,omitempty"`
	Until        string `json:"until,omitempty"`
}

// parked reports whether a rule keeps an account out of the line.
func (r *ManualRule) parked() bool { return r != nil && r.Kind != "pinned" }

// Expired reports whether the rule's end has passed.
func (o Override) Expired(now time.Time) bool {
	if strings.TrimSpace(o.Until) == "" {
		return false
	}
	until, err := time.Parse(time.RFC3339, o.Until)
	// A rule whose end cannot be read is treated as over: a manual rule never outlives
	// a mistake in its own end time.
	return err != nil || !until.After(now)
}

// ActiveOverrides returns the rules still in force at now, in the order they were set.
func ActiveOverrides(all []Override, now time.Time) []Override {
	active := make([]Override, 0, len(all))
	for _, o := range all {
		if !o.Expired(now) {
			active = append(active, o)
		}
	}
	return active
}

// SetOverride adds a rule and removes whatever it replaces: a provider has at most one
// pin, an account at most one rule, and pinning an account ends its own pause.
func SetOverride(all []Override, next Override) []Override {
	out := make([]Override, 0, len(all)+1)
	for _, o := range all {
		if o.Account == next.Account {
			continue
		}
		if next.Kind == OverridePin && o.Kind == OverridePin && o.Provider == next.Provider {
			continue
		}
		out = append(out, o)
	}
	return append(out, next)
}

// DropOverrides removes every rule the match function selects.
func DropOverrides(all []Override, match func(Override) bool) (kept, dropped []Override) {
	kept = make([]Override, 0, len(all))
	for _, o := range all {
		if match(o) {
			dropped = append(dropped, o)
		} else {
			kept = append(kept, o)
		}
	}
	return kept, dropped
}

// ApplyOverrides lays the manual rules over the automatic decisions. A rule for an
// account that is no longer in the pool does nothing, so a pin on a removed account
// falls back to the automatic order instead of leaving its provider with no account.
func ApplyOverrides(decisions []Decision, overrides []Override, now time.Time) []Decision {
	active := ActiveOverrides(overrides, now)
	if len(active) == 0 {
		return decisions
	}
	provider := make(map[string]Provider, len(decisions))
	for _, d := range decisions {
		provider[d.Name] = d.Provider
	}
	pins := map[Provider]Override{}
	paused := map[string]Override{}
	for _, o := range active {
		prov, known := provider[o.Account]
		if !known || o.Provider != "" && o.Provider != prov {
			continue
		}
		switch o.Kind {
		case OverridePin:
			pins[prov] = o
		case OverridePause:
			paused[o.Account] = o
		}
	}
	if len(pins) == 0 && len(paused) == 0 {
		return decisions
	}

	out := make([]Decision, len(decisions))
	copy(out, decisions)
	for i := range out {
		d := &out[i]
		if pin, ok := pins[d.Provider]; ok {
			if d.Name == pin.Account {
				d.Manual = &ManualRule{Kind: "pinned", AllowCredits: pin.AllowCredits, Until: pin.Until}
				d.Priority = priorityPinned
				// Credits: the pin lifts the credit allowlist for this account only. The
				// provider guards (Claude extra usage, Google model quotas) still apply.
				if pin.AllowCredits && d.Provider == ProviderCodex && d.State == StateCredits {
					d.ExcludedModels = []string{}
					d.Reason = "pinned; on credits with every model allowed"
					continue
				}
				// So does the stop before the allowance runs out, and nothing is used up then.
				if pin.AllowCredits && d.Provider == ProviderCodex && d.State == StateReady {
					d.ExcludedModels, d.ResetPlan = []string{}, d.ResetPlan.atItsTime()
				}
				d.Reason = "pinned; " + d.Reason
				continue
			}
			d.Manual, d.ResetPlan = &ManualRule{Kind: "sidelined", By: pin.Account, Until: pin.Until}, d.ResetPlan.atItsTime()
			d.ExcludedModels = []string{"*"}
			d.Reason = fmt.Sprintf("set aside while %s is pinned; %s", strings.TrimSuffix(pin.Account, ".json"), d.Reason)
			continue
		}
		if rule, ok := paused[d.Name]; ok {
			d.Manual, d.ResetPlan = &ManualRule{Kind: "paused", Until: rule.Until}, d.ResetPlan.atItsTime()
			d.ExcludedModels = []string{"*"}
			d.Reason = "paused by you; " + d.Reason
		}
	}
	return out
}

// ManualRules is how some rules bear on each account, by name.
func ManualRules(accounts []AccountStatus, rules []Override, now time.Time) map[string]*ManualRule {
	manual := make(map[string]*ManualRule, len(accounts))
	for _, d := range ApplyOverrides(DecisionsOf(accounts), rules, now) {
		manual[d.Name] = d.Manual
	}
	return manual
}

// DecisionsOf reads back the decision each account currently carries, so the manual
// rules can be laid over a snapshot without collecting usage again.
func DecisionsOf(accounts []AccountStatus) []Decision {
	out := make([]Decision, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, Decision{
			Name:           a.Name,
			Provider:       a.Provider,
			Email:          a.Email,
			State:          a.State,
			Priority:       a.Priority,
			ExcludedModels: a.ExcludedModels,
			Reason:         a.Reason,
			ResetPlan:      a.ResetPlan,
		})
	}
	return out
}
