package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/retryafter"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// An executor can retry internally and a stream may outlive its dispatch.
// All observations are guarded by the turn lock. Late events from a discarded
// stream must never be attributed to its replacement.
type attempt struct {
	turn       *Turn
	engine     *Engine
	index      string // the SDK's hashed login index, safe to record
	start      time.Time
	sentHTTP   bool
	countOnly  bool
	httpStatus int
	retryAt    time.Time
	answering  bool // the provider has started a response
	limited    bool // it refused with a 429 instead of starting one
}

func (t *Turn) begin(account, tier, transport string) *attempt {
	t.mu.Lock()
	defer t.mu.Unlock()
	// A stream can close before producing its first chunk without an
	// executor error. Protect the next SDK selection under the same lock.
	if t.current != nil && t.current.ambiguousLocked() {
		return nil
	}
	if t.account != "" && account != t.account {
		t.failovers++
	}
	t.account, t.effective = account, tier
	a := &attempt{turn: t}
	a.nextLocked(transport)
	return a
}

// servedBy names the login behind this attempt by its hashed index. The account ID stays
// in memory: it can be a file name that contains an email address.
func (a *attempt) servedBy(index string) {
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	a.index = index
	if a == t.current {
		t.routes[len(t.routes)-1].Account = index
	}
}

func (a *attempt) nextLocked(transport string) {
	t := a.turn
	if prev := t.current; prev != nil {
		prev.failLocked(0)
	}
	// Retain the first attempts and always leave room for the final one.
	if len(t.routes) == telemetry.MaxRouteAttempts {
		t.routes = t.routes[:telemetry.MaxRouteAttempts-1]
	}
	t.routes = append(t.routes, telemetry.RouteAttempt{Transport: transport, Account: a.index})
	t.attempts++
	t.current = a
	a.start = time.Now()
}

// Ignore token exchanges, catalog fetches and other helper requests made
// under the same decorator. Never keep the request URL, headers or body.
func inferenceRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	for _, suffix := range []string{"/responses", "/chat/completions", "/messages", "/messages/count_tokens", ":generateContent", ":streamGenerateContent", ":countTokens"} {
		if strings.HasSuffix(r.URL.Path, suffix) {
			return true
		}
	}
	return false
}

func (a *attempt) sendingHTTP(path string) int {
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if a != t.current {
		return 0
	}
	if a.sentHTTP {
		if a.ambiguousLocked() {
			return 0
		}
		a.nextLocked("http")
	}
	a.httpStatus, a.retryAt = 0, time.Time{}
	a.sentHTTP = true
	a.countOnly = strings.HasSuffix(path, "/messages/count_tokens") || strings.HasSuffix(path, ":countTokens")
	t.routes[len(t.routes)-1].Transport = "http"
	return t.attempts
}

func (a *attempt) receivedHTTP(n int, resp *http.Response) {
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if a != t.current || n != t.attempts || resp == nil {
		return
	}
	a.httpStatus = resp.StatusCode
	if status := resp.StatusCode; status >= 400 && status <= 599 {
		now := time.Now()
		if delay, ok := retryafter.Header(resp.Header, now, retryafter.MaxInferenceDelay); ok {
			a.retryAt = now.Add(delay)
		}
		a.failLocked(status)
	} else if status >= 200 && status < 300 {
		t.routes[len(t.routes)-1].HTTPStatus = status
	}
}

// RetryAfter returns a normalized hint only for the current failed
// inference. Never carry a previous account's hint through a failover.
func (t *Turn) RetryAfter(status int) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	a := t.current
	if a == nil || a.httpStatus != status || a.retryAt.IsZero() {
		return 0, false
	}
	return max(0, time.Until(a.retryAt)), true
}

// An HTTP generation that was accepted, lost in transit, or failed at a
// gateway may already have incurred a charge. Explicit overload and quota
// refusals still permit the SDK to select another authorized account.
func (a *attempt) ambiguousLocked() bool {
	status := a.httpStatus
	return a.sentHTTP && !a.countOnly && (status < 400 || status == 408 || status >= 500 && status != 503 && status != 529)
}

func (a *attempt) executionError(err error) error {
	a.failed(err)
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if a == t.current && a.ambiguousLocked() {
		status := a.httpStatus
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		return &executor.RequestTerminatedError{HTTPStatus: status}
	}
	return err
}

func (a *attempt) failLocked(code int) {
	t := a.turn
	r := &t.routes[len(t.routes)-1]
	if r.Status == "failed" {
		return
	}
	if code >= 400 && code <= 599 {
		r.HTTPStatus = code
	}
	r.Status, r.Reason = "failed", telemetry.FailureReason(code)
	r.LatencyMs = time.Since(a.start).Milliseconds()
}

