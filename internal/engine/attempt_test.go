package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestBoundedAttemptsKeepFinalOutcome(t *testing.T) {
	var turn Turn
	const tries = telemetry.MaxRouteAttempts + 5
	input := int64(9)
	for i := range tries {
		a := turn.begin(fmt.Sprintf("private-account-%d", i/2), "priority", "http")
		if i != tries-1 {
			a.failed(fmt.Errorf("private-message: %w", &auth.Error{HTTPStatus: 429}))
		}
	}
	r := telemetry.RequestRecord{Upstream: "pool", Status: "success", Reason: "none", InputTokens: &input}
	turn.Finish(&r)
	if r.Attempts != tries || r.Failovers != (tries-1)/2 || len(r.RouteAttempts) != telemetry.MaxRouteAttempts {
		t.Fatalf("wrong counters: %+v", r)
	}
	for _, a := range r.RouteAttempts[:len(r.RouteAttempts)-1] {
		if a.Status != "failed" || a.HTTPStatus != 429 || a.Reason != "rate-limit" || a.InputTokens != nil {
			t.Fatalf("wrong failed attempt: %+v", a)
		}
	}
	last := r.RouteAttempts[len(r.RouteAttempts)-1]
	if last.Status != "success" || last.InputTokens == nil || *last.InputTokens != 9 {
		t.Fatalf("wrong final attempt: %+v", last)
	}
	if b, err := json.Marshal(r); err != nil || bytes.Contains(b, []byte("private")) {
		t.Fatal("private metadata reached telemetry")
	}
}

func TestAttemptsNameTheirLoginByIndexOnly(t *testing.T) {
	var turn Turn
	first := turn.begin("private-first@example.test.json", "", "http")
	first.servedBy("a1a1")
	first.receivedHTTP(first.sendingHTTP("/v1/responses"), &http.Response{StatusCode: 429})
	// The executor retries inside the same login, then the SDK moves to another one.
	first.receivedHTTP(first.sendingHTTP("/v1/responses"), &http.Response{StatusCode: 429})
	second := turn.begin("private-second@example.test.json", "", "http")
	second.servedBy("b2b2")
	first.servedBy("late") // A discarded attempt must not relabel its replacement.
	r := telemetry.RequestRecord{Upstream: "pool", Status: "success", Reason: "none"}
	turn.Finish(&r)
	var got []string
	for _, a := range r.RouteAttempts {
		got = append(got, a.Account)
	}
	if fmt.Sprint(got) != "[a1a1 a1a1 b2b2]" || r.Account != "b2b2" {
		t.Fatalf("attempts by %v, request by %q", got, r.Account)
	}
	if b := telemetry.AppendRequestRecordJSON(nil, &r); bytes.Contains(b, []byte("private")) || !bytes.Contains(b, []byte(`"account":"b2b2"`)) {
		t.Fatalf("unexpected record: %s", b)
	}
	var refused Turn
	r = telemetry.RequestRecord{HTTPStatus: http.StatusForbidden}
	if refused.Finish(&r); r.Account != "" {
		t.Fatal("a refused request names a login")
	}
}

func TestStreamAttemptOutcome(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chunk executor.StreamChunk
		want  int
	}{
		{"bootstrap", executor.StreamChunk{Err: &auth.Error{HTTPStatus: 401, Message: "private-message"}}, 401},
		{"incomplete", executor.StreamChunk{Incomplete: true, Payload: []byte("private-output")}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var turn Turn
			a := turn.begin("private-account", "", "http")
			a.receivedHTTP(a.sendingHTTP("/v1internal:generateContent"), &http.Response{StatusCode: tc.want})
			ch := make(chan executor.StreamChunk, 1)
			ch <- tc.chunk
			close(ch)
			stream := a.observe(t.Context(), &executor.StreamResult{Chunks: ch})
			if c, ok := <-stream.Chunks; !ok || c.Err != tc.chunk.Err || c.Incomplete != tc.chunk.Incomplete || !bytes.Equal(c.Payload, tc.chunk.Payload) {
				t.Fatal("changed provider chunk")
			}
			r := telemetry.RequestRecord{Status: "success", Reason: "none"}
			turn.Finish(&r)
			if r.Status != "failed" || len(r.RouteAttempts) != 1 || r.RouteAttempts[0].Status != "failed" || r.RouteAttempts[0].HTTPStatus != tc.want {
				t.Fatalf("unexpected outcome: %+v", r)
			}
		})
	}
}

func TestAmbiguousGenerationCannotRetry(t *testing.T) {
	for _, status := range []int{0, 200, 408, 500, 502, 504} {
		var turn Turn
		a := turn.begin("a", "", "http")
		n := a.sendingHTTP("/v1internal:generateContent")
		if status != 0 {
			a.receivedHTTP(n, &http.Response{StatusCode: status})
		}
		if retry := a.sendingHTTP("/v1internal:generateContent"); retry != 0 {
			t.Fatalf("replayed HTTP %d", status)
		}
		if next := turn.begin("b", "", "http"); next != nil || turn.attempts != 1 || turn.failovers != 0 {
			t.Fatalf("authorized a new executor after HTTP %d", status)
		}
		if _, ok := a.executionError(fmt.Errorf("private transport error")).(*executor.RequestTerminatedError); !ok {
			t.Fatalf("did not stop after HTTP %d", status)
		}
	}
}

func TestAttemptRetryAfterIsolation(t *testing.T) {
	var turn Turn
	a := turn.begin("a", "", "http")
	a.receivedHTTP(a.sendingHTTP("/v1internal:generateContent"), &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"54"}}})
	if delay, ok := turn.RetryAfter(429); !ok || delay <= 53*time.Second || delay > 54*time.Second {
		t.Fatalf("unexpected delay %s", delay)
	}
	if _, ok := turn.RetryAfter(503); ok {
		t.Fatal("applied rate limit to unrelated failure")
	}
	turn.begin("b", "", "http")
	if _, ok := turn.RetryAfter(429); ok {
		t.Fatal("carried previous account's delay to replacement")
	}
}

func TestAcceptedStreamAndTokenCounting(t *testing.T) {
	var turn Turn
	a := turn.begin("a", "", "http")
	a.receivedHTTP(a.sendingHTTP("/v1internal:streamGenerateContent"), &http.Response{StatusCode: 200})
	ch := make(chan executor.StreamChunk, 1)
	ch <- executor.StreamChunk{Err: &auth.Error{HTTPStatus: 429}}
	close(ch)
	stream := a.observe(t.Context(), &executor.StreamResult{Chunks: ch})
	if _, ok := (<-stream.Chunks).Err.(*executor.RequestTerminatedError); !ok {
		t.Fatal("allowed a bootstrap error after HTTP 200 to replay a generation")
	}

	for _, path := range []string{"/v1/messages/count_tokens", "/v1internal:countTokens"} {
		var count Turn
		a := count.begin("a", "", "http")
		a.receivedHTTP(a.sendingHTTP(path), &http.Response{StatusCode: 502})
		if count.begin("b", "", "http") == nil {
			t.Fatalf("blocked token counting for %s", path)
		}
	}
}
