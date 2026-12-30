package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestContinuationRefusalRequiresUnambiguousEvidence(t *testing.T) {
	const detail = `"error":{"type":"invalid_request_error","code":"previous_response_not_found","message":"private","param":"previous_response_id"}`
	for _, frame := range []string{
		`{"type":"error","status":409,` + detail + `}`,
		`{"type":"response.error","sequence_number":52,"status":400,` + detail + `}`,
		`{"type":"response.failed","response":{"status":"failed",` + detail + `}}`,
	} {
		got, safe := sanitizeEvent([]byte(frame), "responses", "")
		if got.code != missingPrevious || !confirmedMissingPrevious([]byte(frame)) || bytes.Contains(safe, []byte("private")) || bytes.Contains(safe, []byte(missingPrevious)) {
			t.Fatalf("missing parent should be diagnostic only outside the socket guard: %+v, %s", got, safe)
		}
	}
	for _, frame := range []string{
		`{"type":"error","status":400,"error":{"message":"previous_response_not_found"}}`,
		`{"type":"error","status":400,"error":{"code":"invalid_value","code":"previous_response_not_found"}}`,
		`{"type":"error","status":400,"status":409,` + detail + `}`,
		`{"type":"error","status":502,` + detail + `}`,
		`{"type":"error","status":409,"usage":{"input_tokens":0},` + detail + `}`,
		`{"type":"error","status":409,"output":[{}],` + detail + `}`,
		`{"type":"response.failed","response":{"status":"failed","id":"private",` + detail + `}}`,
		`{"type":"response.created",` + detail + `}`,
		`{"type":"error",` + detail + `,` + detail + `}`,
	} {
		if confirmedMissingPrevious([]byte(frame)) {
			t.Fatalf("unsafe retry for %s", frame)
		}
	}
}

func TestGenericRefusalDiagnostics(t *testing.T) {
	for _, tc := range []struct{ raw, field, source string }{
		{`{"type":"error","status":400,"error":{"param":"input[47].private","code":"private-response"}}`, "input", "other"},
		{`{"type":"response.error","status":400,"error":{"param":"response_id","code":"private-response"}}`, "response_id", "other"},
		{`{"type":"response.error","status":400,"error":{"param":"tools.private","code":"invalid_request_error"}}`, "tools", "generic"},
		{`{"type":"response.failed","response":{"error":{"type":"invalid_request_error","param":"previous_response_id"}}}`, "previous_response_id", "absent"},
		{`{"type":"error","status":400,"param":"service_tier"}`, "service_tier", "absent"},
		{`{"type":"error","status":400,"error":{"param":null,"code":null,"message":"private"}}`, "absent", "absent"},
		{`{"type":"error","status":400,"error":{"param":"private","code":"private"}}`, "other", "other"},
	} {
		result, event := sanitizeEvent([]byte(tc.raw), "responses", "")
		if result.field != tc.field || result.codeSource != tc.source || result.code != "invalid_request_error" ||
			bytes.Contains(event, []byte("private")) || bytes.Contains(event, []byte("previous_response")) || confirmedMissingPrevious([]byte(tc.raw)) {
			t.Fatalf("unexpected generic diagnostics: %+v, %s", result, event)
		}
	}
}

