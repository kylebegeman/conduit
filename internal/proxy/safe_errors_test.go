package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestSafeHTTPError(t *testing.T) {
	for _, tt := range []struct {
		route  string
		status int
		kind   string
	}{
		{"chat", 400, "invalid_request_error"},
		{"responses", 401, "authentication_error"},
		{"messages", 402, "billing_error"},
		{"messages_count", 403, "permission_error"},
		{"responses", 404, "not_found_error"},
		{"messages", 413, "request_too_large"},
		{"responses", 429, "rate_limit_error"},
		{"messages", 500, "api_error"},
		{"responses", 502, "server_error"},
		{"chat", 503, "overloaded_error"},
		{"messages", 504, "timeout_error"},
		{"messages", 529, "overloaded_error"},
		{"gemini", 429, "RESOURCE_EXHAUSTED"},
	} {
		t.Run(tt.route+strconv.Itoa(tt.status), func(t *testing.T) {
			h := http.Header{
				"Content-Type": {"private"}, "Set-Cookie": {"private"}, "Location": {"private"},
				"X-Request-Id": {"private"}, "Retry-After-Ms": {"200000"}, "Retry-After": {"private"},
			}
			w := httptest.NewRecorder()
			safeHTTPError(w, tt.status, h, tt.route)
			if w.Code != tt.status || len(w.Header()) != 2 || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d headers %v", w.Code, w.Header())
			}
			var got struct {
				Type  string
				Error struct {
					Type, Message, Status string
					Code                  any
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Error.Message == "" || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("unsafe error %s (%v)", w.Body, err)
			}
			if tt.route == "gemini" {
				if got.Error.Code != float64(tt.status) || got.Error.Status != tt.kind {
					t.Errorf("unexpected Gemini error %s", w.Body)
				}
			} else if got.Error.Type != tt.kind || ((tt.route == "messages" || tt.route == "messages_count") != (got.Type == "error")) {
				t.Errorf("unexpected error %s", w.Body)
			}
		})
	}
}

func TestSafeHTTPErrorRetry(t *testing.T) {
	for _, tt := range []struct {
		status int
		values []string
		want   string
	}{
		{429, nil, ""},
		{429, []string{"-1"}, ""},
		{429, []string{"1", "99"}, ""},
		{429, []string{"2\r\nX-Private: private"}, ""},
		{403, []string{"10"}, ""},
		{429, []string{"0"}, "1"},
		{429, []string{" 061 "}, "61"},
		{429, []string{"9999999999999999999999999"}, "900"},
		{502, []string{"22"}, "22"},
		{503, []string{time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)}, "900"},
	} {
		w := httptest.NewRecorder()
		safeHTTPError(w, tt.status, http.Header{"Retry-After": tt.values}, "messages_count")
		if got := w.Header().Get("Retry-After"); got != tt.want {
			t.Errorf("retry %q = %q, want %q", tt.values, got, tt.want)
		}
		body := w.Body.String()
		if tt.want == "" {
			if strings.Contains(body, "after") {
				t.Errorf("invented retry in %s", body)
			}
			continue
		}
		seconds, _ := strconv.Atoi(tt.want)
		if !strings.Contains(body, "reset after "+tt.want+"s") || !strings.Contains(body, "(retry after "+(time.Duration(seconds)*time.Second).String()+")") || !strings.Contains(body, `"retry_after_secs":`+tt.want) {
			t.Errorf("missing retry metadata %s", body)
		}
	}
}

func TestSafeResponseEventSuccess(t *testing.T) {
	for _, data := range []string{
		" [DONE]\n",
		`{"type":"ping"}`,
		`{"type":"response.output_text.delta","delta":"{\"type\":\"error\"}"}`,
		`{"type":"response.code_interpreter_call_code.done","code":"print('error')"}`,
		`{"type":"response.completed","response":{"status":"completed","error":null,"incomplete_details":null,"usage":{"input_tokens":2,"output_tokens":0}}}`,
		`{"choices":[{"delta":{"content":"rate_limit_error"}}],"usage":null}`,
		`{"type":"message_start","message":{"usage":{"input_tokens":4}}}`,
		`{"candidates":[{"content":{"parts":[{"text":"response.failed"}]}}]}`,
	} {
		if got := safeResponseEvent([]byte(data), "responses"); string(got) != data {
			t.Errorf("changed %s to %s", data, got)
		}
	}
}

