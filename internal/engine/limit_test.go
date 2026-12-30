package engine_test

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
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/telemetry"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const usageLimit = `{"type":"error","status":429,"error":{"type":"usage_limit_reached","message":"secret-provider-marker","resets_in_seconds":7200}}`

// Each case has its own accounts, because a limit takes one out for hours. The
// first account answers a turn, then does this with the follow-up.
var limitCases = []struct {
	name   string
	alone  bool // no second account has this model
	large  bool // the conversation is too large for a socket and goes over HTTP
	events []string
	ends   string // the code of the last event the client sees
	apart  bool   // has a check of its own
}{
	{name: "refused", events: []string{usageLimit}, ends: "previous_response_not_found"},
	{name: "refused-after-a-reading", events: []string{`{"type":"codex.rate_limits","rate_limits":{}}`, usageLimit}, ends: "previous_response_not_found"},
	{name: "refused-over-http", large: true, events: []string{usageLimit}, ends: "previous_response_not_found"},
	{name: "no-other-account", alone: true, events: []string{usageLimit}, ends: "rate_limit_exceeded"},
	{name: "other-provider-only", alone: true, events: []string{usageLimit}, ends: "rate_limit_exceeded"},
	{name: "started", events: []string{`{"type":"response.created","response":{"id":"resp_two","output":[]}}`, usageLimit}},
	{name: "answering", events: []string{
		`{"type":"response.created","response":{"id":"resp_two","output":[]}}`,
		`{"type":"response.output_text.delta","delta":"partial"}`, usageLimit,
	}},
	{name: "output-without-a-start", events: []string{`{"type":"response.output_text.delta","delta":"partial"}`, usageLimit}},
	{name: "expired-connection", events: []string{`{"type":"error","status":429,"error":{"code":"websocket_connection_limit_reached","message":"secret-provider-marker"}}`}},
	{name: "dropped"},
	{name: "two-conversations", events: []string{usageLimit}, apart: true},
}

func limitModel(name string) string { return "gpt-limit-" + name }

type limitTurn struct {
	http, second, delta, full bool
}

func limitFixture(t *testing.T) (keys []sdk.CodexKey, elsewhere sdk.OpenAICompatibility, seen chan limitTurn) {
	t.Helper()
	seen = make(chan limitTurn, 8)
	for _, tc := range limitCases {
		first := "synthetic-" + tc.name
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			second := r.Header.Get("Authorization") == "Bearer "+first+"-second"
			if !second && r.Header.Get("Authorization") != "Bearer "+first {
				t.Error("unexpected credential")
				return
			}
			start := []string{
				`{"type":"response.created","response":{"id":"resp_one","output":[]}}`,
				`{"type":"response.completed","response":{"id":"resp_one","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`,
			}
			if r.Header.Get("Upgrade") == "" {
				data, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				seen <- limitTurn{http: true, second: second}
				if bytes.Contains(data, []byte("follow-up")) {
					w.WriteHeader(http.StatusTooManyRequests)
					io.WriteString(w, tc.events[0])
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", start[0], start[1])
				return
			}
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			conn.SetReadLimit(1 << 20)
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				delta := bytes.Contains(data, []byte(`"previous_response_id"`))
				seen <- limitTurn{second: second, delta: delta, full: bytes.Contains(data, []byte("first-answer"))}
				events := start
				if delta {
					events = tc.events
				}
				for _, event := range events {
					if conn.Write(r.Context(), websocket.MessageText, []byte(event)) != nil {
						return
					}
				}
				if len(events) == 0 {
					return
				}
			}
		}))
		t.Cleanup(srv.Close)
		key := sdk.CodexKey{APIKey: first, BaseURL: srv.URL, ProxyURL: "direct", Websockets: true, Priority: 10}
		if err := json.Unmarshal(fmt.Appendf(nil, `{"models":[{"name":%[1]q,"alias":%[1]q}]}`, limitModel(tc.name)), &key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
		if !tc.alone {
			key.APIKey, key.Priority = first+"-second", 1
			keys = append(keys, key)
		}
	}
	// The engine sees an account that has the model. The client may not use it.
	elsewhere = sdk.OpenAICompatibility{
		Name: "elsewhere", BaseURL: "http://127.0.0.1:1/v1", APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: "synthetic", ProxyURL: "direct"}},
		Models: []sdk.OpenAICompatibilityModel{{Name: limitModel("other-provider-only"), Alias: limitModel("other-provider-only")}},
	}
	return keys, elsewhere, seen
}

