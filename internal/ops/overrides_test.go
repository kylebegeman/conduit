package ops

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

type overridesFixture struct {
	t      *testing.T
	server *Server
	now    time.Time
}

func newOverridesFixture(t *testing.T) *overridesFixture {
	t.Helper()
	f := &overridesFixture{t: t, now: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	f.server = NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return f.now }})
	return f
}

func (f *overridesFixture) post(body map[string]any) (int, map[string]any) {
	f.t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/v1/overrides", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conduit-CSRF", f.server.csrfToken)
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (f *overridesFixture) accounts() map[string]pool.AccountStatus {
	f.t.Helper()
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil))
	var payload struct {
		Pool      pool.PoolSnapshot `json:"pool"`
		Overrides []pool.Override   `json:"overrides"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		f.t.Fatalf("decode dashboard: %v", err)
	}
	out := map[string]pool.AccountStatus{}
	for _, a := range payload.Pool.Accounts {
		out[a.ID] = a
	}
	return out
}

func TestOverridesEndpointPinsByEmailAndReverts(t *testing.T) {
	f := newOverridesFixture(t)

	// The request from the Switchboard thread: one Codex account, credits allowed, easy to undo.
	code, out := f.post(map[string]any{"op": "pin", "account": "PROMAX@example.test", "allowCredits": true, "minutes": 120})
	if code != http.StatusOK || out["changed"] != true {
		t.Fatalf("pin: %d %v", code, out)
	}
	got := f.accounts()
	if m := got["codex-promax.json"].Manual; m == nil || m.Kind != "pinned" || !m.AllowCredits || m.Until == "" {
		t.Fatalf("pinned account: %+v", got["codex-promax.json"].Manual)
	}
	for _, id := range []string{"codex-pro.json", "codex-credits.json"} {
		a := got[id]
		if a.Manual == nil || a.Manual.Kind != "sidelined" || len(a.ExcludedModels) != 1 || a.ExcludedModels[0] != "*" {
			t.Errorf("%s should be set aside: %+v %v", id, a.Manual, a.ExcludedModels)
		}
	}
	if got["claude-studio.json"].Manual != nil {
		t.Error("a codex pin must not touch claude")
	}

	// The rule ends by itself.
	f.now = f.now.Add(121 * time.Minute)
	if m := f.accounts()["codex-pro.json"].Manual; m != nil {
		t.Errorf("after the pin's time is up the account should be back: %+v", m)
	}
	f.now = f.now.Add(-121 * time.Minute)

	// One call back to automatic.
	code, out = f.post(map[string]any{"op": "clear"})
	if code != http.StatusOK || out["changed"] != true {
		t.Fatalf("clear: %d %v", code, out)
	}
	for id, a := range f.accounts() {
		if a.Manual != nil {
			t.Errorf("%s still carries a manual rule after clear", id)
		}
	}
}

func TestOverridesEndpointPauseResumeAndErrors(t *testing.T) {
	f := newOverridesFixture(t)

	if code, _ := f.post(map[string]any{"op": "pause", "account": "Claude · Work"}); code != http.StatusOK {
		t.Fatalf("pause by display name: %d", code)
	}
	if m := f.accounts()["claude-work.json"].Manual; m == nil || m.Kind != "paused" {
		t.Fatalf("paused account: %+v", m)
	}
	if code, _ := f.post(map[string]any{"op": "resume", "account": "claude-work.json"}); code != http.StatusOK {
		t.Fatalf("resume: %d", code)
	}
	if m := f.accounts()["claude-work.json"].Manual; m != nil {
		t.Fatalf("resumed account still paused: %+v", m)
	}

	for name, tc := range map[string]struct {
		body map[string]any
		want int
	}{
		"unknown account":        {map[string]any{"op": "pin", "account": "nobody@example.test"}, http.StatusNotFound},
		"unknown op":             {map[string]any{"op": "boost", "account": "claude-work.json"}, http.StatusBadRequest},
		"resume when not paused": {map[string]any{"op": "resume", "account": "claude-work.json"}, http.StatusConflict},
		"too long":               {map[string]any{"op": "pause", "account": "claude-work.json", "minutes": maxOverrideMinutes + 1}, http.StatusBadRequest},
	} {
		if code, out := f.post(tc.body); code != tc.want {
			t.Errorf("%s: got %d %v, want %d", name, code, out, tc.want)
		}
	}

	// Without the CSRF token nothing changes.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/v1/overrides", bytes.NewReader([]byte(`{"op":"clear"}`)))
	rec := httptest.NewRecorder()
	f.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a request without the token must be refused, got %d", rec.Code)
	}
}

func TestCreditEditKeepsPinDeadlineAndCannotReviveExpiredRule(t *testing.T) {
	f := newOverridesFixture(t)
	const id = "codex-promax.json"
	if code, out := f.post(map[string]any{"op": "pin", "account": id, "minutes": 1}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	pin := f.server.currentOverrides()[0]
	f.now = f.now.Add(45 * time.Second)
	edit := map[string]any{"op": "credits", "account": id, "expectedUntil": pin.Until, "allowCredits": true}
	if code, out := f.post(edit); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	pin.AllowCredits = true
	if got := f.server.currentOverrides()[0]; got != pin {
		t.Fatalf("pin changed %+v", got)
	}
	f.now = f.now.Add(15 * time.Second)
	if code, _ := f.post(edit); code != 409 || len(f.server.currentOverrides()) != 0 {
		t.Fatal("expired pin revived")
	}
}