func TestSafeResponseEventFailure(t *testing.T) {
	for _, tt := range []struct {
		route, input, want string
	}{
		{"responses", `{"type":"error","status":429,"headers":{"retry-after":"61","Set-Cookie":"private"},"error":{"message":"private","headers":{"Retry-After":"82"},"code":"private"},"private":"private"}`, `"headers":{"Retry-After":"61"}`},
		{"responses", `{"type":"error","error":{"code":"model_cooldown","provider":"private","reset_seconds":43,"model":"private","last_upstream_error":"private"}}`, `"retry_after_secs":43`},
		{"responses", `{"type":"response.failed","sequence_number":8,"response":{"id":"private","error":{"code":"context_length_exceeded","message":"private"}}}`, `"code":"context_length_exceeded"`},
		{"responses", `{"type":"response.done","response":{"status":"failed","output":[{"text":"private"}]}}`, `"type":"response.failed"`},
		{"responses", `{"type":"response.completed","response":{"error":"private"}}`, `"type":"response.failed"`},
		{"responses", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens","message":"private"},"model":"private"}}`, `"reason":"max_output_tokens"`},
		{"responses", `{"response":{"status":"incomplete","incomplete_details":{"reason":"private"}}}`, `"reason":"interrupted"`},
		{"responses", `{"type":"response.error","message":"private"}`, `"type":"error"`},
		{"responses", `{"status_code":503,"message":"private"}`, `"status":503`},
		{"responses", `{"code":401,"message":"private"}`, `"status":401`},
		{"responses", `{"type":"response.incomplete","response":{"error":{"code":"rate_limit_exceeded","message":"private"}}}`, `"type":"rate_limit_error"`},
		{"responses", `{"type":"\u0065rror","code":"rate_limit_exceeded","message":"private"}`, `"status":429`},
		{"responses", `{"body":{"error":{"type":"authentication_error","message":"private"}}}`, `"status":401`},
		{"messages", `{"type":"error","error":{"type":"rate_limit_error","message":"private reset after 500s. (retry after 1m1s)"}}`, "reset after 61s (retry after 1m1s)"},
		{"messages", `{"type":"error","error":{"type":"rate_limit_error","message":"private reset after 61s."}}`, "reset after 61s (retry after 1m1s)"},
		{"messages", `{"type":"error","error":{"type":"rate_limit_error","message":"private (retry after 2h17m30s)"}}`, "reset after 900s"},
		{"messages", `{"type":"error","error":{"type":"overloaded_error","message":"private"}}`, `"type":"overloaded_error"`},
		{"chat", `{"error":{"code":"rate_limit_exceeded","message":"private"}}`, `"type":"rate_limit_error"`},
		{"chat", `{"error":"private"}`, `"type":"server_error"`},
		{"gemini", `{"error":{"code":403,"message":"private","details":[{"email":"private"}]}}`, `"status":"PERMISSION_DENIED"`},
		{"responses", `{"type":"error","message":"private`, `"type":"error"`},
		{"responses", "private", `"type":"error"`},
	} {
		got := safeResponseEvent([]byte(tt.input), tt.route)
		if !json.Valid(got) || bytes.Contains(got, []byte("private")) || !bytes.Contains(got, []byte(tt.want)) {
			t.Errorf("%s input %s returned %s, want %s", tt.route, tt.input, got, tt.want)
		}
	}
}

func TestSafeResponseEventRetryTrust(t *testing.T) {
	for _, data := range []string{
		`{"type":"error","status":429,"headers":{"Retry-After":"11","retry-after":"20"}}`,
		`{"type":"error","status":503,"headers":{"Retry-After":"11"},"headers":{"Retry-After":"20"}}`,
		`{"type":"error","status":429,"error":{"code":"model_cooldown","reset_seconds":11,"reset_seconds":20}}`,
		`{"type":"error","status":403,"headers":{"Retry-After":"20"},"error":{"message":"private (retry after 10s)"}}`,
		`{"type":"error","status":429,"error":{"headers":{"Retry-After":"20"},"message":"private (retry after -5s)"}}`,
		`{"type":"error","status":429,"headers":{"Retry-After":"private"},"error":{"message":"private (retry after 10s)"}}`,
		`{"type":"error","status":429,"error":{"message":"private (retry after 10s) trailing text"}}`,
	} {
		for _, route := range []string{"messages", "responses"} {
			got := string(safeResponseEvent([]byte(data), route))
			if strings.Contains(got, "private") || strings.Contains(got, "retry_after") || strings.Contains(got, "headers") {
				t.Errorf("untrusted retry from %s returned %s", data, got)
			}
		}
	}
}

func TestSafeEventStreamAccounting(t *testing.T) {
	const input = "event: response.failed\r\nid: private\r\ndata: " + `{"type":"response.failed","sequence_number":8,` + "\r\ndata: " + `"response":{"status":"failed","error":{"message":"private"},"service_tier":"priority","usage":{"input_tokens":7,"output_tokens":3,"input_tokens_details":{"cached_tokens":2},"private":"private"}}}` + "\r\n\r\n"
	w := httptest.NewRecorder()
	var usage telemetry.TokenUsage
	var tier string
	up, down := streamBodyWithUsage(w, safeEventStream(iotest.OneByteReader(strings.NewReader(input)), "responses"), &usage, &tier, 0, nil)
	if up || down || !w.Flushed || tier != "priority" || usage.Total() == nil || *usage.Total() != 10 || usage.CacheReadTokens == nil || *usage.CacheReadTokens != 2 {
		t.Fatalf("aborted %v/%v, tier %q, usage %+v, body %s", up, down, tier, usage, w.Body)
	}
	if strings.Contains(w.Body.String(), "private") || !strings.Contains(w.Body.String(), `"sequence_number":8`) || !strings.HasPrefix(w.Body.String(), "event: response.failed\ndata: ") {
		t.Fatalf("unsafe failure %s", w.Body)
	}
}

func TestSafeEventStreamFrames(t *testing.T) {
	for _, delim := range []string{"\n", "\r\n", "\r"} {
		success := strings.Join([]string{": keep-alive", "", "id: 7", "event: ping", `data: {"type":`, `data: "ping"}`, "", ""}, delim)
		failure := strings.Join([]string{": private", "event: error", "id: private", `data:{"message":"private"}`, "", ""}, delim)
		done := "data: [DONE]" + delim + delim
		input := success + failure + done
		got, err := io.ReadAll(safeEventStream(iotest.OneByteReader(strings.NewReader(input)), "messages"))
		if err != nil || !bytes.HasPrefix(got, []byte(success+"event: error\ndata: ")) || bytes.Contains(got, []byte("private")) || !bytes.HasSuffix(got, []byte(done)) {
			t.Fatalf("delimiter %q, got %q (%v)", delim, got, err)
		}
	}
	bare := `{"error":{"code":429,"message":"private"}}`
	got, err := io.ReadAll(safeEventStream(strings.NewReader(bare), "gemini"))
	if err != nil || !json.Valid(got) || bytes.Contains(got, []byte("private")) || !bytes.Contains(got, []byte("RESOURCE_EXHAUSTED")) {
		t.Fatalf("bare Gemini frame %q (%v)", got, err)
	}
}

func TestSafeEventStreamReadsOneEventAndPropagatesErrors(t *testing.T) {
	const first = "data: {\"type\":\"ping\"}\n\n"
	failure := errors.New("read failed")
	r := safeEventStream(io.MultiReader(strings.NewReader(first), iotest.ErrReader(failure)), "chat")
	buf := make([]byte, len(first))
	if _, err := io.ReadFull(r, buf); err != nil || string(buf) != first {
		t.Fatalf("first event %q (%v)", buf, err)
	}
	if _, err := r.Read(buf); !errors.Is(err, failure) {
		t.Fatalf("read error %v, want %v", err, failure)
	}
	large := "data: " + `{"delta":"` + strings.Repeat("a", 128<<10) + `"}` + "\n\n"
	got, err := io.ReadAll(safeEventStream(strings.NewReader(large), "responses"))
	if err != nil || string(got) != large {
		t.Fatalf("large event returned %d bytes (%v)", len(got), err)
	}
}

func TestSafeEventStreamBoundsEntireFrame(t *testing.T) {
	// Exercise the scanner's limit with many short data lines.
	r := safeEventStream(strings.NewReader(strings.Repeat("data: private\n", 128)), "messages")
	r.scanner.Buffer(make([]byte, 32), 256)
	got, err := io.ReadAll(r)
	if len(got) != 0 || err == nil {
		t.Fatalf("oversized frame returned %q (%v)", got, err)
	}
}

func TestExternalFailureAccountingPreservesWire(t *testing.T) {
	for body, want := range map[string]int{
		`{"status_code":503}`:                         503,
		`{"response":{"status":429}}`:                 429,
		`{"body":{"status":"FAILED"}}`:                502,
		`{"status":200,"output":{"status_code":503}}`: 0,
	} {
		if got := reportedFailure([]byte(body), "").status; got != want {
			t.Errorf("JSON %s: status %d want %d", body, got, want)
		}
		frame := "data: " + body + "\n\n"
		src := safeEventStream(strings.NewReader(frame), "responses")
		src.passthrough = true
		out, err := io.ReadAll(src)
		if err != nil || string(out) != frame || src.result.status != want {
			t.Errorf("SSE %s: status %d want %d, changed=%v err=%v", body, src.result.status, want, string(out) != frame, err)
		}
	}
}

type frameCounter struct {
	*httptest.ResponseRecorder
	writes, flushes int
}

func (c *frameCounter) Write(p []byte) (int, error) {
	c.writes++
	return c.ResponseRecorder.Write(p)
}
func (c *frameCounter) Flush() { c.flushes++; c.ResponseRecorder.Flush() }

func TestStreamFlushesExactlyOncePerEvent(t *testing.T) {
	data := buildSampleSSEStream(250)
	for _, passthrough := range []bool{true, false} {
		src := safeEventStream(iotest.OneByteReader(bytes.NewReader(data)), "responses")
		src.passthrough = passthrough
		w := &frameCounter{ResponseRecorder: httptest.NewRecorder()}
		var usage telemetry.TokenUsage
		var tier string
		up, down := streamBodyWithUsage(w, src, &usage, &tier, time.Second, func() {})
		if up || down || !bytes.Equal(w.Body.Bytes(), data) || w.flushes != 252 || w.writes != 252 {
			t.Fatalf("passthrough=%v writes=%d flushes=%d upstream=%v downstream=%v", passthrough, w.writes, w.flushes, up, down)
		}
		if (!passthrough && !src.result.complete) || usage.InputTokens == nil || *usage.InputTokens != 4200 || tier != "priority" {
			t.Fatal("lost accounting or completion")
		}
	}
}

func TestPlainDeltaRequiresUnambiguousTextOnly(t *testing.T) {
	const delta = `{"type":"response.output_text.delta","delta":"café {}","sequence_number":5,"output_index":0,"content_index":0,"item_id":"item","logprobs":[]}`
	if !plainTextDelta([]byte(delta), "") || plainTextDelta([]byte(delta), "error") {
		t.Fatal("wrong event classification")
	}
	for _, extra := range []string{
		`"error":{}`, `"status":503`, `"response":{"status":"failed"}`, `"usage":{}`, `"service_tier":"default"`,
		`"type":"response.failed"`, `"delta":"duplicate"`, `"delta":{}`, `"sequence_number":-1`, `"unknown":false`, `"\u0065rror":{}`,
	} {
		if plainTextDelta([]byte(delta[:len(delta)-1]+","+extra+"}"), "response.output_text.delta") {
			t.Errorf("skipped full decoder with %s", extra)
		}
	}
}

func TestIndexLineBreakAndFailureTypeBytesParity(t *testing.T) {
	// Exhaustive alignment/length equivalence across every position 0..32.
	for length := 0; length <= 32; length++ {
		base := bytes.Repeat([]byte{'a'}, length)
		if got, want := indexLineBreak(base), bytes.IndexAny(base, "\r\n"); got != want {
			t.Fatalf("len=%d no break: got %d want %d", length, got, want)
		}
		for pos := 0; pos < length; pos++ {
			for _, br := range []byte{'\n', '\r'} {
				b := bytes.Clone(base)
				b[pos] = br
				if got, want := indexLineBreak(b), bytes.IndexAny(b, "\r\n"); got != want {
					t.Fatalf("len=%d pos=%d br=%q: got %d want %d", length, pos, br, got, want)
				}
			}
		}
	}
	for _, sample := range []string{
		"\r\n",
		"01234567\nrest",
		"012345678\r\nrest",
		"0123456789abcdef\rrest\n",
		"event: response.output_text.delta\ndata: {}\n\n",
	} {
		b := []byte(sample)
		if got, want := indexLineBreak(b), bytes.IndexAny(b, "\r\n"); got != want {
			t.Errorf("indexLineBreak(%q) = %d, want %d", sample, got, want)
		}
	}
	for _, name := range []string{
		"", "  ", "response.output_text.delta", "error", "ERROR", "  Response.Failed  ",
		"custom_error", "CUSTOM_ERROR", "rate_limit_exceeded", "ping",
	} {
		if got, want := failureTypeBytes([]byte(name)), failureType(name); got != want {
			t.Errorf("failureTypeBytes(%q) = %v, want %v", name, got, want)
		}
	}

	// Verify repeated Read after EOF or error stays safe after buffer release.
	eofReader := safeEventStream(strings.NewReader("data: {\"type\":\"ping\"}\n\n"), "chat")
	if _, err := io.ReadAll(eofReader); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	for range 2 {
		if n, err := eofReader.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("repeat EOF read: n=%d err=%v", n, err)
		}
	}
	sentinel := errors.New("stream broken")
	errReader := safeEventStream(iotest.ErrReader(sentinel), "chat")
	for range 2 {
		if n, err := errReader.Read(buf); n != 0 || !errors.Is(err, sentinel) {
			t.Fatalf("repeat error read: n=%d err=%v", n, err)
		}
	}
}

