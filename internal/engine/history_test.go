package engine_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/telemetry"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// Keep only the facts needed to distinguish native continuation from replay.
type turn struct {
	websocket  bool
	reused     bool
	alternate  bool
	priority   bool
	history    bool
	answer     bool
	followup   bool
	previousID bool
	previews   int
}

func codexFixture(t *testing.T, model string) ([]sdk.CodexKey, <-chan turn) {
	t.Helper()
	seen := make(chan turn, 4)
	key := "synthetic-" + model
	capture := func(body []byte, ws, alternate, reused bool) {
		got := turn{
			websocket:  ws,
			reused:     reused,
			alternate:  alternate,
			priority:   bytes.Contains(body, []byte(`"service_tier":"priority"`)),
			history:    len(body) >= 16<<20 && bytes.Contains(body, []byte("history-end")),
			answer:     bytes.Contains(body, []byte("first-answer")),
			followup:   bytes.Contains(body, []byte("follow-up")),
			previews:   bytes.Count(body, []byte("data:image/jpeg;base64,")),
			previousID: bytes.Contains(body, []byte(`"previous_response_id"`)),
		}
		select {
		case seen <- got:
		default:
			t.Error("unexpected extra Codex dispatch")
		}
	}
	const created = `{"type":"response.created","response":{"id":"resp_test","output":[]}}`
	const completed = `{"type":"response.completed","response":{"id":"resp_test","output":[{"type":"message","role":"assistant","id":"msg_test","status":"completed","content":[{"type":"output_text","text":"first-answer"}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alternate := r.Header.Get("Authorization") == "Bearer "+key+"-alternate"
		if r.URL.Path != "/responses" || (!alternate && r.Header.Get("Authorization") != "Bearer "+key) {
			t.Error("unexpected Codex path or credential")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			conn.SetReadLimit(32 << 20)
			reused := false
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				capture(data, true, alternate, reused)
				reused = true
				if bytes.Contains(data, []byte("interrupt-fixture")) {
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.created","response":{"id":"resp_busy","output":[]}}`))
					_, control, err := conn.Read(r.Context())
					var fields map[string]string
					if err != nil || json.Unmarshal(control, &fields) != nil || len(fields) != 3 ||
						fields["type"] != "response.interrupt" || fields["response_id"] != "resp_busy" || fields["mode"] != "discard_partial_items" {
						t.Errorf("wrong interrupt: %s, %v", control, err)
					}
					ack := bytes.Contains(data, []byte("with-ack"))
					if ack {
						_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.interrupt.accepted","response_id":"resp_busy"}`))
					}
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_busy","output":[]}}`))
					if !ack {
						// A rejection of the old interrupt can arrive after the next create.
						// There must never be a new request on this connection.
						if _, _, err := conn.Read(r.Context()); err == nil {
							_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.error","status":400,"sequence_number":336,"error":{"code":"private-response","param":"response_id"}}`))
							t.Error("reused a socket with a pending interrupt")
						}
						return
					}
					continue
				}
				if bytes.Contains(data, []byte("refuse-follow-up")) {
					code := "previous_response_not_found"
					switch {
					case bytes.Contains(data, []byte("generic")):
						code = "private-response"
					case bytes.Contains(data, []byte("invalid-tool")):
						code = "invalid_tool_output"
					case bytes.Contains(data, []byte("after-start")):
						_ = conn.Write(r.Context(), websocket.MessageText, []byte(created))
					case bytes.Contains(data, []byte("expired")):
						code = "websocket_connection_limit_reached"
						_ = conn.Write(r.Context(), websocket.MessageText, []byte(created))
						_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.output_text.delta","delta":"partial"}`))
					}
					event := fmt.Sprintf(`{"type":"response.error","sequence_number":52,"status":400,"error":{"type":"invalid_request_error","code":%q,"message":"secret-provider-marker"}}`, code)
					if code == "private-response" {
						event = strings.Replace(event, `"code":`, `"param":"input[1].secret-provider-marker","code":`, 1)
					}
					_ = conn.Write(r.Context(), websocket.MessageText, []byte(event))
					continue
				}
				for _, event := range []string{created, completed} {
					if err := conn.Write(r.Context(), websocket.MessageText, []byte(event)); err != nil {
						return
					}
				}
			}
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			t.Error(err)
			return
		}
		capture(data, false, alternate, false)
		if !alternate && !bytes.Contains(data, []byte("preview-fixture")) {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"secret-provider-marker"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", created, completed)
	}))
	t.Cleanup(srv.Close)
	// CodexKey.Models uses a type that is internal to CLIProxyAPI.
	cfg := sdk.CodexKey{APIKey: key, BaseURL: srv.URL, ProxyURL: "direct", Websockets: true, Priority: 10}
	mapping := fmt.Sprintf(`{"models":[{"name":"gpt-5.4","alias":%q}]}`, model)
	if err := json.Unmarshal([]byte(mapping), &cfg); err != nil {
		t.Fatal(err)
	}
	backup := cfg
	backup.APIKey, backup.Priority = key+"-alternate", 1
	return []sdk.CodexKey{cfg, backup}, seen
}

