package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Session has one active turn at a time. A caller cannot forge a turn with
// request headers. HTTP creates a fresh session, sockets replace the turn.
type Session struct{ active atomic.Pointer[Turn] }

func (s *Session) Set(t *Turn) { s.active.Store(t) }

type Turn struct {
	Model, Provider, Tier, Pinned string
	Preserve                      bool
	Check                         func() bool
	mu                            sync.Mutex
	account, effective            string
	attempts, failovers           int
	routes                        []telemetry.RouteAttempt
	current                       *attempt
	awaiting                      time.Duration
}

// Route is what the pool needs to know to find an account for this turn.
func (t *Turn) Route() pool.Route {
	return pool.Route{Model: t.Model, Provider: t.Provider, Account: t.Pinned, Preserve: t.Preserve}
}

// AwaitsReading reports whether the turn was refused only because the usage of its accounts
// has to be read again, and how long that takes at least. Nothing was sent.
func (t *Turn) AwaitsReading() (retry time.Duration, waiting bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.awaiting, t.awaiting > 0 && t.attempts == 0
}

func currentTurn(ctx context.Context) *Turn {
	// The SDK creates new execution contexts and attaches the originating Gin
	// request. Resolve only the private typed value, never client metadata.
	if c, ok := ctx.Value("gin").(*gin.Context); ok && c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	a, _ := ctx.Value(contextKey{}).(access)
	if a.session == nil {
		return nil
	}
	return a.session.active.Load()
}

type denied struct{}

func (denied) Error() string         { return "dispatch no longer permitted" }
func (denied) StatusCode() int       { return http.StatusForbidden }
func (denied) IsRequestScoped() bool { return true }

func (e *Engine) eligible(t *Turn, a *auth.Auth) (int, bool, bool) {
	if t == nil || t.Model == "" || t.Check == nil || !t.Check() {
		return 0, false, false
	}
	return e.eligibleChecked(t, a, time.Now())
}

func (e *Engine) eligibleChecked(t *Turn, a *auth.Auth, now time.Time) (int, bool, bool) {
	if a == nil || a.ID == "" || a.Disabled || a.Status == auth.StatusDisabled ||
		(t.Provider != "" && t.Provider != a.Provider) || (t.Pinned != "" && t.Pinned != a.ID) {
		return 0, false, false
	}
	var rank int
	var plan string
	// Config keys exist only in the loopback fixtures. File credentials always
	// require a successful controller decision, including after token refresh.
	if a.AuthSourceKind() != auth.AuthSourceConfig {
		name := a.FileName
		if name == "" {
			name = a.ID
		}
		var ok bool
		accounts := e.accounts.Load()
		if a.Provider == "claude" && strings.HasPrefix(t.Model, "claude-") {
			if !cliproxy.GlobalModelRegistry().ClientSupportsModel(a.ID, t.Model) {
				return 0, false, false
			}
			rank, plan, ok = accounts.DispatchRegisteredClaude(name, a.Index, t.Model, t.Preserve, now)
		} else {
			rank, plan, ok = accounts.Dispatch(name, a.Index, a.Provider, t.Model, t.Preserve, now)
		}
		if !ok {
			return 0, false, false
		}
	} else if !e.allowFixtureKeys || t.Preserve {
		return 0, false, false
	}
	fast := a.Provider == "codex" && (t.Model == "gpt-6-astra" || t.Model == "gpt-6.1-sol") &&
		(strings.EqualFold(plan, "promax") || a.AuthKind() == auth.AuthKindAPIKey)
	return rank, fast, true
}

