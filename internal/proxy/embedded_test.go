package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/replay"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestEmbeddedStartupUnavailableBeforeAdmission(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/credentials" {
			t.Errorf("unexpected dispatch during startup: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer up.Close()
	ctrl := pool.NewController(pool.NewManagementClient(up.URL, "fixture", up.Client()), pool.DefaultPolicySettings(), "", false, nil, nil)
	ctrl.EnableEmbeddedDispatch()
	if err := ctrl.RunPass(t.Context(), true); err == nil {
		t.Fatal("expected a failed initial account check")
	}
	fc := &config.FileConfig{
		StateDir:  t.TempDir(),
		Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", URL: up.URL}},
		Clients:   map[string]config.ClientConfig{"app": {Key: "synthetic", AllowWebSockets: true, TokensPerDay: 100_000}},
	}
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, up.Client())
	if err != nil {
		t.Fatal(err)
	}
	rt.Default().Embedded = true
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	traffic := telemetry.NewStore("")
	gw, err := NewGateway(GatewayOptions{Config: fc, Router: rt, Policies: pm, Pool: ctrl, Telemetry: traffic, RequireAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const body = `{"model":"test","type":"response.create","input":[]}`
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer synthetic")
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	if w.Code != 503 || w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), `"code":"pool_starting"`) {
		t.Fatalf("unexpected startup response: %d %s", w.Code, w.Body.String())
	}
	front := httptest.NewServer(gw)
	defer front.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: req.Header.Clone()})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil || !bytes.Contains(data, []byte(`"status":503`)) || !bytes.Contains(data, []byte(`"code":"pool_starting"`)) || bytes.Contains(data, []byte("complete conversation")) {
		t.Fatalf("unexpected startup event: %s %v", data, err)
	}
	_, _, ledger := pm.Snapshot()
	if c := ledger.Clients["app"]; c.Requests != 0 || c.Active != 0 || c.Tokens != 0 || c.ReservedTokens != 0 {
		t.Fatalf("startup charged a client: %+v", c)
	}
	records := traffic.Records()
	if len(records) != 2 {
		t.Fatalf("got %d records, want two", len(records))
	}
	for _, r := range records {
		if r.Status != "refused" || r.HTTPStatus != 503 || r.ErrorCode != poolStarting || r.Attempts != 0 {
			t.Fatalf("unexpected startup record: %+v", r)
		}
	}

	// Supply the control frame directly to avoid racing the socket reader.
	// An interrupt already waiting at admission takes priority over a retry.
	interrupt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		client, _ := pm.Authenticate("synthetic")
		c := conversation{gateway: gw, request: r, client: client, up: rt.Default(), local: conn, incoming: make(chan []byte, 1)}
		c.incoming <- []byte(`{"type":"response.interrupt"}`)
		c.process(r.Context(), []byte(body), nil)
	}))
	defer interrupt.Close()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(interrupt.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for _, want := range []string{"response.interrupt.accepted", "response.incomplete"} {
		_, msg, err := conn.Read(ctx)
		if err != nil || !bytes.Contains(msg, []byte(want)) {
			t.Fatalf("expected %s: %s %v", want, msg, err)
		}
	}
	_, _, ledger = pm.Snapshot()
	if r := traffic.Records()[0]; r.Status != "aborted" || r.Reason != "aborted" || r.ErrorCode != "interrupted" || r.Attempts != 0 || ledger.Clients["app"].Requests != 0 {
		t.Fatalf("pending interrupt reached admission: %+v", r)
	}
}

