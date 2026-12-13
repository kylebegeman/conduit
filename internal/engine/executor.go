package engine

import (
	"context"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/httptransport"
)

// Recheck at each executor entry. An immediate 401 refresh may reuse an
// earlier selection and skip the after-auth interceptor entirely.
type guarded struct {
	auth.ProviderExecutor
	engine *Engine
}

func (e *Engine) wrap(_ string, inner auth.ProviderExecutor) auth.ProviderExecutor {
	return &guarded{inner, e}
}
func (g *guarded) Unwrap() auth.ProviderExecutor { return g.ProviderExecutor }
func (g *guarded) ForAPIKey() auth.ProviderExecutor {
	if inner, ok := g.ProviderExecutor.(auth.APIKeyConfigExecutor); ok {
		return &guarded{inner.ForAPIKey(), g.engine}
	}
	return g
}
func (g *guarded) Execute(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (executor.Response, error) {
	if err := g.engine.authorize(ctx, a, &r, &o); err != nil {
		return executor.Response{}, err
	}
	return g.ProviderExecutor.Execute(g.dispatchContext(ctx, a), a, r, o)
}
func (g *guarded) ExecuteStream(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (*executor.StreamResult, error) {
	if err := g.engine.authorize(ctx, a, &r, &o); err != nil {
		return nil, err
	}
	return g.ProviderExecutor.ExecuteStream(g.dispatchContext(ctx, a), a, r, o)
}
func (g *guarded) CountTokens(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (executor.Response, error) {
	if err := g.engine.authorize(ctx, a, &r, &o); err != nil {
		return executor.Response{}, err
	}
	return g.ProviderExecutor.CountTokens(g.dispatchContext(ctx, a), a, r, o)
}
func (g *guarded) ShouldPrepareRequestAuth(a *auth.Auth) bool {
	p, ok := g.ProviderExecutor.(auth.RequestAuthPreparer)
	return ok && p.ShouldPrepareRequestAuth(a)
}
func (g *guarded) PrepareRequestAuth(ctx context.Context, a *auth.Auth) (*auth.Auth, error) {
	if p, ok := g.ProviderExecutor.(auth.RequestAuthPreparer); ok {
		return p.PrepareRequestAuth(ctx, a)
	}
	return a, nil
}
func (g *guarded) PrepareRequest(r *http.Request, a *auth.Auth) error {
	if v, ok := g.ProviderExecutor.(interface {
		PrepareRequest(*http.Request, *auth.Auth) error
	}); ok {
		return v.PrepareRequest(r, a)
	}
	return nil
}
func (g *guarded) CloseExecutionSession(id string) {
	if c, ok := g.ProviderExecutor.(auth.ExecutionSessionCloser); ok {
		c.CloseExecutionSession(id)
	}
}
func (g *guarded) CloseAuthExecutionSessions(id string) {
	if c, ok := g.ProviderExecutor.(auth.AuthExecutionSessionCloser); ok {
		c.CloseAuthExecutionSessions(id)
	}
}
func (g *guarded) SharesExecutionSessionsWith(other auth.ProviderExecutor) bool {
	c, ok := g.ProviderExecutor.(auth.ExecutionSessionSharer)
	if u, isWrapper := other.(auth.ExecutorUnwrapper); isWrapper {
		other = u.Unwrap()
	}
	return ok && c.SharesExecutionSessionsWith(other)
}
func (g *guarded) SupportsApplyPatch() bool {
	p, ok := g.ProviderExecutor.(interface{ SupportsApplyPatch() bool })
	return ok && p.SupportsApplyPatch()
}
func (g *guarded) UpstreamDisconnectChan(id string) <-chan error {
	if c, ok := g.ProviderExecutor.(interface{ UpstreamDisconnectChan(string) <-chan error }); ok {
		return c.UpstreamDisconnectChan(id)
	}
	return nil
}
func (g *guarded) InterruptExecutionSession(ctx context.Context, id string, payload []byte) error {
	if c, ok := g.ProviderExecutor.(interface {
		InterruptExecutionSession(context.Context, string, []byte) error
	}); ok {
		return c.InterruptExecutionSession(ctx, id, payload)
	}
	return executor.ErrNoActiveUpstreamWebsocket
}

func (g *guarded) ReportsAntigravityBusinessAttempt() bool {
	v, ok := g.ProviderExecutor.(auth.AntigravityBusinessAttemptReporter)
	return ok && v.ReportsAntigravityBusinessAttempt()
}
func (g *guarded) SupportsAntigravityCrossAccountSignatureScrubbing() bool {
	v, ok := g.ProviderExecutor.(interface{ SupportsAntigravityCrossAccountSignatureScrubbing() bool })
	return ok && v.SupportsAntigravityCrossAccountSignatureScrubbing()
}
func (g *guarded) SupportsNativeToolSearch(a *auth.Auth, model string) bool {
	v, ok := g.ProviderExecutor.(interface{ SupportsNativeToolSearch(*auth.Auth, string) bool })
	return ok && v.SupportsNativeToolSearch(a, model)
}

// Antigravity can retry a 401 within a single executor invocation. Revalidate
// on each HTTP attempt too. Delegate to the SDK-selected transport with a
// cancelled context when authorization has expired. Never read or save bodies.
func (g *guarded) dispatchContext(ctx context.Context, a *auth.Auth) context.Context {
	turn := currentTurn(ctx)
	id, index, provider, epoch := a.ID, a.Index, a.Provider, a.RegistrationEpoch
	return httptransport.WithDecorator(ctx, func(next http.RoundTripper) http.RoundTripper {
		return dispatchTransport{next: next, allowed: func() bool {
			latest, ok := g.engine.manager.GetByID(id)
			if !ok || latest.Index != index || latest.Provider != provider || latest.RegistrationEpoch != epoch {
				return false
			}
			_, _, allowed := g.engine.eligible(turn, latest)
			return allowed
		}}
	})
}

type dispatchTransport struct {
	next    http.RoundTripper
	allowed func() bool
}

func (d dispatchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !d.allowed() {
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		r = r.WithContext(ctx)
	}
	return d.next.RoundTrip(r)
}
