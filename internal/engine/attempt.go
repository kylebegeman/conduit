package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// An executor can retry internally and a stream may outlive its dispatch.
// All observations are guarded by the turn lock. Late events from a discarded
// stream must never be attributed to its replacement.
type attempt struct {
	turn     *Turn
	start    time.Time
	sentHTTP bool
}

func (t *Turn) begin(account, tier, transport string) *attempt {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.account != "" && account != t.account {
		t.failovers++
	}
	t.account, t.effective = account, tier
	a := &attempt{turn: t}
	a.nextLocked(transport)
	return a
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
	t.routes = append(t.routes, telemetry.RouteAttempt{Transport: transport})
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

func (a *attempt) sendingHTTP() int {
	t := a.turn
	t.mu.Lock()
	defer t.mu.Unlock()
	if a != t.current {
		return 0
	}
	if a.sentHTTP {
		a.nextLocked("http")
	}
	a.sentHTTP = true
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
	if status := resp.StatusCode; status >= 400 && status <= 599 {
		a.failLocked(status)
	} else if status >= 200 && status < 300 {
		t.routes[len(t.routes)-1].HTTPStatus = status
	}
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
	}
}

// A nil ExecuteStream error only means that a channel was opened. Capture
// bootstrap errors before v8 decides to retry, and honor Incomplete even when
// the provider translator emits a normal-looking terminal frame.
func (a *attempt) observe(ctx context.Context, stream *executor.StreamResult) *executor.StreamResult {
	bufCap := min(max(cap(stream.Chunks), 16), 64)
	out := make(chan executor.StreamChunk, bufCap)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-stream.Chunks:
				if !ok {
					return
				}
				if chunk.Err != nil || chunk.Incomplete {
					a.failed(chunk.Err)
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
// Neither that identity nor any SDK errors enter the telemetry snapshot.
func (t *Turn) Finish(rec *telemetry.RequestRecord) (account, tier string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec.Attempts, rec.Failovers = t.attempts, t.failovers
	rec.RouteAttempts, t.routes = t.routes, nil
	if rec.Attempts == 0 && rec.HTTPStatus == http.StatusForbidden {
		rec.Status, rec.Reason = "refused", "policy"
	}
	for i := range rec.RouteAttempts {
		rec.RouteAttempts[i].Upstream = rec.Upstream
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
