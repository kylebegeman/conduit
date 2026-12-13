package engine_test

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	alternate  bool
	priority   bool
	history    bool
	answer     bool
	followup   bool
	previousID bool
}

func codexFixture(t *testing.T, model string) ([]sdk.CodexKey, <-chan turn) {
	t.Helper()
	seen := make(chan turn, 4)
	key := "synthetic-" + model
	capture := func(body []byte, ws, alternate bool) {
		got := turn{
			websocket:  ws,
			alternate:  alternate,
			priority:   bytes.Contains(body, []byte(`"service_tier":"priority"`)),
			history:    len(body) >= 16<<20 && bytes.Contains(body, []byte("history-end")),
			answer:     bytes.Contains(body, []byte("first-answer")),
			followup:   bytes.Contains(body, []byte("follow-up")),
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
			for {
				_, data, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				capture(data, true, alternate)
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
		capture(data, false, alternate)
		if !alternate {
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
	check(turn{websocket: true, previousID: true, followup: true})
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
