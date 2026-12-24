package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/ui"
)

const codexRedirect = "http://localhost:1455/auth/callback"

// signInFixture is a control server in front of a pretend engine, with the receiver's
// port replaced by an ephemeral one.
type signInFixture struct {
	*Server
	t         *testing.T
	opened    []net.Listener
	busy      bool
	callbacks atomic.Int32
	done      atomic.Bool
	files     string // the engine's saved sign-ins
	outcome   string // the engine's status reply once the redirect has arrived
}

func newSignInFixture(t *testing.T) *signInFixture {
	f := &signInFixture{t: t, outcome: `{"status":"error","error":"Failed to exchange authorization code: private provider detail"}`}
	attempts := 0
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/v8/management") {
		case "/oauth/auth-url":
			attempts++
			state := "attempt-" + string(rune('0'+attempts))
			target := "https://example.test/authorize?state=" + state
			if r.URL.Query().Get("provider") == "xai" {
				_, _ = io.WriteString(w, `{"status":"ok","url":"https://example.test/device","state":"`+state+`","user_code":"ABCD-1234","expires_in":1800}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"ok","url":"`+target+`&redirect_uri=http%3A%2F%2Flocalhost%3A1455%2Fauth%2Fcallback","state":"`+state+`"}`)
		case "/oauth/callback":
			f.callbacks.Add(1)
			f.done.Store(true)
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/oauth/status":
			if f.done.Load() {
				_, _ = io.WriteString(w, f.outcome)
				return
			}
			_, _ = io.WriteString(w, `{"status":"wait"}`)
		case "/oauth/session":
			_, _ = io.WriteString(w, `{"cancelled":true}`)
		default:
			files := f.files
			if files == "" {
				files = "[]"
			}
			_, _ = io.WriteString(w, `{"files":`+files+`}`)
		}
	}))
	t.Cleanup(engine.Close)
	mgmt := pool.NewManagementClient(engine.URL, "fixture", engine.Client())
	f.Server = NewServer(ServerOptions{Pool: pool.NewController(mgmt, pool.DefaultPolicySettings(), t.TempDir(), false, nil, nil)})
	f.signIns.listen = func(addr string) (net.Listener, error) {
		if addr != "127.0.0.1:1455" {
			t.Errorf("asked to listen on %s", addr)
		}
		if f.busy {
			return nil, errors.New("address in use")
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err == nil {
			f.opened = append(f.opened, ln)
		}
		return ln, err
	}
	t.Cleanup(f.Close)
	return f
}

func (f *signInFixture) connect(body map[string]any, remote string, header ...string) map[string]any {
	f.t.Helper()
	data, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/accounts/connect", bytes.NewReader(data))
	r.RemoteAddr = remote
	r.Header.Set("X-Conduit-CSRF", f.csrfToken)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	var out map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		f.t.Fatalf("connect %v = %d %s", body, w.Code, w.Body)
	}
	return out
}

// redirect plays the browser coming back from the provider.
func (f *signInFixture) redirect(ln net.Listener, query string) (int, string, http.Header) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 5*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ln.Addr().String()+"/auth/callback?"+query, nil)
	r.Host = "localhost:1455"
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(r)
	if err != nil {
		return 0, "", nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), resp.Header
}

const here, elsewhere = "127.0.0.1:50000", "192.0.2.7:50000"

func TestDashboardSignInReceivesTheRedirectOnThisComputerOnly(t *testing.T) {
	f := newSignInFixture(t)
	start := map[string]any{"action": "start", "provider": "codex", "receive": true}
	for name, got := range map[string]map[string]any{
		"another device":  f.connect(start, elsewhere),
		"through a proxy": f.connect(start, here, "X-Forwarded-For", "127.0.0.1"),
		"the CLI":         f.connect(map[string]any{"action": "start", "provider": "codex"}, here),
	} {
		if got["callback"] != callbackPaste || len(f.opened) != 0 {
			t.Errorf("%s: callback %v with %d ports open", name, got["callback"], len(f.opened))
		}
	}
	if got := f.connect(map[string]any{"action": "start", "provider": "xai", "receive": true}, here); got["callback"] != callbackDevice || got["userCode"] != "ABCD-1234" || got["lasts"] != 1800.0 || len(f.opened) != 0 {
		t.Errorf("device sign-in = %v with %d ports open", got, len(f.opened))
	}
	f.busy = true
	if got := f.connect(start, here); got["callback"] != callbackPaste {
		t.Errorf("a taken port was reported as %v", got["callback"])
	}
}