func TestEmbeddedBillingAndProvider(t *testing.T) {
	client := &policy.Client{ProviderPins: map[string]string{"*": "codex/"}, Credits: "preserve"}
	for _, tc := range []struct {
		fields, want string
		deny         bool
	}{
		{`"speed":"fast"`, "priority", false},
		{`"service_tier":"fast"`, "priority", false},
		{`"speed":"fast","service_tier":"default"`, "", true},
		{`"speed":"fast","service_tier":"standard_only"`, "", true},
		{`"speed":"standard","service_tier":"priority"`, "", true},
		{`"service_tier":null`, "", true},
		{`"service_Tier":"priority"`, "", true},
		{`"provider":"other"`, "", true},
		{`"service_tier":"premium"`, "", true},
		{`"model":"other"`, "", true},
	} {
		_, turn, err := embeddedRequest([]byte(`{"model":"codex/test",`+tc.fields+`}`), "test", "messages", client, false)
		if tc.deny {
			if err == nil {
				t.Errorf("allowed %s", tc.fields)
			}
			continue
		}
		if err != nil || turn.Tier != tc.want || turn.Provider != "codex" || !turn.Preserve {
			t.Errorf("routing %s: %+v %v", tc.fields, turn, err)
		}
	}
	// Verify fast path and fallback parity on duplicate keys, pinned rewrite, tier normalization, and gemini route.
	for _, tc := range []struct {
		name, body, model, route string
		client                   *policy.Client
		wantErr                  bool
		wantTier, wantModel      string
	}{
		{"pinned and fast tier rewrite", `{"service_tier":"fast","model":"codex/test","input":[{"role":"user","content":"hi"}]}`, "test", "responses", client, false, "priority", "test"},
		{"duplicate keys canonicalized", `{"model":"codex/other","model":"codex/test","service_tier":"default","service_tier":"priority"}`, "test", "responses", client, false, "priority", "test"},
		{"escaped forbidden key rejected", `{"model":"codex/test","pro\u0076ider":"evil"}`, "test", "responses", client, true, "", ""},
		{"mixed case Model rejected", `{"Model":"codex/test"}`, "test", "responses", client, true, "", ""},
		{"gemini forbids top-level model", `{"model":"gemini-4-neon","contents":[]}`, "gemini-4-neon", "gemini", nil, true, "", ""},
		{"gemini valid no model", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, "gemini-4-neon", "gemini", nil, false, "", ""},
		{"non-ascii key fallback", `{"model":"codex/test","max_to` + "\u212a" + `ens":10}`, "test", "responses", client, true, "", ""},
	} {
		out, turn, err := embeddedRequest([]byte(tc.body), tc.model, tc.route, tc.client, false)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: expected error", tc.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected err %v", tc.name, err)
			continue
		}
		if turn.Tier != tc.wantTier {
			t.Errorf("%s: tier=%q want %q", tc.name, turn.Tier, tc.wantTier)
		}
		var parsed map[string]any
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Errorf("%s: invalid output JSON: %v (%s)", tc.name, err, out)
		}
		if tc.wantModel != "" && parsed["model"] != tc.wantModel {
			t.Errorf("%s: output model=%v want %q", tc.name, parsed["model"], tc.wantModel)
		}
	}
}

func embeddedTestGateway(t *testing.T, up *httptest.Server) *Server {
	t.Helper()
	fc := &config.FileConfig{
		StateDir:  t.TempDir(),
		Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", URL: up.URL}},
		Clients:   map[string]config.ClientConfig{"app": {Key: "synthetic", Interactive: true, AllowWebSockets: true, TokensPerDay: 100_000}},
	}
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, up.Client())
	if err != nil {
		t.Fatal(err)
	}
	rt.Default().Embedded = true
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	traffic := telemetry.NewStore("")
	gw, err := NewGateway(GatewayOptions{Config: fc, Router: rt, Policies: pm, Telemetry: traffic, RequireAuth: true})
	if err != nil {
		t.Fatal(err)
	}
	return gw
}