func (a *attempt) failed(err error) {
	var status executor.StatusError
	var code int
	if errors.As(err, &status) {
		code = status.StatusCode()
	}
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if a == t.current {
		a.failLocked(code)
		// An expired socket can also report a 429. It says nothing about the turn.
		a.limited = code == http.StatusTooManyRequests && !a.answering && !a.ambiguousLocked() &&
			!strings.Contains(err.Error(), "websocket_connection_limit_reached")
	}
}

func (a *attempt) answered() {
	a.turn.mu.Lock()
	a.answering = true
	a.turn.mu.Unlock()
}

// Limited reports whether the provider refused this turn outright with a 429,
// so that nothing can have run, and whether another account could take it now.
func (t *Turn) Limited() (limited, another bool) {
	t.mu.Lock()
	a, account := t.current, t.account
	limited = a != nil && a.limited && t.attempts == 1
	t.mu.Unlock()
	return limited, limited && a.engine.another(t, account)
}

// Codex can send these before it accepts or refuses a request.
func preamble(event []byte) bool {
	var e struct{ Type string }
	if len(event) > 64<<10 || json.Unmarshal(event, &e) != nil {
		return false
	}
	switch e.Type {
	case "codex.rate_limits", "codex.response.metadata", "response.metadata", "keepalive":
		return true
	}
	return false
}

// A nil ExecuteStream error only means that a channel was opened. Capture
// bootstrap errors before v8 decides to retry, and honor Incomplete even when
// the provider translator emits a normal-looking terminal frame.
func (a *attempt) observe(ctx context.Context, stream *executor.StreamResult) *executor.StreamResult {
	bufCap := min(max(cap(stream.Chunks), 16), 64)
	out := make(chan executor.StreamChunk, bufCap)
	go func() {
		defer close(out)
		answering := false
		for {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-stream.Chunks:
				if !ok {
					return
				}
				if chunk.Err == nil && !answering && !preamble(chunk.Payload) {
					answering = true
					a.answered()
				}
				if chunk.Err != nil {
					chunk.Err = a.executionError(chunk.Err)
				} else if chunk.Incomplete {
					a.failed(nil)
				}
				select {
				case out <- chunk:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return &executor.StreamResult{Headers: stream.Headers, Chunks: out}
}

// Finish joins the gateway's delivery outcome and usage to the last attempt.
// Only the caller retaining socket continuity needs the selected account.
// Neither that identity nor any SDK errors enter the telemetry snapshot, which
// keeps the login's hashed index instead.
func (t *Turn) Finish(rec *telemetry.RequestRecord) (account, tier string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec.Attempts, rec.Failovers = t.attempts, t.failovers
	rec.RouteAttempts, t.routes = t.routes, nil
	if rec.Attempts == 0 && rec.HTTPStatus == http.StatusForbidden {
		rec.Status, rec.Reason = "refused", "policy"
	} else if rec.Attempts == 0 && rec.HTTPStatus == http.StatusServiceUnavailable && t.awaiting > 0 {
		rec.Status, rec.Reason = "refused", "maintenance"
	}
	for i := range rec.RouteAttempts {
		rec.RouteAttempts[i].Upstream = rec.Upstream
	}
	if n := len(rec.RouteAttempts); n > 0 {
		rec.Account = rec.RouteAttempts[n-1].Account
	}
	if a := t.current; a != nil {
		last := &rec.RouteAttempts[len(rec.RouteAttempts)-1]
		// Native sockets report errors in-band, sometimes without an SDK
		// StatusError. Preserve actual HTTP handshakes when one was observed.
		if last.Transport == "websocket" && last.HTTPStatus == 0 && rec.HTTPStatus >= 400 {
			last.HTTPStatus = rec.HTTPStatus
			last.Reason = telemetry.FailureReason(rec.HTTPStatus)
		}
		last.ErrorCode = rec.ErrorCode
		if last.Status == "failed" {
			if rec.Status == "success" {
				rec.Status, rec.Reason = "failed", last.Reason
			}
		} else {
			last.Status, last.Reason = "failed", rec.Reason
			if rec.Status == "success" {
				last.Status = "success"
			}
			last.LatencyMs = time.Since(a.start).Milliseconds()
		}
		last.InputTokens, last.OutputTokens = rec.InputTokens, rec.OutputTokens
		last.CacheReadTokens, last.CacheWriteTokens = rec.CacheReadTokens, rec.CacheWriteTokens
		t.current = nil
	}
	return t.account, t.effective
}
