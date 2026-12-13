package migration

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
)

// Switchboard represents an unlimited numeric limit as null. The field must
// exist. An explicit zero or an omitted limit is not a synonym for unlimited.
type limit struct {
	present bool
	value   int64
}

func (l *limit) UnmarshalJSON(raw []byte) error {
	l.present = true
	if string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, &l.value); err != nil || l.value < 1 {
		return errInvalid
	}
	return nil
}

func (l limit) valid(maximum int64) bool {
	return l.present && l.value <= maximum
}

type client struct {
	Models          json.RawMessage `json:"allowedModels"`
	Credits         string          `json:"credits"`
	MaxConcurrent   limit           `json:"maxConcurrent"`
	RequestsPerDay  limit           `json:"requestsPerDay"`
	TokensPerDay    limit           `json:"tokensPerDay"`
	MaxOutputTokens limit           `json:"maxOutputTokens"`
}

var modelID = regexp.MustCompile(`^(gpt|claude|gemini|grok)-[a-z0-9][a-z0-9.-]{0,95}$`)

func (cl client) profile(name, personal string) (config.ClientConfig, error) {
	var out config.ClientConfig
	if !cl.MaxConcurrent.valid(10000) || !cl.RequestsPerDay.valid(1e9) || !cl.TokensPerDay.valid(1e12) ||
		!cl.MaxOutputTokens.valid(1e7) || (cl.Credits != "preserve" && cl.Credits != "inherit") ||
		json.Unmarshal(cl.Models, &out.AllowedModels) != nil {
		return out, errInvalid
	}
	out.MaxConcurrent = int(cl.MaxConcurrent.value)
	out.RequestsPerDay = int(cl.RequestsPerDay.value)
	out.TokensPerDay = cl.TokensPerDay.value
	out.MaxOutputTokens = int(cl.MaxOutputTokens.value)
	out.Credits = cl.Credits
	out.StrictRoutingFields = true
	out.CanonicalizeJSON = true
	switch name {
	case personal:
		out.Interactive = true
		out.AllowWebSockets = true
		out.AllowDeviceHeader = true
		out.AllowThreadHeader = true
	case "ci":
		out.Routes = []string{"messages", "messages_count"}
		out.ProviderPins = map[string]string{"claude-*": "claude/"}
	default:
		out.Routes = []string{"models", "responses", "chat"}
		out.ForbidModelSubstring = []string{"claude", "anthropic"}
		out.ProviderPins = map[string]string{"gpt-*": "codex/", "gemini-*": "antigravity/", "grok-*": "xai/"}
	}
	if out.AllowedModels == nil {
		if name != personal {
			return out, errInvalid
		}
		return out, nil
	}
	if len(*out.AllowedModels) > 256 {
		return out, errInvalid
	}
	seen := map[string]bool{}
	for _, model := range *out.AllowedModels {
		if !modelID.MatchString(model) || seen[model] {
			return out, errInvalid
		}
		seen[model] = true
		if name == "ci" {
			switch model {
			case "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5":
			default:
				return out, errInvalid
			}
		} else if name != personal && (strings.Contains(model, "claude") || strings.Contains(model, "anthropic")) {
			return out, errInvalid
		}
	}
	return out, nil
}