func TestDashboardSignInFinishesInTheBrowser(t *testing.T) {
	f := newSignInFixture(t)
	first := f.connect(map[string]any{"action": "start", "provider": "codex", "receive": true}, here)
	// Starting again takes over the port, and the abandoned page can no longer finish.
	second := f.connect(map[string]any{"action": "start", "provider": "codex", "receive": true}, here)
	if first["callback"] != callbackAutomatic || second["callback"] != callbackAutomatic || len(f.opened) != 2 {
		t.Fatalf("callbacks %v and %v with %d ports", first["callback"], second["callback"], len(f.opened))
	}
	if code, _, _ := f.redirect(f.opened[0], "code=one&state="+first["state"].(string)); code != 0 {
		t.Errorf("the replaced attempt still answered with %d", code)
	}
	live := f.opened[1]
	if code, _, _ := f.redirect(live, "code=stolen&state=someone-else"); code != http.StatusBadRequest || f.callbacks.Load() != 0 {
		t.Fatalf("a foreign redirect got %d and reached the engine %d times", code, f.callbacks.Load())
	}
	code, page, header := f.redirect(live, "code=one-time-code&state="+second["state"].(string))
	if code != http.StatusSeeOther || f.callbacks.Load() != 1 {
		t.Fatalf("redirect = %d, engine saw %d", code, f.callbacks.Load())
	}
	// The browser goes straight back to the dashboard it came from, without the code.
	if got := header.Get("Location"); got != "http://127.0.0.1/?connect=codex" || strings.Contains(page, "one-time-code") {
		t.Errorf("sent back to %q with %q", got, page)
	}
	if header.Get("Cache-Control") != "no-store" || header.Get("Referrer-Policy") != "no-referrer" || !strings.HasPrefix(header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("return headers: %v", header)
	}
	// The outcome gives the port back.
	got := f.connect(map[string]any{"action": "status", "state": second["state"]}, here)
	if got["status"] != "error" || got["reason"] != "exchange" || got["known"] != false {
		t.Fatalf("status = %v", got)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "private") {
		t.Fatalf("provider detail reached the page: %s", raw)
	}
	if code, _, _ := f.redirect(live, "code=again&state="+second["state"].(string)); code != 0 {
		t.Errorf("a finished sign-in still answers with %d", code)
	}
}

func TestSignInFinishesWithNobodyWatching(t *testing.T) {
	f := newSignInFixture(t)
	f.outcome = `{"status":"ok","account":"codex-work.json"}`
	f.files = `[{"name":"codex-work.json","auth_index":"1","provider":"codex","source":"file"}]`
	started := f.connect(map[string]any{"action": "start", "provider": "codex", "name": "Work", "receive": true}, here)
	if code, _, _ := f.redirect(f.opened[0], "code=one&state="+started["state"].(string)); code != http.StatusSeeOther {
		t.Fatalf("redirect = %d", code)
	}
	// No page polls. The server still finishes it, and gives the port back.
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.signIns.mu.Lock()
		open := len(f.signIns.open)
		f.signIns.mu.Unlock()
		if open == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the sign-in was never followed to its end")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := f.connect(map[string]any{"action": "status", "state": started["state"]}, here); got["account"] != "codex-work.json" || got["known"] != false {
		t.Fatalf("status = %v", got)
	}
	// The next collection pass publishes the account, under the name that was asked for.
	if err := f.pool.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if accounts := f.pool.Snapshot().Accounts; len(accounts) != 1 || accounts[0].DisplayName != "Work" {
		t.Fatalf("accounts after sign-in: %+v", accounts)
	}
	// Signing in again with the same provider login is not a second account, and it says so.
	f.done.Store(false)
	again := f.connect(map[string]any{"action": "start", "provider": "codex", "receive": true}, here)
	f.done.Store(true)
	if got := f.connect(map[string]any{"action": "status", "state": again["state"]}, here); got["account"] != "codex-work.json" || got["known"] != true {
		t.Fatalf("a repeated login = %v", got)
	}
	if got := f.pool.Snapshot().Accounts[0].DisplayName; got != "Work" {
		t.Fatalf("a repeated login renamed the account to %q", got)
	}
}

func TestLayoutSavesKeepWhatTheyLeaveOut(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true, UI: ui.NewManager(t.TempDir())})
	save := func(body string) (layout ui.LayoutConfig) {
		t.Helper()
		var out ui.OverrideBundle
		if err := json.Unmarshal(sendControl(t, s, "POST", "/api/ui/config", json.RawMessage(body), 200), &out); err != nil {
			t.Fatal(err)
		}
		return out.Layout
	}
	save(`{"layout":{"title":"Mine","view":"bars","showRemaining":false,"hiddenTabs":["activity"]}}`)
	got := save(`{"layout":{"accent":"cobalt"}}`)
	if got.Accent != "cobalt" || got.Title != "Mine" || got.View != "bars" || got.ShowRemaining || len(got.HiddenTabs) != 1 {
		t.Fatalf("a one-field save changed the rest: %+v", got)
	}
	if got := save(`{"themeCss":":root{}"}`); got.Title != "Mine" {
		t.Fatalf("saving a stylesheet changed the layout: %+v", got)
	}
	if got := save(`{"layout":{"showRemaining":true}}`); !got.ShowRemaining || got.Accent != "cobalt" {
		t.Fatalf("could not turn a choice back on: %+v", got)
	}
}

