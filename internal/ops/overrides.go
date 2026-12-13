package ops

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// The manual routing rules: pin a provider to one account, pause an account, and go
// back to the automatic order. The dashboard, the CLI and agents all use this one endpoint.

// maxOverrideMinutes caps a timed rule at thirty days.
const maxOverrideMinutes = 30 * 24 * 60

// overrideRequest is the body of POST /api/v1/overrides.
type overrideRequest struct {
	// Op is "pin", "credits", "pause", "resume", "unpin" or "clear".
	Op string `json:"op"`
	// Account names the account: its id, its email or its display name.
	Account string `json:"account"`
	// Provider narrows "unpin" and "clear" to one provider.
	Provider string `json:"provider"`
	// AllowCredits lets a pinned account spend credits on every model.
	AllowCredits bool `json:"allowCredits"`
	// A credits-only edit must still refer to the active pin the reader saw.
	ExpectedUntil string `json:"expectedUntil"`
	// Minutes ends the rule after that long; UntilReset ends it at the account's weekly
	// reset. With neither, the rule stays until it is turned off.
	Minutes    int  `json:"minutes"`
	UntilReset bool `json:"untilReset"`
}

func (s *Server) currentAccounts(r *http.Request) []pool.AccountStatus {
	if s.demo {
		return s.demoFor(r).Pool.Accounts
	}
	if s.pool != nil {
		return s.pool.Snapshot().Accounts
	}
	return nil
}

func (s *Server) currentOverrides() []pool.Override {
	if s.demo {
		s.demoMu.Lock()
		defer s.demoMu.Unlock()
		return pool.ActiveOverrides(s.demoOverrides, s.nowFn())
	}
	if s.pool != nil {
		return s.pool.Overrides()
	}
	return []pool.Override{}
}

func (s *Server) storeOverrides(previous, next []pool.Override) error {
	if s.demo {
		s.demoMu.Lock()
		defer s.demoMu.Unlock()
		if !slices.Equal(previous, pool.ActiveOverrides(s.demoOverrides, s.nowFn())) {
			return pool.ErrOverridesChanged
		}
		s.demoOverrides = next
		return nil
	}
	return s.pool.CompareAndSetOverrides(previous, next)
}

// findAccount resolves what a person or an agent would type: the account's id, its
// email or its display name, in any case. Two accounts that match are an error, never a guess.
func findAccount(accounts []pool.AccountStatus, query string) (pool.AccountStatus, error) {
	want := strings.ToLower(strings.TrimSpace(query))
	if want == "" {
		return pool.AccountStatus{}, fmt.Errorf("account is required")
	}
	var found []pool.AccountStatus
	for _, a := range accounts {
		names := []string{a.ID, a.Name, strings.TrimSuffix(a.Name, ".json"), a.Email, a.DisplayName}
		for _, name := range names {
			if name != "" && strings.ToLower(name) == want {
				found = append(found, a)
				break
			}
		}
	}
	switch len(found) {
	case 0:
		return pool.AccountStatus{}, fmt.Errorf("no account matches %q", query)
	case 1:
		return found[0], nil
	default:
		ids := make([]string, 0, len(found))
		for _, a := range found {
			ids = append(ids, a.ID)
		}
		return pool.AccountStatus{}, fmt.Errorf("%q matches more than one account (%s); use the account id", query, strings.Join(ids, ", "))
	}
}

// providerName is the name people use for a provider.
func providerName(p pool.Provider) string {
	switch p {
	case pool.ProviderClaude:
		return "Claude"
	case pool.ProviderCodex:
		return "Codex"
	case pool.ProviderAntigravity:
		return "Google"
	case pool.ProviderXAI:
		return "xAI"
	default:
		return string(p)
	}
}

func accountLabel(a pool.AccountStatus) string {
	switch {
	case a.DisplayName != "":
		return a.DisplayName
	case a.Email != "":
		return a.Email
	default:
		return a.Name
	}
}

// overrideEnd works out when a rule ends: at the account's weekly reset, after a number
// of minutes, or never (empty).
func overrideEnd(req overrideRequest, account pool.AccountStatus, now time.Time) (string, error) {
	if req.UntilReset {
		if req.Minutes != 0 {
			return "", fmt.Errorf("choose either minutes or the weekly reset")
		}
		if account.Usage == nil || account.Usage.Weekly == nil || account.Usage.Weekly.ResetsAt == nil {
			return "", fmt.Errorf("%s has no weekly reset on record", accountLabel(account))
		}
		reset := time.UnixMilli(*account.Usage.Weekly.ResetsAt)
		if !reset.After(now) {
			return "", fmt.Errorf("%s's weekly reset has already passed", accountLabel(account))
		}
		return reset.UTC().Format(time.RFC3339), nil
	}
	if req.Minutes < 0 || req.Minutes > maxOverrideMinutes {
		return "", fmt.Errorf("minutes must be between 0 and %d", maxOverrideMinutes)
	}
	if req.Minutes == 0 {
		return "", nil
	}
	return now.Add(time.Duration(req.Minutes) * time.Minute).UTC().Format(time.RFC3339), nil
}

func (s *Server) handleOverridesGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": s.nowFn().UTC().Format(time.RFC3339),
		"overrides":   s.currentOverrides(),
	})
}