func (p *plan) clients(raw []byte, personal string) error {
	var src struct {
		Version       int               `json:"version"`
		MaxConcurrent limit             `json:"maxConcurrent"`
		Reserved      *int              `json:"interactiveReserved"`
		Clients       map[string]client `json:"clients"`
	}
	if strict(raw, &src) != nil || src.Version < 1 || src.Version > 3 || !src.MaxConcurrent.valid(10000) ||
		src.Reserved == nil || *src.Reserved < 0 || int64(*src.Reserved) > src.MaxConcurrent.value || len(src.Clients) == 0 {
		return errInvalid
	}
	if _, ok := src.Clients[personal]; !ok || personal == "" || personal == "ci" {
		return errors.New("identify the interactive resource with --personal-client")
	}
	p.cfg.Resources = config.ResourcesConfig{MaxConcurrent: int(src.MaxConcurrent.value), InteractiveReserved: *src.Reserved}
	p.cfg.Clients = make(map[string]config.ClientConfig)
	saved := policy.MutablePoliciesFile{
		Version: 1, MaxConcurrent: p.cfg.Resources.MaxConcurrent, InteractiveReserved: *src.Reserved,
		Clients: make(map[string]policy.MutableClientPolicy),
	}
	for name, cl := range src.Clients {
		profile, err := cl.profile(name, personal)
		if err != nil {
			return err
		}
		p.cfg.Clients[name] = profile
		saved.Clients[name] = policy.MutableClientPolicy{
			AllowedModels: profile.AllowedModels, Credits: profile.Credits, MaxConcurrent: profile.MaxConcurrent,
			RequestsPerDay: profile.RequestsPerDay, TokensPerDay: profile.TokensPerDay, MaxOutputTokens: profile.MaxOutputTokens,
		}
	}
	p.Clients = len(saved.Clients)
	p.Warnings = append(p.Warnings, "Only saved resource clients are configured. Verify interactive, app and CI boundaries before provisioning keys.")
	return p.save("clients.json", saved)
}

const maxSafeInteger = 1<<53 - 1

func (p *plan) ledger(raw []byte) error {
	var src struct {
		Version   int             `json:"version"`
		Day       string          `json:"day"`
		UpdatedAt json.RawMessage `json:"updatedAt"`
		Recovered *int            `json:"recoveredReservations"`
		Clients   map[string]struct {
			Requests *int   `json:"requests"`
			Tokens   *int64 `json:"tokens"`
			Active   *int   `json:"active"`
		} `json:"clients"`
	}
	if strict(raw, &src) != nil || src.Version < 1 || src.Version > 3 || len(src.Clients) == 0 ||
		src.Recovered == nil || *src.Recovered < 0 || *src.Recovered > maxSafeInteger {
		return errInvalid
	}
	today := p.now.Format(time.DateOnly)
	if _, err := time.Parse(time.DateOnly, src.Day); err != nil || src.Day > today {
		return errors.New("invalid or future UTC ledger day")
	}
	out := policy.LedgerSnapshot{
		Version: 1, Day: src.Day, RecoveredReservations: *src.Recovered, Clients: make(map[string]policy.ClientCounter),
	}
	if string(src.UpdatedAt) == "null" {
		out.UpdatedAt = p.now.Format(time.RFC3339)
		p.Warnings = append(p.Warnings, "Ledger timestamp was null. Used the conversion time and kept the original UTC day.")
	} else if json.Unmarshal(src.UpdatedAt, &out.UpdatedAt) != nil || !validTime(out.UpdatedAt) || !strings.HasSuffix(out.UpdatedAt, "Z") {
		return errInvalid
	}
	for name, count := range src.Clients {
		if !clientName.MatchString(name) || count.Requests == nil || *count.Requests < 0 || *count.Requests > maxSafeInteger ||
			count.Tokens == nil || *count.Tokens < 0 || *count.Tokens > maxSafeInteger ||
			count.Active == nil || *count.Active < 0 || *count.Active > maxSafeInteger-p.Active-*src.Recovered {
			return errInvalid
		}
		p.Active += *count.Active
		// There is no independent reservedTokens field in the source. Keep the
		// recorded charge intact. Conduit's first open recovers Active once.
		out.Clients[name] = policy.ClientCounter{Requests: *count.Requests, Tokens: *count.Tokens, Active: *count.Active}
	}
	for name, profile := range p.cfg.Clients {
		if _, ok := out.Clients[name]; !ok && (profile.RequestsPerDay > 0 || profile.TokensPerDay > 0) {
			return errors.New("missing accounting for a budgeted client")
		}
	}
	if src.Day != today {
		if p.Active != 0 {
			return errors.New("previous-day holds require a drained, reconciled snapshot")
		}
		p.Warnings = append(p.Warnings, "Ledger predates today. Conduit resets daily spend at UTC rollover.")
	}
	if p.Active > 0 {
		p.Warnings = append(p.Warnings, "Outstanding reservations will be recovered once on startup. Drain and reconcile all charges before real cutover.")
	}
	p.Counters = len(out.Clients)
	// Use the canonical version-one record accepted by the accounting reader.
	return p.save("state/ledger.json", out)
}

var clientName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