func TestResponsesSocketExpiryIsNotAResubmissionOrModelCooldown(t *testing.T) {
	for _, frame := range []string{
		`{"type":"error","status":400,"error":{"code":"websocket_connection_limit_reached","message":"private"}}`,
		`{"type":"error","status":429,"headers":{"Retry-After":"90"},"error":{"code":"websocket_connection_limit_reached"}}`,
		`{"type":"error","status":429,"error":{"type":"websocket_connection_limit_reached"}}`,
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"websocket_connection_limit_reached"}}}`,
	} {
		result, safe := sanitizeEvent([]byte(frame), "responses", "")
		if result.status != 400 || result.code != "upstream_websocket_expired" || result.retry != 0 ||
			!bytes.Contains(safe, []byte("Check for completed work")) || bytes.Contains(safe, []byte("private")) ||
			bytes.Contains(safe, []byte("websocket_connection_limit_reached")) || bytes.Contains(safe, []byte("Retry-After")) ||
			confirmedMissingPrevious([]byte(frame)) {
			t.Fatalf("unsafe connection expiry: %+v %s", result, safe)
		}
	}
	for _, frame := range []string{
		`{"type":"error","status":429,"error":{"message":"websocket_connection_limit_reached"}}`,
		`{"type":"error","status":429,"error":{"code":"rate_limit_exceeded","type":"websocket_connection_limit_reached"}}`,
		`{"type":"error","status":429,"error":{"code":"rate_limit_exceeded","code":"websocket_connection_limit_reached"}}`,
	} {
		if result, _ := sanitizeEvent([]byte(frame), "responses", ""); result.status != 429 || result.code != "rate_limit_exceeded" {
			t.Fatalf("lost genuine or ambiguous limit: %+v", result)
		}
	}
}

func TestResponsesClassificationsAreBounded(t *testing.T) {
	for _, code := range []string{"invalid_encrypted_content", "invalid_tool_output", "invalid_value", "context_length_exceeded"} {
		raw := `{"error":{"type":"invalid_request_error","message":"private","param":"private","code":"` + code + `"}}`
		got := httpFailureCode(400, "responses", strings.NewReader(raw))
		w := httptest.NewRecorder()
		writeHTTPFailure(w, 400, nil, "responses", got, "")
		result, event := sanitizeEvent([]byte(`{"type":"response.error","status":400,"sequence_number":52,`+raw[1:]), "responses", "")
		if got != code || result.code != code || result.status != 400 || !bytes.Contains(event, []byte(`"sequence_number":52`)) {
			t.Fatal(code, got, result)
		}
		for _, payload := range [][]byte{w.Body.Bytes(), event} {
			if !bytes.Contains(payload, []byte(code)) || bytes.Contains(payload, []byte("private")) {
				t.Fatalf("unsafe classification %s", payload)
			}
		}
	}
	for _, raw := range []string{
		`{"error":{"code":"private","message":"invalid_tool_output"}}`,
		`{"error":{"code":"private","code":"invalid_value"}}`,
		`{"error":{"code":"invalid_value","message":"` + strings.Repeat("x", 64<<10) + `"}}`,
	} {
		if got := httpFailureCode(400, "responses", strings.NewReader(raw)); got != "invalid_request_error" {
			t.Fatal(got)
		}
	}
	lost := []byte(`{"type":"error","status":502,"headers":{"Retry-After":"10"},"error":{"code":"upstream_websocket_lost","message":"private"}}`)
	result, safe := sanitizeEvent(lost, "responses", "")
	if result.retry != 0 || result.code != "upstream_websocket_lost" || !bytes.Contains(safe, []byte("outcome is unknown")) || bytes.Contains(safe, []byte("Retry-After")) {
		t.Fatalf("ambiguous outcome: %s", safe)
	}
}

func TestOutputLimitAndClientCancellationAreDistinct(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs bytes.Buffer
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls++
		if calls == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"text":"private"}],"usage":{"input_tokens":51,"output_tokens":1200}}`)
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	defer upstream.Close()
	srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: upstream.URL}, upstream.Client(), slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.telemetry = telemetry.NewStore(t.TempDir())
	send := func(ctx context.Context) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, "POST", "http://localhost/v1/responses", strings.NewReader(`{"model":"test","input":"private"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w
	}
	if w := send(t.Context()); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := send(ctx); w.Body.Len() != 0 {
		t.Fatal("wrote an error to a disconnected client")
	}
	upstream.Close()
	rows := srv.telemetry.Records()
	if len(rows) != 2 || calls != 2 {
		t.Fatalf("records=%d calls=%d", len(rows), calls)
	}
	a, b := rows[0], rows[1]
	if a.Status != "aborted" || a.ErrorCode != "client_disconnected" || a.HTTPStatus != 0 {
		t.Fatalf("wrong cancellation: %+v", a)
	}
	if b.Status != "failed" || b.HTTPStatus != 200 || b.ErrorCode != "max_output_tokens" || b.OutputTokens == nil || *b.OutputTokens != 1200 || b.RouteAttempts[0].ErrorCode != b.ErrorCode {
		t.Fatalf("wrong truncation: %+v", b)
	}
	serialized, _ := json.Marshal(rows)
	if bytes.Contains(serialized, []byte("private")) || strings.Contains(logs.String(), "private") || strings.Contains(logs.String(), `"status":502`) || !strings.Contains(logs.String(), `"code":"max_output_tokens"`) || !strings.Contains(logs.String(), `"code":"client_disconnected"`) {
		t.Fatal("incorrect or unsafe diagnostics")
	}
}