// Drive the gateway with adversarial *engine output*, after translation.
// A 200 or response.completed label must not refund the token reservation.
func TestEmbeddedTerminalAccounting(t *testing.T) {
	const failed = `{"type":"response.completed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"private-provider-detail"},"usage":{"input_tokens":2,"output_tokens":1}}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range threadKeyHeaders {
			if r.Header.Get(name) != "" {
				t.Error("disallowed client session header forwarded")
			}
		}
		if r.Header.Get("Upgrade") != "" {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			if _, _, err = ws.Read(r.Context()); err == nil {
				err = ws.Write(r.Context(), websocket.MessageText, []byte(failed))
			}
			if err != nil {
				t.Error(err)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		switch req.Model {
		case "truncated":
			fmt.Fprint(w, "data: "+`{"type":"response.created",`+"\ndata: "+`"response":{"usage":{"input_tokens":6000}}}`+"\n\n")
		case "failed":
			fmt.Fprint(w, "data: "+failed+"\n\ndata: [DONE]\n\n")
		}
	}))
	defer up.Close()
	gw := embeddedTestGateway(t, up)
	pm, traffic := gw.policies, gw.telemetry
	front := httptest.NewServer(gw)
	defer front.Close()
	headers := http.Header{"Authorization": {"Bearer synthetic"}, "X-Conduit-Session": {"private-session"}, "Session_id": {"private-session"}}
	for _, model := range []string{"truncated", "failed", "socket"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		body := fmt.Sprintf(`{"model":%q,"type":"response.create","input":[],"stream":true}`, model)
		_, _, before := pm.Snapshot()
		var data []byte
		if model == "socket" {
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: headers.Clone()})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			if err = ws.Write(ctx, websocket.MessageText, []byte(body)); err != nil {
				t.Fatal(err)
			}
			_, data, err = ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// An error ends this connection after the turn has been settled.
			if _, _, err = ws.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("unexpected socket end: %v", err)
			}
		} else {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, front.URL+"/v1/responses", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header = headers.Clone()
			resp, err := front.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			if (err != nil) != (model == "truncated") {
				t.Fatalf("%s read error: %v", model, err)
			}
		}
		_, _, after := pm.Snapshot()
		spent := after.Clients["app"].Tokens - before.Clients["app"].Tokens
		r := traffic.Records()[0]
		if r.Model != model || r.ThreadKey != "" || r.Attempts != 0 || len(r.RouteAttempts) != 0 || pm.ActiveRequests() != 0 {
			t.Fatalf("unexpected gateway record %+v", r)
		}
		if model == "truncated" {
			if r.Status != "aborted" || spent != 6000 {
				t.Fatalf("lost partial overage: %+v, charged %d", r, spent)
			}
			continue
		}
		active, _, _, _ := gw.cooldowns.Active(model)
		if r.Status != "failed" || r.Reason != "rate-limit" || !active || spent <= 3 || bytes.Contains(data, []byte("private-")) || !bytes.Contains(data, []byte("response.failed")) {
			t.Fatalf("wrong terminal outcome: %+v, charged %d, cooldown %v, body %s", r, spent, active, data)
		}
	}
}

func TestEmbeddedRequestSizeParity(t *testing.T) {
	for _, socket := range []bool{false, true} {
		var client *policy.Client
		if !socket {
			client = &policy.Client{TokensPerDay: 100000}
		}
		for _, raw := range []string{
			`{"model":"test","input":"<div> & <p>"}`,
			` { "model" : "test", "type": "response.create", "input": [ { "text": "a > b" } ], "service_tier": "fast" } `,
		} {
			body, turn, err := embeddedRequest([]byte(raw), "test", "responses", client, socket)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(raw), &fields); err != nil {
				t.Fatal(err)
			}
			if fields["service_tier"] != nil {
				fields["service_tier"] = json.RawMessage(`"priority"`)
				if turn.Tier != "priority" || !bytes.Contains(body, []byte(`"service_tier":"priority"`)) {
					t.Fatal("normalized tier absent from turn or request")
				}
			}
			want, err := json.Marshal(fields)
			if err != nil || len(body) != len(want) || client.TokenReserve(len(body)) != client.TokenReserve(len(want)) {
				t.Fatalf("socket=%t, normalized bytes=%d want %d", socket, len(body), len(want))
			}
		}
	}
}

func TestSocketReplayThresholdUsesEncodedSize(t *testing.T) {
	const prefix = `{"type":"response.create","model":"test","input":"<`
	const suffix = `"}`
	// Escaping the literal less-than sign takes the frame exactly to the
	// replay threshold, even though the incoming frame is five bytes smaller.
	raw := []byte(prefix + strings.Repeat("x", replay.Threshold-len(prefix)-len(suffix)-5) + suffix)
	body, _, err := embeddedRequest(raw, "test", "responses", nil, true)
	if err != nil || len(body) != replay.Threshold {
		t.Fatalf("normalized size=%d err=%v", len(body), err)
	}
}

func TestEmbeddedSocketInterruptTelemetry(t *testing.T) {
	const created = `{"type":"response.created","response":{"id":"resp_busy"}}`
	const interrupt = `{"type":"response.interrupt","response_id":"resp_busy"}`
	const accepted = `{"type":"response.interrupt.accepted","response_id":"resp_busy"}`
	const stopped = `{"type":"response.incomplete","response":{"id":"resp_busy","status":"incomplete","incomplete_details":{"reason":"interrupted"},"error":null,"output":[],"usage":{"input_tokens":2,"output_tokens":1}}}`
	const completed = `{"type":"response.completed","response":{"id":"resp_busy","status":"completed","output":[]}}`
	const wrongAck = `{"type":"response.interrupt.accepted","response_id":"resp_other"}`
	for _, tc := range []struct {
		name                   string
		replay                 bool
		request, ack, terminal string
		status, reason, code   string
	}{
		{"requested", false, interrupt, accepted, stopped, "aborted", "aborted", "interrupted"},
		{"terminal only", false, `{"type":"response.interrupt"}`, "", stopped, "aborted", "aborted", "interrupted"},
		{"unrequested", false, "", "", stopped, "failed", "upstream", "interrupted"},
		{"wrong acknowledgment", false, interrupt, wrongAck, stopped, "failed", "upstream", "interrupted"},
		{"wrong response", false, interrupt, accepted, strings.Replace(stopped, "resp_busy", "resp_other", 1), "failed", "upstream", "interrupted"},
		{"missing id", false, interrupt, accepted, strings.Replace(stopped, `"id":"resp_busy",`, "", 1), "failed", "upstream", "interrupted"},
		{"duplicate id", false, interrupt, accepted, strings.Replace(stopped, `"id":`, `"id":"resp_other","id":`, 1), "failed", "upstream", "interrupted"},
		{"output limit", false, interrupt, accepted, strings.Replace(stopped, "interrupted", "max_output_tokens", 1), "failed", "upstream", "max_output_tokens"},
		{"unknown reason", false, interrupt, accepted, strings.Replace(stopped, "interrupted", "private", 1), "failed", "upstream", "incomplete"},
		{"provider error", false, interrupt, accepted, strings.Replace(stopped, "null", `{"code":"rate_limit_exceeded"}`, 1), "failed", "rate-limit", "interrupted"},
		{"failed event", false, interrupt, accepted, strings.Replace(stopped, "response.incomplete", "response.failed", 1), "failed", "upstream", "interrupted"},
		{"lost socket", false, interrupt, accepted, "", "failed", "upstream", "upstream_websocket_lost"},
		{"completed", false, interrupt, "", completed, "success", "none", ""},
		{"HTTP replay", true, interrupt, accepted, "", "aborted", "aborted", "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.replay {
					if r.Method != http.MethodPost {
						t.Errorf("expected HTTP replay, got %s", r.Method)
						return
					}
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: %s\n\n", created)
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-ctx.Done():
						t.Error("HTTP replay was not canceled")
					}
					return
				}
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer ws.CloseNow()
				if _, _, err := ws.Read(ctx); err != nil {
					t.Error(err)
					return
				}
				if err := ws.Write(ctx, websocket.MessageText, []byte(created)); err != nil {
					t.Error(err)
					return
				}
				if tc.request != "" {
					if _, b, err := ws.Read(ctx); err != nil || string(b) != interrupt {
						t.Errorf("upstream interrupt: %s, %v", b, err)
						return
					}
				}
				for _, event := range []string{tc.ack, tc.terminal} {
					if event == "" {
						continue
					}
					if err := ws.Write(ctx, websocket.MessageText, []byte(event)); err != nil {
						t.Error(err)
						return
					}
				}
			}))
			defer up.Close()
			gw := embeddedTestGateway(t, up)
			done := make(chan struct{})
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				gw.ServeHTTP(w, r)
			}))
			defer front.Close()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer synthetic"}}})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			write := func(frame string) {
				t.Helper()
				if err := ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(kind string) {
				t.Helper()
				_, b, err := ws.Read(ctx)
				var event struct{ Type string }
				if err != nil || json.Unmarshal(b, &event) != nil || event.Type != kind || bytes.Contains(b, []byte("private")) {
					t.Fatalf("want %s, got %s, %v", kind, b, err)
				}
			}
			const prefix = `{"type":"response.create","model":"test","input":"`
			const suffix = `"}`
			var input string
			if tc.replay {
				input = strings.Repeat("x", replay.Threshold-len(prefix)-len(suffix))
			}
			write(prefix + input + suffix)
			expect("response.created")
			if tc.request != "" {
				write(tc.request)
			}
			if tc.ack != "" {
				expect("response.interrupt.accepted")
			}
			switch {
			case tc.terminal == completed:
				expect("response.completed")
			case tc.terminal == "" && !tc.replay:
				expect("error")
			default:
				expect("response.incomplete")
			}
			ws.CloseNow()
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("gateway did not settle turn")
			}
			records := gw.telemetry.Records()
			if len(records) != 1 {
				t.Fatalf("got %d records, want one", len(records))
			}
			rec := records[0]
			if rec.Status != tc.status || rec.Reason != tc.reason || rec.ErrorCode != tc.code || rec.HTTPStatus != 0 {
				t.Fatalf("wrong interrupt outcome: %+v", rec)
			}
			if tc.terminal == stopped {
				_, _, ledger := gw.policies.Snapshot()
				if rec.InputTokens == nil || *rec.InputTokens != 2 || rec.OutputTokens == nil || *rec.OutputTokens != 1 || ledger.Clients["app"].Tokens <= 3 {
					t.Fatalf("lost usage or refunded an incomplete turn: %+v, %+v", rec, ledger.Clients["app"])
				}
			}
		})
	}
}
