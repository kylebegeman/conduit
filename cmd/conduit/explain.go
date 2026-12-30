package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// retryLine says when a held model can be asked again, rounded up.
func retryLine(seconds int, now time.Time) string {
	if seconds <= 0 {
		return ""
	}
	return fmt.Sprintf(" Try again in %s, at %s.", waitTime(seconds), clock(now.Add(time.Duration(seconds)*time.Second+time.Minute-1).Truncate(time.Minute), now))
}

// readUsage fetches the account readings for names and reasons. The caller's own
// answer stands without them.
func readUsage(base string) (usageReply, bool) {
	raw, err := controlGET(base, "/api/v1/usage")
	if err != nil {
		return usageReply{}, false
	}
	usage, err := readAccounts(base, raw)
	return usage, err == nil
}

// directServer names the server that takes this model without an account, or "" when
// accounts decide.
func directServer(base, model string) string {
	raw, err := controlGET(base, "/api/v1/readiness?"+url.Values{"model": {model}}.Encode())
	var reply struct {
		Upstream string `json:"upstream"`
	}
	if err != nil || json.Unmarshal(raw, &reply) != nil {
		return ""
	}
	return reply.Upstream
}

func writeExplain(w io.Writer, m pool.ModelAvailability, cooling string, usage usageReply, colour bool) {
	now := evaluatedAt(usage.EvaluatedAt)
	switch {
	case cooling != "":
		fmt.Fprintln(w, cooling)
		if len(m.Accounts) > 0 {
			fmt.Fprintln(w, "Once that ends:")
		}
	case m.State == "available":
		fmt.Fprintf(w, "%s can run now, on %s.\n", m.ID, countOf(m.EligibleCount, "account"))
	case m.State == "restricted":
		fmt.Fprintf(w, "%s can run now, but only by spending credits.\n", m.ID)
	case m.ReasonCode == "provider-ambiguous":
		fmt.Fprintf(w, "%s is listed by more than one provider, so Conduit cannot tell which account it belongs to.\n", m.ID)
	case m.State == "unknown":
		fmt.Fprintf(w, "%s cannot run now. Conduit has no fresh usage reading for its accounts.\n", m.ID)
	default:
		fmt.Fprintf(w, "%s cannot run now. No account has allowance and permission for it.\n", m.ID)
	}

	decisions := map[string]pool.ModelAccountDecision{}
	for _, d := range m.Accounts {
		decisions[d.Account] = d
	}
	t := table{right: map[int]bool{0: true}}
	t.head("", "ACCOUNT", "CAN RUN IT", "WHY")
	add := func(place, name string, d pool.ModelAccountDecision, why string) {
		answer := cell{text: "No", tone: warn}
		if d.Eligible {
			answer = cell{text: "Yes", tone: good}
		}
		t.add(nil, cell{text: place}, cell{text: clip(name, 32)}, answer, cell{text: why})
	}
	// Burn order comes from the usage reading, so a pin or pause sorts as it routes.
	for _, p := range poolViews(usage.Accounts, usage.ProviderNames, now) {
		for i := range p.accounts {
			v := &p.accounts[i]
			d, listed := decisions[v.Name]
			if !listed || d.Provider != v.Provider {
				continue
			}
			delete(decisions, v.Name)
			add(placeText(v.place), v.short, d, v.whyModel(d, now))
		}
	}
	for _, d := range m.Accounts {
		if _, left := decisions[d.Account]; left {
			add("-", firstNonEmpty(d.DisplayName, strings.TrimSuffix(d.Account, ".json")), d, sentence(d.Explanation))
		}
	}
	if len(t.rows) > 1 {
		t.write(w, colour)
	}
	if len(m.Alternatives) > 0 {
		fmt.Fprintf(w, "Can run instead: %s\n", printable(strings.Join(m.Alternatives, ", ")))
	}
}

// whyModel gives the one reason that decided this account for this model.
func (v *accountView) whyModel(d pool.ModelAccountDecision, now time.Time) string {
	back := func(text string) string {
		if d.ResetsAt != nil && !passed(d.ResetsAt, now) {
			return text + ", back " + ahead(d.ResetsAt, now)
		}
		return text
	}
	switch {
	case d.Eligible && d.CreditOnly:
		return "By spending credits"
	case d.Eligible && v.CheckError != "":
		return strings.TrimSuffix(oldReading(v.AccountStatus, now), ".")
	case d.Eligible && v.state == "Resting":
		return "Near the end of its 5-hour window, so the others go first"
	case d.Eligible && placeByReset(v.AccountStatus, now) != "":
		at, _ := plannedReset(v.ResetPlan)
		return "Banked reset by " + clock(at, now)
	case d.Eligible && v.plan != nil && v.plan.ResetsAt != nil:
		return strings.ToUpper(v.planWord[:1]) + v.planWord[1:] + " resets " + ahead(v.plan.ResetsAt, now)
	case d.Eligible:
		return ""
	case v.state == "Paused":
		return "Paused"
	case v.state == "Set aside":
		return "Set aside by a pin"
	case d.ReasonCode == "login-required":
		return "Signed out"
	case d.ReasonCode == "proxy-cooldown":
		return back("Cooling down")
	case d.ReasonCode == "model-unsupported":
		return "Does not offer this model"
	case d.ReasonCode == "session-limit":
		return back("5-hour window used up")
	case d.ReasonCode == "allowance-exhausted":
		return back("Allowance used up")
	case d.ReasonCode == "model-excluded" && v.state == "Held back", d.ReasonCode == "usage-reading-stale", d.ReasonCode == "usage-read-failed", d.ReasonCode == "route-unknown":
		return strings.TrimSuffix(heldReason(v.AccountStatus, v.plan != nil || hasReading(v.AccountStatus, now), now), ".")
	case d.ReasonCode == "model-excluded" && creditStop(v.AccountStatus):
		return strings.TrimSuffix(creditStopReason(v.AccountStatus), ".")
	case d.State == pool.StateCredits:
		return "Allowance used up, and this model may not spend credits"
	case d.ResetsAt != nil && v.Usage != nil:
		// The decision carries the reset of the limit that stopped it.
		for _, s := range v.Usage.Scoped {
			if s.ResetsAt != nil && *s.ResetsAt == *d.ResetsAt && s.UsedPercent >= pool.FullPercent {
				return back(s.Model + " limit used up")
			}
		}
	}
	return strings.TrimSuffix(sentence(d.Explanation), ".")
}