func (*Engine) SchedulerWantsAcrossPriorities() bool { return true }
func (e *Engine) PickAuth(ctx context.Context, r pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
	t := currentTurn(ctx)
	if t == nil || t.Model == "" || t.Check == nil || !t.Check() {
		return pluginapi.SchedulerPickResponse{Handled: true, Reject: true, RejectHTTPStatus: 403, RejectCode: "policy_denied", RejectReason: "No eligible account for this request"}, true, nil
	}
	now := time.Now()
	best := ""
	var priority int
	var preferred bool
	for _, c := range r.Candidates {
		if (t.Provider != "" && t.Provider != c.Provider) || (t.Pinned != "" && t.Pinned != c.ID) {
			continue
		}
		a, ok := e.manager.GetByID(c.ID)
		if !ok || a.Provider != c.Provider {
			continue
		}
		rank, fast, ok := e.eligibleChecked(t, a, now)
		if !ok {
			continue
		}
		if a.AuthSourceKind() == auth.AuthSourceConfig {
			rank = c.Priority
		}
		// Never promote a credit-only account over included allowance.
		fast = fast && rank >= 0 && t.Tier == "ultrafast"
		if best == "" || fast && !preferred || fast == preferred && (rank > priority || rank == priority && c.ID < best) {
			best, priority, preferred = c.ID, rank, fast
		}
	}
	if best == "" {
		// A window can end between admission and this moment.
		if retry, waiting := e.accounts.Load().AwaitsReading(t.Route(), now); waiting {
			t.mu.Lock()
			t.awaiting = retry
			t.mu.Unlock()
			return pluginapi.SchedulerPickResponse{Handled: true, Reject: true, RejectHTTPStatus: http.StatusServiceUnavailable, RejectCode: "usage_check_pending",
				RejectReason: "Waiting for a usage check", RejectRetryAfterSeconds: int((retry + time.Second - 1) / time.Second)}, true, nil
		}
		return pluginapi.SchedulerPickResponse{Handled: true, Reject: true, RejectHTTPStatus: 403, RejectCode: "policy_denied", RejectReason: "No eligible account for this request"}, true, nil
	}
	return pluginapi.SchedulerPickResponse{Handled: true, AuthID: best}, true, nil
}

// another reports whether an account other than the one that failed could take
// this turn now, by the same rules that PickAuth applies to a new request.
func (e *Engine) another(t *Turn, failed string) bool {
	free := &Turn{Model: t.Model, Provider: t.Provider, Preserve: t.Preserve, Check: t.Check}
	now := time.Now()
	for _, a := range e.manager.List() {
		if a.ID != failed && auth.IsAuthAvailableForModel(a, t.Model, now) && e.takes(free, a) {
			return true
		}
	}
	return false
}

func (e *Engine) takes(free *Turn, a *auth.Auth) bool {
	if !cliproxy.GlobalModelRegistry().ClientSupportsModel(a.ID, free.Model) {
		return false
	}
	_, _, ok := e.eligible(free, a)
	return ok
}

// MustMove reports whether the account that a conversation is tied to cannot take the next
// turn now, while another one can. The gateway asks before it reserves or sends anything.
func (e *Engine) MustMove(t *Turn) bool {
	if t.Pinned == "" {
		return false
	}
	free := &Turn{Model: t.Model, Provider: t.Provider, Preserve: t.Preserve, Check: func() bool { return true }}
	if a, ok := e.manager.GetByID(t.Pinned); ok {
		now := time.Now()
		// A token that ran out is renewed with the turn, and is no reason to move.
		until, expires := a.AccessTokenExpirationTime()
		if (auth.IsAuthAvailableForModel(a, t.Model, now) || expires && !until.After(now)) && e.takes(free, a) {
			return false
		}
	}
	return e.another(free, t.Pinned)
}

// Tier normalizes exactly the billing options accepted at the gateway.
func Tier(tier string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "fast", "priority":
		return "priority", nil
	case "", "auto", "default", "flex", "scale", "ultrafast", "standard_only":
		return strings.ToLower(strings.TrimSpace(tier)), nil
	}
	return "", errors.New("unsupported service tier")
}