func checkInterrupts(t *testing.T, base string, seen <-chan turn, traffic *telemetry.Store) {
	for _, mode := range []string{"late", "with-ack"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ws := dialSocket(t, base, "interrupt-key", "")
			write := func(body string) {
				t.Helper()
				if err := ws.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(kind string) {
				t.Helper()
				_, data, err := ws.Read(ctx)
				var event struct{ Type string }
				if err != nil || json.Unmarshal(data, &event) != nil || event.Type != kind {
					t.Fatalf("want %s, got %s, %v", kind, data, err)
				}
			}
			before := len(traffic.Records())
			sendTurn(t, ws, []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"}]}`))
			const stale = `{"type":"response.interrupt","response_id":"resp_test"}`
			if mode == "with-ack" {
				write(stale)
			}
			write(fmt.Sprintf(`{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_test","input":[{"role":"user","content":"interrupt-fixture %s"}]}`, mode))
			expect("response.created")
			if mode == "with-ack" {
				write(stale)
			}
			write(`{"type":"response.interrupt","response_id":"resp_busy","mode":"discard_partial_items","extra":"private"}`)
			if mode == "with-ack" {
				expect("response.interrupt.accepted")
			}
			expect("response.completed")
			const delta = `{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_busy","input":[{"role":"user","content":"follow-up"}]}`
			if mode == "late" {
				write(delta)
				_, data, err := ws.Read(ctx)
				if err != nil || !bytes.Contains(data, []byte(`"code":"previous_response_not_found"`)) {
					t.Fatalf("missing full input request: %s, %v", data, err)
				}
				records := awaitRecords(t, traffic, before+3)
				if records[1].Status != "success" || records[0].Attempts != 0 || records[0].Recovery != "requested" {
					t.Fatalf("unsafe recovery: %+v", records[:2])
				}
				sendTurn(t, ws, []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"},{"role":"assistant","content":"first-answer"},{"role":"user","content":"follow-up"}]}`))
				if rec := awaitRecords(t, traffic, before+4)[0]; rec.Recovery != "succeeded" || rec.Attempts != 1 {
					t.Fatalf("bad replacement: %+v", rec)
				}
			} else {
				sendTurn(t, ws, []byte(delta))
				awaitRecords(t, traffic, before+3)
			}
			if len(seen) != 3 {
				t.Fatalf("got %d upstream creates, want 3", len(seen))
			}
			first, second, last := <-seen, <-seen, <-seen
			if !second.previousID || last.previousID != (mode == "with-ack") || !last.followup ||
				first.alternate != second.alternate || second.alternate != last.alternate {
				t.Fatalf("unexpected dispatches: %+v %+v %+v", first, second, last)
			}
		})
	}
}

func checkHistory(t *testing.T, base, model string, seen <-chan turn, traffic *telemetry.Store) {
	t.Helper()
	ws := responsesSocket(t, base)
	initial := len(traffic.Records())
	check := func(want turn) {
		t.Helper()
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("provider received %+v, want %+v", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no provider request")
		}
	}
	sendTurn(t, ws, []byte(`{"type":"response.create","model":"gpt-5.4","service_tier":"ultrafast","input":[{"role":"user","content":"hi"}]}`))
	check(turn{websocket: true, priority: true})
	sendTurn(t, ws, []byte(`{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_test","input":[{"role":"user","content":"follow-up"}]}`))
	check(turn{websocket: true, reused: true, previousID: true, followup: true})
	if d := traffic.LookupServiceTier("raw-session", 0); d == nil || d.Requested != "ultrafast" || d.Effective != "priority" {
		t.Fatalf("native tier decision %+v", d)
	}
	full := fmt.Sprintf(`{"type":"response.create","model":%q,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"%shistory-end"}]}]}`, model, strings.Repeat("a", 17<<20))
	sendTurn(t, ws, []byte(full))
	check(turn{history: true})
	check(turn{history: true, alternate: true})
	next := fmt.Sprintf(`{"type":"response.create","model":%q,"previous_response_id":"resp_test","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"follow-up"}]}]}`, model)
	sendTurn(t, ws, []byte(next))
	check(turn{history: true, answer: true, followup: true, alternate: true})
	records := awaitRecords(t, traffic, initial+4)
	for i, transport := range []string{"http", "http", "websocket", "websocket"} {
		r := records[i]
		attempts := 1
		if i == 1 { // The self-contained reset failed over. Its continuation stayed pinned.
			attempts = 2
		}
		if r.Transport != "websocket" || r.Attempts != attempts || r.Failovers != attempts-1 || len(r.RouteAttempts) != attempts || r.Status != "success" {
			t.Fatalf("socket turn %d: %+v", i, r)
		}
		if first := r.RouteAttempts[0]; attempts == 2 && (first.Status != "failed" || first.Transport != "http" || first.HTTPStatus != 503 || first.InputTokens != nil) {
			t.Fatalf("wrong replay failover: %+v", first)
		}
		a := r.RouteAttempts[attempts-1]
		if a.Transport != transport || a.Status != "success" || a.InputTokens == nil || *a.InputTokens != 2 || a.OutputTokens == nil || *a.OutputTokens != 1 {
			t.Fatalf("socket turn %d: %+v", i, a)
		}
	}
}

// Exercise the real SDK route. A refused delta must not be sent twice. Only
// the client can provide a complete replacement, on this socket or a new one.
func checkContinuation(t *testing.T, base string, seen <-chan turn, traffic *telemetry.Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const full = `{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"}]}`
	const replacement = `{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"},{"role":"assistant","content":"first-answer"},{"role":"user","content":"follow-up"}]}`
	const delta = `{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_test","input":[{"role":"user","content":"refuse-follow-up %s"}]}`
	var pinned *bool
	expect := func(want turn) {
		t.Helper()
		select {
		case got := <-seen:
			if pinned == nil {
				pinned = &got.alternate
			}
			want.alternate = *pinned
			if got != want {
				t.Fatalf("dispatch %+v, want %+v", got, want)
			}
		case <-ctx.Done():
			t.Fatal("no provider request")
		}
	}
	for _, tc := range []struct{ name, wire, diagnostic string }{
		{"missing", "previous_response_not_found", "previous_response_not_found"},
		{"generic", "invalid_request_error", "invalid_request_error"},
		{"invalid-tool", "invalid_tool_output", "invalid_tool_output"},
		{"after-start", "invalid_request_error", "previous_response_not_found"},
		{"expired", "upstream_websocket_expired", "upstream_websocket_expired"},
		{"reconnect", "previous_response_not_found", "previous_response_not_found"},
	} {
		pinned = nil
		ws := dialSocket(t, base, "recovery-key", "")
		count := len(traffic.Records())
		if tc.name != "reconnect" {
			sendTurn(t, ws, []byte(full))
			expect(turn{websocket: true})
			count++
		}
		if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, delta, tc.name)); err != nil {
			t.Fatal(err)
		}
		if tc.name == "after-start" || tc.name == "expired" {
			_, first, err := ws.Read(ctx)
			if err != nil || !bytes.Contains(first, []byte("response.created")) {
				t.Fatalf("missing start: %v", err)
			}
		}
		if tc.name == "expired" {
			_, partial, err := ws.Read(ctx)
			if err != nil || !bytes.Contains(partial, []byte("partial")) {
				t.Fatalf("missing partial output: %s %v", partial, err)
			}
		}
		_, data, err := ws.Read(ctx)
		var event struct {
			Type     string
			Status   int
			Sequence int `json:"sequence_number"`
			Error    struct{ Code, Param string }
		}
		if err != nil || json.Unmarshal(data, &event) != nil || event.Type != "error" || event.Error.Code != tc.wire || bytes.Contains(data, []byte("private-response")) || bytes.Contains(data, []byte("secret-provider-marker")) {
			t.Fatalf("%s: unexpected event %.300s, %v", tc.name, data, err)
		}
		rec := awaitRecords(t, traffic, count+1)[0]
		if !rec.Continuation || rec.ErrorCode != tc.diagnostic || rec.Failovers != 0 {
			t.Fatalf("%s: bad diagnosis %+v", tc.name, rec)
		}
		if tc.name == "reconnect" {
			if rec.Attempts != 0 || event.Status != 409 {
				t.Fatalf("reconnect dispatched: %+v", rec)
			}
		} else {
			expect(turn{websocket: true, reused: true, previousID: true, followup: true})
			if event.Sequence != 52 || event.Status != 400 || rec.HTTPStatus != 400 || rec.Attempts != 1 || len(rec.RouteAttempts) != 1 || rec.RouteAttempts[0].HTTPStatus != 400 || rec.RouteAttempts[0].ErrorCode != tc.diagnostic {
				t.Fatalf("%s: lost error metadata %+v", tc.name, rec)
			}
		}
		if tc.wire == "previous_response_not_found" {
			if rec.Recovery != "requested" || event.Error.Param != "previous_response_id" {
				t.Fatalf("no recovery instruction %+v", rec)
			}
			sendTurn(t, ws, []byte(replacement))
			expect(turn{websocket: true, answer: true, followup: true})
			r := awaitRecords(t, traffic, count+2)[0]
			if r.Recovery != "succeeded" || r.Continuation || r.Attempts != 1 || r.Failovers != 0 || r.Status != "success" {
				t.Fatalf("replacement %+v", r)
			}
		} else if rec.Recovery != "" {
			t.Fatalf("unsafe recovery %+v", rec)
		}
		ws.CloseNow()
	}
	// A second delta or an empty replacement cannot start inference.
	for _, bad := range []string{fmt.Sprintf(delta, "again"), `{"type":"response.create","model":"gpt-5.4"}`} {
		ws := dialSocket(t, base, "recovery-key", "")
		count := len(traffic.Records())
		for _, request := range []string{fmt.Sprintf(delta, "reconnect"), bad} {
			if err := ws.Write(ctx, websocket.MessageText, []byte(request)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := ws.Read(ctx); err != nil {
				t.Fatal(err)
			}
		}
		rec := awaitRecords(t, traffic, count+2)[0]
		if rec.Status != "refused" || rec.Recovery != "failed" || rec.Attempts != 0 || rec.ErrorCode != "replay_required" {
			t.Fatalf("invalid replacement: %+v", rec)
		}
		ws.CloseNow()
	}
}

