package engine

import (
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

var StartFixture = start

func (e *Engine) UseFileFixture(p auth.ProviderExecutor) {
	e.manager.RegisterExecutor(e.wrap(p.Identifier(), p))
}
