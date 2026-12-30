package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/pool"
)

// readingGateway has one account per provider. usage is the provider's answer to a check.
func readingGateway(t *testing.T, usage *atomic.Value, clock func() time.Time) (gw *Server, reads, sent *atomic.Int32) {
	t.Helper()
	reads, sent = &atomic.Int32{}, &atomic.Int32{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"x","provider":"codex","auth_index":"x"},{"name":"c","provider":"claude","auth_index":"c"},{"name":"g","provider":"antigravity","auth_index":"g"}]}`)
		case "/v8/management/credentials/models":
			io.WriteString(w, `{"models":[{"id":"`+map[string]string{"x": "gpt-test", "c": "claude-opus-5-5", "g": "gemini-test"}[r.URL.Query().Get("name")]+`"}]}`)
		case "/v8/management/requests/api-call":
			reads.Add(1)
			io.WriteString(w, usage.Load().(string))
		default:
			sent.Add(1)
			io.WriteString(w, `{"id":"r","status":"completed","output":[]}`)
		}
	}))
	t.Cleanup(up.Close)
	gw = embeddedTestGateway(t, up)
	gw.pool = pool.NewController(pool.NewManagementClient(up.URL, "fixture", up.Client()), pool.DefaultPolicySettings(), "", false, nil, clock)
	gw.pool.EnableEmbeddedDispatch()
	return gw, reads, sent
}

func TestAMissingReadingIsNoPermissionProblem(t *testing.T) {
	var usage atomic.Value
	usage.Store(`{"status_code":429,"header":{"Retry-After":["660"]}}`)
	gw, reads, sent := readingGateway(t, &usage, nil)
	if err := gw.pool.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	checked := reads.Load()
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer synthetic")
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		return w
	}
	const message = "Conduit is waiting for a usage check of the accounts behind this model. Retry after "
	for path, body := range map[string]string{
		"/v1/responses":        `{"model":"gpt-test","input":[]}`,
		"/v1/chat/completions": `{"model":"gpt-test","messages":[]}`,
		"/v1/messages":         `{"model":"claude-opus-5-5","max_tokens":9,"messages":[]}`,
		"/v1beta/models/gemini-test:generateContent": `{"contents":[]}`,
	} {
		w := post(path, body)
		var got struct {
			Error struct {
				Code          any
				Type, Message string
				Retry         int `json:"retry_after_secs"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 503 || !strings.HasPrefix(got.Error.Message, message) || got.Error.Retry < 650 || got.Error.Retry > 660 || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
		switch path {
		case "/v1/messages":
			if got.Error.Type != "overloaded_error" {
				t.Errorf("Claude clients retry an overload: %s", w.Body)
			}
		case "/v1/responses", "/v1/chat/completions":
			if got.Error.Code != usageCheckPending {
				t.Errorf("%s: code %v", path, got.Error.Code)
			}
		}
		if r := gw.telemetry.Records()[0]; r.Status != "refused" || r.HTTPStatus != 503 || r.ErrorCode != usageCheckPending || r.Attempts != 0 {
			t.Errorf("%s recorded %+v", path, r)
		}
	}

	front := httptest.NewServer(gw)
	defer front.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer synthetic"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"gpt-test","input":[]}`)); err != nil {
		t.Fatal(err)
	}
	_, event, err := ws.Read(ctx)
	var got struct {
		Status  int
		Headers map[string]string
		Error   struct{ Type, Code, Message string }
	}
	if err != nil || json.Unmarshal(event, &got) != nil || got.Status != 503 || got.Headers["Retry-After"] == "" || got.Error.Code != usageCheckPending || got.Error.Type != "overloaded_error" || !strings.HasPrefix(got.Error.Message, message) {
		t.Errorf("socket: %s %v", event, err)
	}

	// Nothing was sent, charged or put on hold, and nobody asked the provider again too soon.
	_, _, ledger := gw.policies.Snapshot()
	if c := ledger.Clients["app"]; c.Requests != 0 || c.Tokens != 0 || c.ReservedTokens != 0 || sent.Load() != 0 || reads.Load() != checked || gw.cooldowns.ActiveCount() != 0 {
		t.Errorf("charged %+v, sent %d, %d more reads, %d holds", c, sent.Load(), reads.Load()-checked, gw.cooldowns.ActiveCount())
	}
	// A model on hold says so at once, and a rule is still a refusal of the engine's.
	gw.cooldowns.Record("gpt-test", "", time.Minute, "test")
	if w := post("/v1/responses", `{"model":"gpt-test","input":[]}`); w.Code != 429 {
		t.Errorf("on hold: %d %s", w.Code, w.Body)
	}
	gw.pool.SetOverrides([]pool.Override{{Kind: pool.OverridePause, Provider: pool.ProviderClaude, Account: "c"}})
	if post("/v1/messages", `{"model":"claude-opus-5-5","max_tokens":9,"messages":[]}`); sent.Load() != 1 {
		t.Error("a paused account was taken for one that waits for a reading")
	}
}

func TestARequestGetsTheReadingItNeeds(t *testing.T) {
	var usage atomic.Value
	usage.Store(`{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}}`)
	var asleep atomic.Int64
	gw, reads, sent := readingGateway(t, &usage, func() time.Time { return time.Now().Add(time.Duration(asleep.Load())) })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); gw.pool.Run(ctx) }()
	defer func() { cancel(); <-done }()
	if !gw.pool.WaitForInitialCheck(t.Context()) {
		t.Fatal("no first reading")
	}
	before := reads.Load()
	asleep.Store(int64(8 * time.Hour))
	r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gpt-test","input":[]}`))
	r.Header.Set("Authorization", "Bearer synthetic")
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, r)
	if w.Code != 200 || sent.Load() != 1 || reads.Load() == before {
		t.Errorf("after a night asleep: %d %s, sent %d after %d reads", w.Code, w.Body, sent.Load(), reads.Load()-before)
	}
}