func checkSocketRotation(t *testing.T, base string, seen <-chan turn, traffic *telemetry.Store, advanceTo func(time.Duration)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	before := len(traffic.Records())
	ws := dialSocket(t, base, "rotation-key", "")
	full := []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"}]}`)
	delta := []byte(`{"type":"response.create","model":"gpt-5.4","previous_response_id":"resp_test","input":[{"role":"user","content":"follow-up"}]}`)
	replacement := []byte(`{"type":"response.create","model":"gpt-5.4","input":[{"role":"user","content":"initial"},{"role":"assistant","content":"first-answer"},{"role":"user","content":"follow-up"}]}`)
	sendTurn(t, ws, full)
	first := <-seen
	advanceTo(54 * time.Minute)
	sendTurn(t, ws, delta)
	if got := <-seen; !got.reused || !got.previousID {
		t.Fatalf("rotated a young socket: %+v", got)
	}
	advanceTo(55 * time.Minute)
	if err := ws.Write(ctx, websocket.MessageText, delta); err != nil {
		t.Fatal(err)
	}
	_, b, err := ws.Read(ctx)
	if err != nil || !bytes.Contains(b, []byte(`"code":"previous_response_not_found"`)) {
		t.Fatalf("missing full-input request: %s, %v", b, err)
	}
	if rec := awaitRecords(t, traffic, before+3)[0]; rec.Attempts != 0 || rec.Recovery != "requested" || len(seen) != 0 {
		t.Fatalf("stale delta reached provider: %+v", rec)
	}
	sendTurn(t, ws, replacement)
	if got := <-seen; got.reused || got.previousID || !got.answer || !got.followup || got.alternate != first.alternate {
		t.Fatalf("replacement on wrong socket or account: %+v", got)
	}
	if rec := awaitRecords(t, traffic, before+4)[0]; rec.Attempts != 1 || rec.Recovery != "succeeded" {
		t.Fatalf("replacement failed: %+v", rec)
	}
	advanceTo(60 * time.Minute)
	sendTurn(t, ws, delta)
	if got := <-seen; !got.reused || !got.previousID {
		t.Fatalf("replacement inherited old socket age: %+v", got)
	}
	advanceTo(110 * time.Minute)
	sendTurn(t, ws, full)
	if got := <-seen; got.reused || got.previousID {
		t.Fatalf("fresh create did not rotate directly: %+v", got)
	}
	awaitRecords(t, traffic, before+6)
}

func checkPreviews(t *testing.T, base string, seen <-chan turn) {
	t.Helper()
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, image.NewGray(image.Rect(0, 0, 768, 768))); err != nil {
		t.Fatal(err)
	}
	part := `{"type":"input_image","image_url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"}`
	const count = 2
	input := `"model":"gpt-5.4","input":[{"type":"custom_tool_call","name":"exec","input":"test","call_id":"preview-fixture"},{"type":"custom_tool_call_output","call_id":"preview-fixture","output":[` + strings.Repeat(part+",", count-1) + part + `]}]}`
	check := func(ws bool) {
		t.Helper()
		select {
		case got := <-seen:
			if got.websocket != ws || got.previews != count {
				t.Fatalf("wrong tool images or transport: %+v", got)
			}
		case <-time.After(time.Second):
			t.Fatal("no provider request")
		}
	}
	ws := dialSocket(t, base, "preview-key", "preview-session")
	sendTurn(t, ws, []byte(`{"type":"response.create",`+input))
	check(true)
	request(t, base, "/v1/responses", "preview-key", `{"stream":true,`+input, 200)
	check(false)
}
