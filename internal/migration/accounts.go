package migration

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode"
)

// Only flat, native OAuth exports. An SDK file can also carry proxy URLs,
// provider endpoints, custom headers and routing metadata. Unknown extensions
// must not quietly become executable configuration on the new host.
func (p *plan) copyAccounts(dir *inputDir) error {
	if len(dir.names) == 0 || len(dir.names) > 256 {
		return errInvalid
	}
	var total int
	seen := map[string]bool{}
	for name := range dir.names {
		key := strings.ToLower(name)
		if !validName(name) || strings.HasPrefix(name, ".") || filepath.Ext(name) != ".json" || seen[key] {
			return errInvalid
		}
		seen[key] = true
		raw, err := dir.read(name, 1<<20)
		total += len(raw)
		if err != nil || total > 32<<20 {
			return errInvalid
		}
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil {
			return errInvalid
		}
		provider, _ := fields["type"].(string)
		switch provider {
		case "codex", "antigravity", "xai":
		default:
			return errInvalid
		}
		if known := p.providers[name]; known != "" && string(known) != provider {
			return errInvalid
		}
		access, _ := fields["access_token"].(string)
		if access == "" || strings.ContainsFunc(access, unicode.IsSpace) {
			return errInvalid
		}
		for field, value := range fields {
			switch field {
			case "type", "access_token", "refresh_token", "id_token", "account_id", "email",
				"plan_type", "last_refresh", "expired", "project_id", "scope", "paid_tier",
				"token_type", "sub", "label":
				if s, ok := value.(string); !ok || strings.ContainsFunc(s, unicode.IsControl) {
					return errInvalid
				}
			case "disabled", "websockets", "aicode_scope_granted":
				if _, ok := value.(bool); !ok {
					return errInvalid
				}
			case "priority", "timestamp", "expires_in":
				if _, ok := value.(float64); !ok {
					return errInvalid
				}
			case "excluded_models":
				list, ok := value.([]any)
				if !ok {
					return errInvalid
				}
				for _, v := range list {
					if _, ok := v.(string); !ok {
						return errInvalid
					}
				}
			default:
				return errInvalid
			}
		}
		p.files[filepath.Join("accounts", name)] = raw
		p.Accounts++
	}
	return nil
}