// An account that runs out between two turns must not strand the conversation.
// The client may only be asked to send it again when nothing can have run.
func checkLimits(t *testing.T, base string, seen <-chan limitTurn, traffic *telemetry.Store, cooldowns *proxy.CooldownTracker) {
	for _, tc := range limitCases {
		if tc.apart {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			wait := 10 * time.Second
			if tc.large {
				wait = time.Minute // 17 MiB, with the race detector, on a small machine
			}
			ctx, cancel := context.WithTimeout(t.Context(), wait)
			defer cancel()
			defer func() {
				for t.Failed() && len(seen) > 0 {
					<-seen // The next case counts its own.
				}
			}()
			model, before := limitModel(tc.name), len(traffic.Records())
			ws := dialSocket(t, base, "limit-key", "")
			initial := "initial"
			if tc.large {
				initial = strings.Repeat("a", 17<<20)
			}
			sendTurn(t, ws, fmt.Appendf(nil, `{"type":"response.create","model":%q,"input":[{"role":"user","content":%q}]}`, model, initial))
			if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"type":"response.create","model":%q,"previous_response_id":"resp_one","input":[{"role":"user","content":"follow-up"}]}`, model)); err != nil {
				t.Fatal(err)
			}
			var last struct {
				Type   string
				Status int
				Error  struct{ Code, Param, Message string }
			}
			for last.Type != "error" && last.Type != "response.failed" {
				_, data, err := ws.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if json.Unmarshal(data, &last) != nil || bytes.Contains(data, []byte("secret-provider-marker")) {
					t.Fatalf("unexpected event %s", data)
				}
			}
			rec := awaitRecords(t, traffic, before+2)[0]
			if a, b := <-seen, <-seen; a != (limitTurn{http: tc.large}) || b != (limitTurn{http: tc.large, delta: !tc.large}) {
				t.Fatalf("unexpected dispatches %+v %+v", a, b)
			}
			held, _, _, _ := cooldowns.Active(model)
			switch tc.ends {
			case "previous_response_not_found":
				if last.Error.Code != tc.ends || last.Status != 409 || last.Error.Param != "previous_response_id" || held {
					t.Fatalf("no request for the full conversation: %+v, held %v", last, held)
				}
				if rec.Status != "failed" || rec.HTTPStatus != 429 || rec.Reason != "rate-limit" || rec.ErrorCode != "rate_limit_exceeded" || rec.Recovery != "requested" || rec.Attempts != 1 {
					t.Fatalf("wrong record %+v", rec)
				}
				sendTurn(t, ws, fmt.Appendf(nil, `{"type":"response.create","model":%q,"input":[{"role":"user","content":"initial"},{"role":"assistant","content":"first-answer"},{"role":"user","content":"follow-up"}]}`, model))
				if got := <-seen; got != (limitTurn{second: true, full: true}) {
					t.Fatalf("replacement went to %+v", got)
				}
				if next := awaitRecords(t, traffic, before+3)[0]; next.Status != "success" || next.Recovery != "succeeded" || next.Attempts != 1 || next.Account == rec.Account {
					t.Fatalf("replacement %+v", next)
				}
			case "rate_limit_exceeded":
				if last.Error.Code != tc.ends || last.Status != 429 || strings.Contains(last.Error.Message, "unknown") || !held {
					t.Fatalf("the limit was not reported: %+v, held %v", last, held)
				}
				if rec.HTTPStatus != 429 || rec.Reason != "rate-limit" || rec.Recovery != "" || rec.Attempts != 1 {
					t.Fatalf("wrong record %+v", rec)
				}
			default:
				if last.Error.Code == "previous_response_not_found" || rec.Recovery != "" || rec.Attempts != 1 {
					t.Fatalf("asked to pay twice: %+v %+v", last, rec)
				}
			}
			ws.CloseNow()
			if len(seen) != 0 {
				t.Fatalf("extra dispatch %+v", <-seen)
			}
		})
	}
}

// Conduit uses one account first, so several conversations sit on it when it runs out. The
// first one hears the limit from the provider. The others are not sent there any more.
func checkTwoConversations(t *testing.T, base string, seen <-chan limitTurn, traffic *telemetry.Store) {
	model := limitModel("two-conversations")
	turn := func(ws *websocket.Conn, want limitTurn) {
		t.Helper()
		before := len(traffic.Records())
		sendTurn(t, ws, fmt.Appendf(nil, `{"type":"response.create","model":%q,"input":[{"role":"user","content":"initial"},{"role":"assistant","content":"first-answer"}]}`, model))
		awaitRecords(t, traffic, before+1)
		if got := <-seen; got != want {
			t.Fatalf("sent as %+v, want %+v", got, want)
		}
	}
	sockets := []*websocket.Conn{dialSocket(t, base, "limit-key", ""), dialSocket(t, base, "limit-key", "")}
	for _, ws := range sockets {
		defer ws.CloseNow()
		turn(ws, limitTurn{full: true})
	}
	for i, ws := range sockets {
		before := len(traffic.Records())
		askedAgain(t, ws, model)
		rec := awaitRecords(t, traffic, before+1)[0]
		if i == 0 {
			if got := <-seen; got != (limitTurn{delta: true}) || rec.Attempts != 1 {
				t.Fatalf("the first conversation was sent as %+v: %+v", got, rec)
			}
		} else if len(seen) != 0 || rec.Status != "refused" || rec.Attempts != 0 || rec.HTTPStatus != 409 || rec.Recovery != "requested" {
			t.Fatalf("the second conversation, %d more dispatches: %+v", len(seen), rec)
		}
		turn(ws, limitTurn{second: true, full: true})
	}
}

// askedAgain sends a follow-up that must be answered with a request for the whole conversation.
func askedAgain(t *testing.T, ws *websocket.Conn, model string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"type":"response.create","model":%q,"previous_response_id":"resp_one","input":[{"role":"user","content":"follow-up"}]}`, model)); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	var got struct {
		Status int
		Error  struct{ Code string }
	}
	if err != nil || json.Unmarshal(data, &got) != nil || got.Status != 409 || got.Error.Code != "previous_response_not_found" {
		t.Fatalf("not asked for the whole conversation: %s %v", data, err)
	}
}