func (s *Server) handleOverridesPost(w http.ResponseWriter, r *http.Request) {
	var req overrideRequest
	if err := readJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if !s.demo && s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	now := s.nowFn()
	accounts := s.currentAccounts(r)
	current := s.currentOverrides()
	fail := func(status int, err error) {
		writeJSON(w, status, map[string]any{"error": err.Error()})
	}

	var next []pool.Override
	var title, detail string
	req.Op = strings.ToLower(strings.TrimSpace(req.Op))
	switch req.Op {
	case "credits":
		account, err := findAccount(accounts, req.Account)
		if err != nil {
			fail(http.StatusNotFound, err)
			return
		}
		if account.Provider != pool.ProviderCodex || req.Minutes != 0 || req.UntilReset {
			fail(http.StatusBadRequest, fmt.Errorf("credit edits require a Codex pin and cannot change its duration"))
			return
		}
		for i, rule := range current {
			if rule.Kind == pool.OverridePin && rule.Account == account.Name && rule.Provider == account.Provider && rule.Until == req.ExpectedUntil {
				next = slices.Clone(current)
				next[i].AllowCredits = req.AllowCredits
				break
			}
		}
		if next == nil {
			fail(http.StatusConflict, pool.ErrOverridesChanged)
			return
		}
		title = "Restored credit rules for " + accountLabel(account)
		if req.AllowCredits {
			title = "Allowed credits on every model for " + accountLabel(account)
		}
	case "pin", "pause":
		account, err := findAccount(accounts, req.Account)
		if err != nil {
			fail(http.StatusNotFound, err)
			return
		}
		until, err := overrideEnd(req, account, now)
		if err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
		rule := pool.Override{
			Kind:     pool.OverridePause,
			Account:  account.Name,
			Provider: account.Provider,
			Since:    now.UTC().Format(time.RFC3339),
			Until:    until,
		}
		ends := "until you turn it off"
		if until != "" {
			ends = "until " + until
		}
		if req.Op == "pin" {
			rule.Kind = pool.OverridePin
			rule.AllowCredits = req.AllowCredits
			title = fmt.Sprintf("%s is the only %s account in use", accountLabel(account), providerName(account.Provider))
			detail = "Every other " + providerName(account.Provider) + " account is set aside " + ends + "."
			if rule.AllowCredits {
				detail += " Credits are allowed on every model for this account."
			}
		} else {
			title = fmt.Sprintf("%s paused", accountLabel(account))
			detail = "Taken out of rotation " + ends + "."
		}
		next = pool.SetOverride(current, rule)
	case "resume":
		account, err := findAccount(accounts, req.Account)
		if err != nil {
			fail(http.StatusNotFound, err)
			return
		}
		var dropped []pool.Override
		next, dropped = pool.DropOverrides(current, func(o pool.Override) bool {
			return o.Kind == pool.OverridePause && o.Account == account.Name
		})
		if len(dropped) == 0 {
			// Say why, when the account is out of rotation for another reason.
			for _, o := range current {
				if o.Kind == pool.OverridePin && o.Provider == account.Provider && o.Account != account.Name {
					fail(http.StatusConflict, fmt.Errorf("%s is set aside while %s is pinned; unpin %s to bring it back", accountLabel(account), o.Account, providerName(account.Provider)))
					return
				}
			}
			fail(http.StatusConflict, fmt.Errorf("%s is not paused", accountLabel(account)))
			return
		}
		title = fmt.Sprintf("%s is back in rotation", accountLabel(account))
	case "unpin", "clear":
		provider := pool.Provider(strings.ToLower(strings.TrimSpace(req.Provider)))
		if provider == "" && strings.TrimSpace(req.Account) != "" {
			account, err := findAccount(accounts, req.Account)
			if err != nil {
				fail(http.StatusNotFound, err)
				return
			}
			provider = account.Provider
		}
		pinsOnly := req.Op == "unpin"
		var dropped []pool.Override
		next, dropped = pool.DropOverrides(current, func(o pool.Override) bool {
			if provider != "" && o.Provider != provider {
				return false
			}
			return !pinsOnly || o.Kind == pool.OverridePin
		})
		if len(dropped) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "changed": false, "overrides": current})
			return
		}
		scope := "Routing"
		if provider != "" {
			scope = providerName(provider)
		}
		title = scope + " is back to the automatic order"
		detail = fmt.Sprintf("%d manual rule(s) removed.", len(dropped))
	default:
		fail(http.StatusBadRequest, fmt.Errorf("op must be pin, credits, pause, resume, unpin or clear"))
		return
	}

	if err := s.storeOverrides(current, next); err != nil {
		status := http.StatusInternalServerError
		if err == pool.ErrOverridesChanged {
			status = http.StatusConflict
		}
		fail(status, err)
		return
	}
	if s.telemetry != nil && !s.demo {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Severity: "info", Category: "policy", Title: title, Detail: detail})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "changed": true, "overrides": pool.ActiveOverrides(next, now), "summary": title})
}

// overlayOverrides lays the manual rules over a set of accounts that carry only their
// automatic decisions (the demo data, which is rebuilt on every request).
func overlayOverrides(accounts []pool.AccountStatus, overrides []pool.Override, now time.Time) {
	decisions := pool.ApplyOverrides(pool.DecisionsOf(accounts), overrides, now)
	for i := range accounts {
		d := decisions[i]
		accounts[i].Priority = d.Priority
		accounts[i].ExcludedModels = d.ExcludedModels
		accounts[i].Reason = d.Reason
		accounts[i].Manual = d.Manual
	}
}
