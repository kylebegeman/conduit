package migration

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kylebegeman/conduit/internal/pool"
)

var (
	creditPattern = regexp.MustCompile(`^[a-zA-Z0-9.*_-]{1,120}$`)
	watchModel    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,199}$`)
)

func validTime(s string) bool {
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}

func validName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\\") && !strings.ContainsFunc(name, unicode.IsControl)
}

func (p *plan) controller(raw []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return errInvalid
	}
	s := &p.settings
	for name, value := range fields {
		var dst any
		switch name {
		case "intervalSeconds":
			dst = &s.IntervalSeconds
		case "codexCreditModels":
			dst = &s.CodexCreditModels
		case "dryRun":
			dst = &s.DryRun
		case "resetWindowAlerts":
			dst = &s.ResetWindowAlerts
		case "resetWindowMinutes":
			dst = &s.ResetWindowMinutes
		case "resetMinRemainingPercent":
			dst = &s.ResetMinRemainingPercent
		case "notify":
			dst = new(bool)
			p.Warnings = append(p.Warnings, "Desktop notification preferences do not transfer.")
		default:
			return errInvalid
		}
		if string(value) == "null" || json.Unmarshal(value, dst) != nil {
			return errInvalid
		}
	}
	if s.IntervalSeconds < 30 || s.IntervalSeconds > 86400 || len(s.CodexCreditModels) > 100 ||
		s.ResetWindowMinutes < 1 || s.ResetWindowMinutes > 1440 || s.ResetMinRemainingPercent < 1 || s.ResetMinRemainingPercent > 100 {
		return errInvalid
	}
	for _, pattern := range s.CodexCreditModels {
		if !creditPattern.MatchString(pattern) {
			return errInvalid
		}
	}
	if s.DryRun {
		p.Warnings = append(p.Warnings, "Saved controller dryRun is set. It does not disable embedded inference. Keep clients disconnected until approved.")
	}
	return nil
}

// xAI can write the full labelled subscription window before the next
// Switchboard restart normalizes it to a plain usage window.
type window struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Kind  string   `json:"kind"`
	Used  *float64 `json:"usedPercent"`
	Reset *int64   `json:"resetsAt"`
}

func (w window) valid() bool {
	return w.Used != nil && *w.Used >= 0 && *w.Used <= 100 && (w.Reset == nil || *w.Reset > 0)
}

// limits-history.json contains nested allowance windows, not Conduit points.
// Flatten explicit observations only. Do not turn a cached status into usage.
func (p *plan) history(raw []byte) error {
	var src []struct {
		Account  string          `json:"account"`
		Provider pool.Provider   `json:"provider"`
		At       int64           `json:"at"`
		Session  json.RawMessage `json:"session"`
		Weekly   json.RawMessage `json:"weekly"`
		Credits  json.RawMessage `json:"credits"`
		Scoped   []struct {
			window
			Model string `json:"model"`
		} `json:"scoped"`
	}
	if strict(raw, &src) != nil || len(src) > 20000 {
		return errInvalid
	}
	cutoff := p.now.Add(-7 * 24 * time.Hour).UnixMilli()
	points := make([]pool.HistoryPoint, 0, len(src))
	for _, point := range src {
		h := pool.HistoryPoint{Account: point.Account, Provider: point.Provider, At: point.At}
		if !validName(h.Account) || !pool.IsValidProvider(string(h.Provider)) || h.At <= 0 || h.At > p.now.UnixMilli() ||
			point.Scoped == nil || json.Unmarshal(point.Credits, &h.CreditBal) != nil || h.CreditBal != nil && *h.CreditBal < 0 {
			return errInvalid
		}
		var session, weekly *window
		if strict(point.Session, &session) != nil || strict(point.Weekly, &weekly) != nil ||
			session != nil && !session.valid() || weekly != nil && !weekly.valid() {
			return errInvalid
		}
		if session != nil {
			h.SessionUsed, h.SessionRst = session.Used, session.Reset
		}
		if weekly != nil {
			h.WeeklyUsed, h.WeeklyRst = weekly.Used, weekly.Reset
		}
		for _, scope := range point.Scoped {
			if scope.Model == "" || !scope.valid() {
				return errInvalid
			}
			h.Scoped = append(h.Scoped, pool.ScopedLimit{Model: scope.Model, UsedPercent: *scope.Used, ResetsAt: scope.Reset})
		}
		if h.At < cutoff {
			p.Expired++
			continue
		}
		points = append(points, h)
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].At < points[j].At })
	p.History = len(points)
	return p.save("state/history.json", points)
}

func (p *plan) metadata(raw []byte) error {
	var src struct {
		Version  int `json:"version"`
		Accounts map[string]struct {
			Label      json.RawMessage `json:"label"`
			Enrollment json.RawMessage `json:"enrollment"`
		} `json:"accounts"`
		Watches []struct {
			Model     string `json:"model"`
			CreatedAt string `json:"createdAt"`
		} `json:"watches"`
	}
	if strict(raw, &src) != nil || src.Version != 1 || src.Accounts == nil || src.Watches == nil || len(src.Watches) > 100 {
		return errInvalid
	}
	out := pool.AccountMetadata{Version: 1, DisplayNames: make(map[string]string), Watches: []pool.ModelWatch{}}
	enrollment := false
	for name, account := range src.Accounts {
		var label string
		if !validName(name) || json.Unmarshal(account.Label, &label) != nil || strings.ContainsFunc(label, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) {
			return errInvalid
		}
		clean, err := pool.ValidateDisplayName(label)
		if err != nil {
			return errInvalid
		}
		if clean != "" {
			out.DisplayNames[name] = clean
		}
		enrollment = enrollment || account.Enrollment != nil
	}
	if enrollment {
		p.Warnings = append(p.Warnings, "Enrollment events are not imported.")
	}
	seen := map[string]bool{}
	for _, w := range src.Watches {
		if !watchModel.MatchString(w.Model) || !validTime(w.CreatedAt) || seen[w.Model] {
			return errInvalid
		}
		seen[w.Model] = true
		out.Watches = append(out.Watches, pool.ModelWatch{Model: w.Model, CreatedAt: w.CreatedAt})
	}
	p.Labels, p.Watches = len(out.DisplayNames), len(out.Watches)
	return p.save("state/account-metadata.json", out)
}

// Import only durable memory. A status snapshot can contain private details
// and stale authorization. Embedded dispatch invalidates restored status rows.
type memory struct {
	Failures    int                 `json:"failureCount,omitempty"`
	Rejected    bool                `json:"loginRejected,omitempty"`
	PausedUntil string              `json:"pausedUntil,omitempty"`
	Applied     *pool.AppliedPolicy `json:"applied,omitempty"`
}

type appliedRule struct {
	Priority *int     `json:"priority"`
	Excluded []string `json:"excludedModels"`
}

func (a appliedRule) policy() (*pool.AppliedPolicy, error) {
	if a.Priority == nil || a.Excluded == nil {
		return nil, errInvalid
	}
	return &pool.AppliedPolicy{Priority: *a.Priority, ExcludedModels: a.Excluded}, nil
}

func (p *plan) status(raw []byte) error {
	var src struct {
		UpdatedAt string `json:"updatedAt"`
		Accounts  []struct {
			Name        string            `json:"name"`
			Provider    pool.Provider     `json:"provider"`
			State       pool.AccountState `json:"state"`
			Failures    int               `json:"usageFailures"`
			PausedUntil *time.Time        `json:"usagePausedUntil"`
			Applied     *appliedRule      `json:"applied"`
		} `json:"accounts"`
	}
	if json.Unmarshal(raw, &src) != nil || !validTime(src.UpdatedAt) || src.Accounts == nil {
		return errInvalid
	}
	for _, account := range src.Accounts {
		if !validName(account.Name) || !pool.IsValidProvider(string(account.Provider)) || p.providers[account.Name] != "" ||
			account.Failures < 0 || account.Failures > maxSafeInteger {
			return errInvalid
		}
		switch account.State {
		case pool.StateReady, pool.StateUnknown, pool.StateSessionLimited, pool.StateCredits, pool.StateExhausted, pool.StateSignedOut:
		default:
			return errInvalid
		}
		p.providers[account.Name] = account.Provider
		entry := memory{Failures: account.Failures, Rejected: account.State == pool.StateSignedOut}
		if until := account.PausedUntil; until != nil && until.After(p.now) {
			if until.After(p.now.Add(24 * time.Hour)) {
				return errInvalid
			}
			entry.PausedUntil = until.UTC().Format(time.RFC3339Nano)
			p.Backoffs++
		}
		if account.Applied != nil {
			var err error
			entry.Applied, err = account.Applied.policy()
			if err != nil {
				return err
			}
		}
		p.runtime[account.Name] = entry
	}
	p.Warnings = append(p.Warnings, "Status supplies backoffs and applied policy only. Live catalog, quota, native cooldowns and health require fresh checks.")
	return nil
}

func (p *plan) applied(raw []byte) error {
	var rules map[string]appliedRule
	if strict(raw, &rules) != nil {
		return errInvalid
	}
	for name, rule := range rules {
		origin, err := rule.policy()
		if !validName(name) || err != nil {
			return errInvalid
		}
		entry := p.runtime[name]
		entry.Applied = origin
		p.runtime[name] = entry
	}
	return nil
}

func (p *plan) saveRuntime() error {
	if len(p.runtime) == 0 {
		return nil
	}
	for _, entry := range p.runtime {
		if entry.Applied != nil {
			p.Applied++
		}
	}
	return p.save("state/pool-runtime.json", struct {
		Version int               `json:"version"`
		SavedAt string            `json:"savedAt"`
		Entries map[string]memory `json:"entries"`
	}{1, p.now.Format(time.RFC3339), p.runtime})
}

// A Conduit-format overrides.json can accompany the source snapshot. Never
// infer pins from historical priority or authorize a new spending exception.
func (p *plan) overrides(raw []byte) error {
	var rules []pool.Override
	if strict(raw, &rules) != nil {
		return errInvalid
	}
	active := []pool.Override{}
	for _, rule := range rules {
		if !validName(rule.Account) || !pool.IsValidProvider(string(rule.Provider)) ||
			rule.Kind != pool.OverridePause && rule.Kind != pool.OverridePin ||
			rule.Since != "" && !validTime(rule.Since) || rule.Until != "" && !validTime(rule.Until) {
			return errInvalid
		}
		if rule.Expired(p.now) {
			continue
		}
		if rule.AllowCredits {
			return errors.New("credit exceptions require explicit reauthorization after migration")
		}
		if known := p.providers[rule.Account]; known != "" && known != rule.Provider {
			return errInvalid
		}
		p.providers[rule.Account] = rule.Provider
		next := pool.SetOverride(active, rule)
		if len(next) != len(active)+1 {
			return errors.New("conflicting manual rules")
		}
		active = next
	}
	p.Overrides = len(active)
	return p.save("state/overrides.json", active)
}
