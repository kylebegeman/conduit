package proxy

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/router"
)

// The sentences a person reads inside their editor. Types, codes, statuses and
// headers are checked beside them because clients depend on those.
func TestErrorsNameTheCauseAndTheRemedy(t *testing.T) {
	type reply struct {
		Error struct{ Type, Code, Message string }
	}
	ask := func(srv http.Handler, path, key, body string) (*httptest.ResponseRecorder, reply) {
		t.Helper()
		r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(body))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var got reply
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v %s", path, err, w.Body)
		}
		return w, got
	}

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"provider-private"}}`)
	}))
	defer up.Close()
	gw := embeddedTestGateway(t, up)
	for key, want := range map[string]string{
		"wrong": "Conduit does not recognize this client key.",
		"":      "This request has no client key, and Conduit needs one.",
	} {
		w, got := ask(gw, "/v1/responses", key, `{"model":"gpt-test"}`)
		if w.Code != 401 || got.Error.Type != "authentication_error" || got.Error.Message != want {
			t.Errorf("key %q: %d %s", key, w.Code, w.Body)
		}
	}
	for model, want := range map[string]string{
		"claude-test": "The Claude account behind this model is signed out. Run conduit login claude on the Conduit computer.",
		"gpt-test":    "The Codex account behind this model is signed out. Run conduit login codex on the Conduit computer.",
		"test":        "The account behind this model is signed out. Run conduit status on the Conduit computer to see which one.",
	} {
		w, got := ask(gw, "/v1/responses", "synthetic", `{"model":"`+model+`"}`)
		if w.Code != 401 || got.Error.Type != "authentication_error" || got.Error.Code != "authentication_required" || got.Error.Message != want {
			t.Errorf("%s: %d %s", model, w.Code, w.Body)
		}
	}

	// A refused connection is certain: nothing ran. A connection lost after the
	// request was sent is not, and keeps the warning.
	silent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			conn.Close()
		}
	}))
	defer silent.Close()
	refused := httptest.NewServer(http.NotFoundHandler())
	refused.Close()
	for target, want := range map[string]string{
		refused.URL: "Conduit could not connect to the model server. Nothing was sent. Check that it is running.",
		silent.URL:  "The model server did not respond. Check for completed work before retrying.",
	} {
		srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: target + "/v1"}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		w, got := ask(srv, "/v1/chat/completions", "", `{"model":"local"}`)
		if w.Code != 502 || got.Error.Type != "upstream_unreachable" || got.Error.Message != want {
			t.Errorf("%d %s, want %q", w.Code, w.Body, want)
		}
	}
}

// Waiting longer is only advice for an answer that is late, not for a dead server.
func TestLateAnswerNamesTheSettingThatWaitsLonger(t *testing.T) {
	release := make(chan struct{})
	late := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer late.Close()
	defer close(release)
	for path, setting := range map[string]string{"": "CONDUIT_TIMEOUT_SEC", "/fixture/config.yaml": "timeouts.response_header in config.yaml"} {
		fc := config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: late.URL + "/v1", RequestTimeout: 50 * time.Millisecond})
		fc.ConfigPath = path
		rtr, err := router.New(t.Context(), fc, nil)
		if err != nil {
			t.Fatal(err)
		}
		srv, err := NewGateway(GatewayOptions{Config: fc, Router: rtr})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/v1/chat/completions", strings.NewReader(`{"model":"local"}`)))
		var got struct {
			Error struct{ Type, Message string }
		}
		want := "The model server took too long to respond. Check for completed work before retrying. To wait longer, raise " + setting + "."
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 502 || got.Error.Type != "upstream_unreachable" || got.Error.Message != want {
			t.Errorf("%d %s, want %q", w.Code, w.Body, want)
		}
	}
	srv := &Server{fc: &config.FileConfig{}}
	if got := srv.unreachableMessage(&router.Upstream{Name: "ollama"}, handshakeTimeout{}); strings.Contains(got, "raise") {
		t.Errorf("a failed handshake got %q", got)
	}
	if got := srv.unreachableMessage(&router.Upstream{Name: "pool", Embedded: true}, errors.New("net/http: secret-provider-marker")); strings.Contains(got, "secret") {
		t.Errorf("provider text in %q", got)
	}
}

type handshakeTimeout struct{}

func (handshakeTimeout) Error() string   { return "net/http: TLS handshake timeout" }
func (handshakeTimeout) Timeout() bool   { return true }
func (handshakeTimeout) Temporary() bool { return true }

// A request no connected account could ever take is refused before anything is sent. Codex
// asks over a WebSocket, where the engine's own refusal reads as a lost connection.
func TestMissingAccountIsNamedBeforeAnythingIsSent(t *testing.T) {
	const none = "No account is connected to Conduit. Run conduit dashboard on the Conduit computer to connect one."
	const noCodex = "No Codex account is connected to Conduit. Run conduit login codex on the Conduit computer, or choose another model."
	google := `{"name":"g","provider":"antigravity","auth_index":"g1"}`
	for _, tc := range []struct{ name, accounts, model, want string }{
		{"empty pool", "", "gpt-test", none},
		{"empty pool, unknown model", "", "mystery", none},
		{"other provider only", google, "gpt-test", noCodex},
		{"offered by another provider", google, "claude-by-google", ""},
		{"provider not settled by the name", google, "mystery", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v8/management/credentials":
					io.WriteString(w, `{"files":[`+tc.accounts+`]}`)
				case "/v8/management/credentials/models":
					io.WriteString(w, `{"models":[{"id":"claude-by-google"}]}`)
				case "/v1/responses":
					sent++
					w.WriteHeader(http.StatusForbidden)
				default:
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			defer up.Close()
			gw := embeddedTestGateway(t, up)
			gw.pool = pool.NewController(pool.NewManagementClient(up.URL, "fixture", up.Client()), pool.DefaultPolicySettings(), "", false, nil, nil)
			gw.pool.EnableEmbeddedDispatch()
			if err := gw.pool.RunPass(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			body := `{"type":"response.create","model":"` + tc.model + `","input":[]}`
			r := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer synthetic")
			w := httptest.NewRecorder()
			gw.ServeHTTP(w, r)
			if tc.want == "" {
				if sent != 1 {
					t.Fatalf("held back a request an account may take: %d %s", w.Code, w.Body)
				}
				return
			}
			front := httptest.NewServer(gw)
			defer front.Close()
			ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: r.Header})
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			if err := ws.Write(t.Context(), websocket.MessageText, []byte(body)); err != nil {
				t.Fatal(err)
			}
			_, event, err := ws.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for from, data := range map[string][]byte{"http": w.Body.Bytes(), "socket": event} {
				var got struct {
					Status int
					Error  struct{ Code, Message string }
				}
				if err := json.Unmarshal(data, &got); err != nil || got.Error.Code != modelNotFound || got.Error.Message != tc.want {
					t.Errorf("%s: %s (%v)", from, data, err)
				}
				if from == "socket" && got.Status != 400 {
					t.Errorf("socket status %d", got.Status)
				}
			}
			// The socket reports after it has answered.
			for deadline := time.Now().Add(2 * time.Second); len(gw.telemetry.Records()) < 2 && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
			records := gw.telemetry.Records()
			if w.Code != 400 || sent != 0 || len(records) != 2 {
				t.Fatalf("status %d, sent %d, %d records", w.Code, sent, len(records))
			}
			for _, rec := range records {
				if rec.Status != "refused" || rec.ErrorCode != modelNotFound || rec.HTTPStatus != 400 || rec.Attempts != 0 || rec.Model != tc.model {
					t.Errorf("recorded %+v", rec)
				}
			}
		})
	}
}

func TestGatewayRootPointsAtTheDashboard(t *testing.T) {
	off := false
	for name, tc := range map[string]struct {
		controls []config.ControlListenerConfig
		want     string
	}{
		"dashboard":         {[]config.ControlListenerConfig{{Addr: "127.0.0.1:1"}}, "To see the dashboard, run conduit dashboard."},
		"another dashboard": {[]config.ControlListenerConfig{{}, {Addr: "127.0.0.1:1"}}, "To see the dashboard, run conduit dashboard."},
		"control API only":  {[]config.ControlListenerConfig{{Addr: "127.0.0.1:1", Dashboard: &off}}, "There is no dashboard here. To get one, stop Conduit and run conduit setup."},
		"no control":        {[]config.ControlListenerConfig{{}}, "There is no dashboard here. To get one, stop Conduit and run conduit setup."},
	} {
		t.Run(name, func(t *testing.T) {
			fc := config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: "http://127.0.0.1:1/v1"})
			fc.Listeners.Control, fc.Listeners.AdditionalControls = tc.controls[0], tc.controls[1:]
			rtr, err := router.New(t.Context(), fc, nil)
			if err != nil {
				t.Fatal(err)
			}
			srv, err := NewGateway(GatewayOptions{Config: fc, Router: rtr})
			if err != nil {
				t.Fatal(err)
			}
			get := func(method, path string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, httptest.NewRequest(method, "http://localhost"+path, nil))
				return w
			}
			root, other := get("GET", "/"), get("GET", "/nothing-here")
			if root.Code != 404 || root.Body.String() != "This is the Conduit gateway, for tools. "+tc.want+"\n" || strings.Contains(other.Body.String(), "dashboard") {
				t.Errorf("root %d %q, other %q", root.Code, root.Body, other.Body)
			}
			for name := range other.Header() {
				if root.Header().Get(name) != other.Header().Get(name) {
					t.Errorf("%s changed to %q", name, root.Header().Get(name))
				}
			}
			if get("POST", "/").Code != 404 {
				t.Error("another method on the root changed status")
			}
		})
	}
}

// The activity log is read long after the hold is over.
func TestCooldownsAreLoggedInThePastTense(t *testing.T) {
	for _, tc := range []struct {
		status, seconds int
		title, detail   string
	}{
		{429, 240, "m had to cool down for 4 minutes", "The provider asked for a break after too many requests (HTTP 429)."},
		{503, 30, "m had to cool down for 30 seconds", "The provider could not take the request (HTTP 503)."},
		{429, 1, "m had to cool down for a second", "The provider asked for a break after too many requests (HTTP 429)."},
	} {
		if title, detail := cooldownEvent("m", tc.status, tc.seconds); title != tc.title || detail != tc.detail {
			t.Errorf("%d after %ds: %q, %q", tc.status, tc.seconds, title, detail)
		}
	}
}