// Verify both copies on every execution, including SDK refresh retries.
// Translators can omit the default tier. They must never introduce priority.
func matchesBilling(body []byte, admitted string) bool {
	if len(body) == 0 {
		return true
	}
	var tierRaw, speedRaw []byte
	tierCount, speedCount := 0, 0
	nonASCII := false
	ok, fb, _ := jsonscan.WalkObject(body, func(key []byte, valStart, valEnd int) {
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
		case 12:
			if eqASCIIFold(key, "service_tier") {
				tierRaw = body[valStart:valEnd]
				tierCount++
			}
		case 5:
			if eqASCIIFold(key, "speed") {
				speedRaw = body[valStart:valEnd]
				speedCount++
			}
		}
	})
	if fb || nonASCII || tierCount > 1 || speedCount > 1 {
		return matchesBillingFallback(body, admitted)
	}
	if !ok {
		// Top-level "null" is valid for encoding/json.Unmarshal into a struct.
		if bytes.Equal(trimJSONSpace(body), []byte("null")) {
			return matchesBillingValues("", "", admitted)
		}
		return false
	}
	rawTier, validTier := decodeOptionalJSONString(tierRaw)
	if !validTier {
		return false
	}
	rawSpeed, validSpeed := decodeOptionalJSONString(speedRaw)
	if !validSpeed {
		return false
	}
	return matchesBillingValues(rawTier, rawSpeed, admitted)
}

func matchesBillingFallback(body []byte, admitted string) bool {
	var fields struct {
		Tier  string `json:"service_tier"`
		Speed string `json:"speed"`
	}
	if json.Unmarshal(body, &fields) != nil {
		return false
	}
	return matchesBillingValues(fields.Tier, fields.Speed, admitted)
}

func matchesBillingValues(rawTier, rawSpeed, admitted string) bool {
	tier, err := Tier(rawTier)
	if err != nil {
		return false
	}
	if rawSpeed == "fast" {
		if tier != "" && tier != "priority" {
			return false
		}
		tier = "priority"
	}
	return tier == admitted || tier == "" && (admitted == "default" || admitted == "auto")
}

func eqASCIIFold(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func decodeOptionalJSONString(raw []byte) (string, bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", true
	}
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	return string(inner), true
}

func trimJSONSpace(b []byte) []byte {
	i := 0
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	j := len(b)
	for j > i && (b[j-1] == ' ' || b[j-1] == '\t' || b[j-1] == '\n' || b[j-1] == '\r') {
		j--
	}
	return b[i:j]
}

func sameByteSlice(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

func rewriteTier(body []byte, tier string) ([]byte, error) {
	if len(body) == 0 {
		return body, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return nil, denied{}
	}
	obj["service_tier"], _ = json.Marshal(tier)
	return json.Marshal(obj)
}

func (e *Engine) authorize(ctx context.Context, a *auth.Auth, r *executor.Request, o *executor.Options) (*attempt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t := currentTurn(ctx)
	_, fast, ok := e.eligible(t, a)
	if !ok || r.Model != t.Model {
		return nil, denied{}
	}
	if id, _ := o.Metadata[executor.SelectedAuthMetadataKey].(string); id != a.ID {
		return nil, denied{}
	}
	latest, exists := e.manager.GetByID(a.ID)
	if !exists || latest.Disabled || latest.Status == auth.StatusDisabled || latest.Provider != a.Provider || latest.Index != a.Index ||
		latest.CredentialVersion != a.CredentialVersion || latest.RegistrationEpoch != a.RegistrationEpoch {
		return nil, denied{}
	}
	tier := t.Tier
	if !matchesBilling(r.Payload, tier) || (!sameByteSlice(r.Payload, o.OriginalRequest) && !matchesBilling(o.OriginalRequest, tier)) {
		return nil, denied{}
	}
	if a.Provider == "codex" && (tier == "flex" || tier == "scale" || tier == "standard_only") {
		return nil, denied{}
	}
	if tier == "ultrafast" && a.Provider != "codex" {
		return nil, denied{}
	}
	if tier == "ultrafast" && !fast {
		tier = "priority"
	}
	var err error
	if tier != t.Tier {
		r.Payload, err = rewriteTier(r.Payload, tier)
		if err != nil {
			return nil, err
		}
		o.OriginalRequest, err = rewriteTier(o.OriginalRequest, tier)
		if err != nil {
			return nil, err
		}
	}
	o.Headers = o.Headers.Clone()
	o.Headers.Del("X-Codex-Routing-Hint")
	transport := "http"
	if executor.DownstreamWebsocket(ctx) && a.Provider == "codex" {
		transport = "websocket"
	}
	next := t.begin(a.ID, tier, transport)
	if next == nil {
		return nil, &executor.RequestTerminatedError{HTTPStatus: http.StatusBadGateway}
	}
	next.engine = e
	next.servedBy(a.Index)
	return next, nil
}
