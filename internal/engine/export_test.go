package engine

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

var StartFixture = start

func (e *Engine) UseFileFixture(p auth.ProviderExecutor) {
	e.manager.RegisterExecutor(e.wrap(p.Identifier(), p))
}

func (e *Engine) UseRefreshFixture(t *testing.T, name string, onRefresh func()) {
	t.Helper()
	e.UseFileFixture(&unauthorized{onRefresh: onRefresh})
	_, ok, err := e.manager.Modify(auth.WithSkipPersist(t.Context()), name, 0, func(a *auth.Auth) error {
		a.Metadata["access_token"] = "expired"
		a.Metadata["refresh_token"] = "synthetic"
		return nil
	})
	if !ok || err != nil {
		t.Fatalf("could not prepare synthetic refresh: %v", err)
	}
}
