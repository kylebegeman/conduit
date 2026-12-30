package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/jsonscan"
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
	attempt, err := g.engine.authorize(ctx, a, &r, &o)
	if err != nil {
		return executor.Response{}, err
	}
	result, err := g.ProviderExecutor.Execute(g.dispatchContext(ctx, a, attempt), dispatchAuth(ctx, a), r, o)
	return attempt.response(result, err)
}
func (g *guarded) ExecuteStream(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (*executor.StreamResult, error) {
	attempt, err := g.engine.authorize(ctx, a, &r, &o)
	if err != nil {
		return nil, err
	}
	result, err := g.ProviderExecutor.ExecuteStream(g.dispatchContext(ctx, a, attempt), dispatchAuth(ctx, a), r, o)
	if err != nil {
		err = attempt.executionError(err)
	} else if result != nil && result.Chunks != nil {
		result = attempt.observe(ctx, result)
	}
	return result, err
}

// A saved Codex http_to_websockets flag must not move an HTTP turn (including
// a full replay) off the transport that checks and counts each send.
func dispatchAuth(ctx context.Context, a *auth.Auth) *auth.Auth {
	if a.Provider == "codex" && !executor.DownstreamWebsocket(ctx) {
		if enabled, _ := a.BoolOption(auth.AttributeHTTPToWebsockets); enabled {
			a = a.Clone()
			if a.Attributes == nil {
				a.Attributes = make(map[string]string)
			}
			a.Attributes[auth.AttributeHTTPToWebsockets] = "false"
		}
	}
	return a
}

func (g *guarded) CountTokens(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (executor.Response, error) {
	attempt, err := g.engine.authorize(ctx, a, &r, &o)
	if err != nil {
		return executor.Response{}, err
	}
	result, err := g.ProviderExecutor.CountTokens(g.dispatchContext(ctx, a, attempt), a, r, o)
	return attempt.response(result, err)
}

// A nominal 2xx can contain a failed or incomplete JSON response. Inspect
// the translated envelope while v8 still owns the complete payload. Do not
// replay an accepted generation or forward an embedded provider error.
func (a *attempt) response(result executor.Response, err error) (executor.Response, error) {
	if err != nil {
		return result, a.executionError(err)
	}
	failed, incomplete := inspectResponseEnvelope(result.Payload)
	if failed {
		a.failed(nil)
		return executor.Response{}, &executor.RequestTerminatedError{HTTPStatus: http.StatusBadGateway}
	}
	if result.Incomplete || incomplete {
		a.failed(nil)
	}
	return result, nil
}

func inspectResponseEnvelope(payload []byte) (failed, incomplete bool) {
	var typeRaw, statusRaw, errRaw, incRaw []byte
	typeCnt, statusCnt, errCnt, incCnt := 0, 0, 0, 0
	nonASCII := false
	ok, fb, _ := jsonscan.WalkObject(payload, func(key []byte, valStart, valEnd int) {
		if nonASCII {
			return
		}
		for _, c := range key {
			if c >= 0x80 {
				nonASCII = true
				return
			}
		}
		switch len(key) {
		case 4:
			if eqASCIIFold(key, "type") {
				typeRaw = payload[valStart:valEnd]
				typeCnt++
			}
		case 5:
			if eqASCIIFold(key, "error") {
				errRaw = payload[valStart:valEnd]
				errCnt++
			}
		case 6:
			if eqASCIIFold(key, "status") {
				statusRaw = payload[valStart:valEnd]
				statusCnt++
			}
		case 18:
			if eqASCIIFold(key, "incomplete_details") {
				incRaw = payload[valStart:valEnd]
				incCnt++
			}
		}
	})
	if fb || nonASCII || typeCnt > 1 || statusCnt > 1 || errCnt > 1 || incCnt > 1 {
		return inspectResponseEnvelopeFallback(payload)
	}
	if !ok {
		return true, false
	}
	evType, validType := decodeOptionalJSONString(typeRaw)
	if !validType {
		return true, false
	}
	evStatus, validStatus := decodeOptionalJSONString(statusRaw)
	if !validStatus {
		return true, false
	}
	hasErr, validErr := isNonNullJSONObject(errRaw)
	if !validErr || hasErr || evType == "error" || evType == "response.failed" || evStatus == "failed" {
		return true, false
	}
	hasInc, validInc := isNonNullJSONObject(incRaw)
	if !validInc {
		return true, false
	}
	if hasInc || evType == "response.incomplete" || (evStatus != "" && evStatus != "completed") {
		return false, true
	}
	return false, false
}

func isNonNullJSONObject(raw []byte) (present, valid bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false, true
	}
	if raw[0] == '{' {
		return true, true
	}
	return false, false
}

func inspectResponseEnvelopeFallback(payload []byte) (failed, incomplete bool) {
	var envelope *struct {
		Type, Status string
		Error        *struct{}
		Incomplete   *struct{} `json:"incomplete_details"`
	}
	if json.Unmarshal(payload, &envelope) != nil || envelope == nil || envelope.Error != nil ||
		envelope.Type == "error" || envelope.Type == "response.failed" || envelope.Status == "failed" {
		return true, false
	}
	if envelope.Incomplete != nil || envelope.Type == "response.incomplete" ||
		(envelope.Status != "" && envelope.Status != "completed") {
		return false, true
	}
	return false, false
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
func (g *guarded) dispatchContext(ctx context.Context, a *auth.Auth, attempt *attempt) context.Context {
	turn := attempt.turn
	id, index, provider, epoch := a.ID, a.Index, a.Provider, a.RegistrationEpoch
	return httptransport.WithDecorator(ctx, func(next http.RoundTripper) http.RoundTripper {
		return dispatchTransport{next: next, attempt: attempt, connect: connectTimeout, allowed: func() bool {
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
	attempt *attempt
	connect time.Duration
	allowed func() bool
}

func (d dispatchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	permitted := d.allowed()
	var n int
	if permitted && inferenceRequest(r) {
		n = d.attempt.sendingHTTP(r.URL.Path)
		permitted = n != 0
	}
	if !permitted {
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		return d.next.RoundTrip(r.WithContext(ctx))
	}
	resp, err := connectWithin(d.connect, d.next, r)
	if n == 0 {
		return resp, err
	}
	d.attempt.receivedHTTP(n, resp)
	// Stop before the SDK's HTTP client follows a redirect. Its new
	// path may no longer identify the request as an inference attempt.
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, &executor.RequestTerminatedError{HTTPStatus: http.StatusBadGateway}
	}
	return resp, err
}

// connectWithin ends a request that has no connection yet when the limit
// passes. Once it is connected, only the caller's own limits apply.
func connectWithin(limit time.Duration, next http.RoundTripper, r *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(r.Context())
	var late atomic.Bool
	timer := time.AfterFunc(limit, func() { late.Store(true); cancel() })
	defer timer.Stop()
	resp, err := next.RoundTrip(r.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				timer.Stop()
			}
		},
		GotConn:      func(httptrace.GotConnInfo) { timer.Stop() },
		WroteHeaders: func() { timer.Stop() },
	})))
	if err != nil && late.Load() && r.Context().Err() == nil {
		err = &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	}
	return resp, err
}
