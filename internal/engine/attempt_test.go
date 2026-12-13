package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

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
			a.receivedHTTP(a.sendingHTTP(), &http.Response{StatusCode: 200})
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
