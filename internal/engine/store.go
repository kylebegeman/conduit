package engine

import (
	"context"
	"strings"

	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// The SDK's file watcher normally copies the plan from saved metadata.
// Without it, startup would give every Codex login the Pro catalog.
type accountStore struct{ *sdkAuth.FileTokenStore }

func (s *accountStore) List(ctx context.Context) ([]*auth.Auth, error) {
	accounts, err := s.FileTokenStore.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		if a == nil || a.Provider != "codex" {
			continue
		}
		plan, _ := a.Metadata["plan_type"].(string)
		plan = strings.ToLower(strings.TrimSpace(plan))
		switch plan {
		case "team", "business", "go", "plus", "pro", "promax", "free":
		default:
			plan = "free"
		}
		if a.Attributes == nil {
			a.Attributes = make(map[string]string)
		}
		a.Attributes["plan_type"] = plan
	}
	return accounts, nil
}