func TestEmbeddedModelNotFound(t *testing.T) {
	const message = "The requested model is unavailable. Check the model name or choose another model."
	for _, status := range []int{400, 404} {
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"private-message","param":"private-field"}}`)
		}))
		t.Cleanup(up.Close)
		gw := embeddedTestGateway(t, up)
		for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses", "/v1beta/models/gemini-test:generateContent"} {
			t.Run(path+"/"+strconv.Itoa(status), func(t *testing.T) {
				body := `{"model":"test","messages":[]}`
				gemini := strings.HasPrefix(path, "/v1beta/")
				if gemini {
					body = `{"contents":[]}`
				}
				r := httptest.NewRequest("POST", path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer synthetic")
				w := httptest.NewRecorder()
				gw.ServeHTTP(w, r)
				var got struct {
					Type  string
					Error struct {
						Type, Message, Status string
						Code                  any
					}
				}
				if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Error.Message != message ||
					strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), "param") {
					t.Fatalf("unexpected response %d %s", w.Code, w.Body)
				}
				if gemini {
					if got.Error.Code != float64(status) || got.Error.Status != "NOT_FOUND" {
						t.Errorf("unexpected Gemini error %s", w.Body)
					}
				} else if got.Error.Type != "not_found_error" || got.Error.Code != "model_not_found" || (got.Type == "error") != strings.HasPrefix(path, "/v1/messages") {
					t.Errorf("unexpected error %s", w.Body)
				}
				if rec := gw.telemetry.Records()[0]; rec.ErrorCode != "model_not_found" || rec.HTTPStatus != status {
					t.Fatalf("wrong telemetry: %+v", rec)
				}
			})
		}
	}
}

func TestHTTPFailureCodeRequiresUnambiguousCode(t *testing.T) {
	for _, raw := range []string{
		`{"error":{"message":"model_not_found","param":"model_not_found","type":"model_not_found"}}`,
		`{"code":"model_not_found"}`,
		`{"error":{"code":"model_not_found","code":"other"}}`,
		`{"error":{"code":"model_not_found"},"error":{}}`,
		`{"error":{"code":"model_not_found"}} trailing`,
		`{"error":{"code":"model_not_found","message":"` + strings.Repeat("x", 64<<10) + `"}}`,
		`{"error":{"code":"previous_response_not_found"}}`,
	} {
		for _, route := range []string{"messages", "chat", "responses"} {
			if code := httpFailureCode(400, route, strings.NewReader(raw)); code != "invalid_request_error" {
				t.Errorf("%s classified %.80s as %s", route, raw, code)
			}
		}
	}
}