func TestPathsAreShownOnThisComputerOnly(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "someone")
	s := NewServer(ServerOptions{Demo: true, Command: folder + "/conduit", UI: ui.NewManager(folder + "/ui")})
	for remote, want := range map[string]bool{here: true, elsewhere: false} {
		for path, body := range map[string]string{"/api/dashboard": "", "/api/ui/config": "", "/api/ui/config?save": `{"layout":{}}`} {
			method := map[bool]string{true: "GET", false: "POST"}[body == ""]
			r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
			r.RemoteAddr = remote
			r.Header.Set("X-Conduit-CSRF", s.csrfToken)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if got := strings.Contains(w.Body.String(), folder); w.Code != 200 || got != want {
				t.Errorf("%s %s from %s: %d, and a path is shown: %v", method, path, remote, w.Code, got)
			}
		}
	}
}

func TestCancelledSignInClosesItsPort(t *testing.T) {
	f := newSignInFixture(t)
	got := f.connect(map[string]any{"action": "start", "provider": "codex", "receive": true}, here)
	f.connect(map[string]any{"action": "cancel", "state": got["state"]}, here)
	if code, _, _ := f.redirect(f.opened[0], "code=late&state="+got["state"].(string)); code != 0 || f.callbacks.Load() != 0 {
		t.Errorf("a cancelled sign-in answered with %d", code)
	}
}

func TestDemoFirstRun(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	s := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
	dashboard := func(scenario string) (d dashboardResponse) {
		t.Helper()
		if err := json.Unmarshal(sendControl(t, s, "GET", "/api/dashboard?scenario="+scenario, nil, 200), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	connect := func(scenario, provider string) string {
		t.Helper()
		path := "/api/accounts/connect?scenario=" + scenario
		var out struct{ State, Callback, Status, Account string }
		send := func(body map[string]string) {
			t.Helper()
			if err := json.Unmarshal(sendControl(t, s, "POST", path, body, 200), &out); err != nil {
				t.Fatal(err)
			}
		}
		send(map[string]string{"action": "start", "provider": provider})
		if out.Callback != callbackDemo {
			t.Fatalf("demo callback %q", out.Callback)
		}
		send(map[string]string{"action": "status", "state": out.State})
		if out.Status != "wait" {
			t.Fatalf("finished before it was approved: %q", out.Status)
		}
		send(map[string]string{"action": "callback", "state": out.State})
		now = now.Add(2 * time.Second)
		for range 2 { // A repeated poll must not connect a second account.
			send(map[string]string{"action": "status", "state": out.State})
		}
		if out.Status != "completed" || out.Account == "" {
			t.Fatalf("demo sign-in ended with %+v", out)
		}
		return out.Account
	}

	if d := dashboard("empty"); len(d.Pool.Accounts) != 0 || len(d.Ledger.Clients) != 0 {
		t.Fatalf("an empty pool shows %d accounts and %d busy clients", len(d.Pool.Accounts), len(d.Ledger.Clients))
	}
	for i, tc := range []struct{ provider, want string }{
		{"codex", "codex-promax.json"}, {"antigravity", "antigravity-main.json"}, {"codex", "codex-pro.json"}, {"antigravity", "antigravity-02.json"},
	} {
		if got := connect("empty", tc.provider); got != tc.want {
			t.Errorf("connected %s, want %s", got, tc.want)
		}
		if d := dashboard("empty"); len(d.Pool.Accounts) != i+1 || len(d.Availability) == 0 {
			t.Errorf("after %d sign-ins the pool has %d accounts and %d models", i+1, len(d.Pool.Accounts), len(d.Availability))
		}
	}
	if got := connect("healthy", "xai"); got != "xai-02.json" || len(dashboard("healthy").Pool.Accounts) != 9 {
		t.Errorf("a full pool did not grow by one: %s", got)
	}
	now = now.Add(demoFirstRequest)
	var traffic struct {
		Records []struct{ Model, Status string }
	}
	if err := json.Unmarshal(sendControl(t, s, "GET", "/api/traffic?scenario=empty", nil, 200), &traffic); err != nil || len(traffic.Records) != 1 || traffic.Records[0].Status != "success" {
		t.Errorf("no first request: %+v %v", traffic, err)
	}
	sendControl(t, s, "POST", "/api/accounts/connect", map[string]string{"action": "start", "provider": "nobody"}, 400)
	sendControl(t, s, "POST", "/api/accounts/connect", map[string]string{"action": "status", "state": "demo-unknown"}, 400)

	// Left open for hours, the sample readings stay recent enough to count.
	now = now.Add(5 * time.Hour)
	at, err := time.Parse(time.RFC3339, *dashboard("healthy").Pool.Accounts[0].UsageAt)
	if err != nil || now.Sub(at) > 15*time.Minute {
		t.Errorf("the demo's reading is %s old", now.Sub(at))
	}
}
