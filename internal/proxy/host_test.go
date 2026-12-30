package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
)

func hostGateway(t *testing.T, upstream string, change func(*config.FileConfig)) *Server {
	t.Helper()
	fc := config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:8317", UpstreamURL: upstream, AllowedOrigins: []string{"https://chat.example.org", "http://localhost:3000"}})
	change(fc)
	fc.ApplyDefaults()
	rt, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	local := fc.Listeners.Local
	srv, err := NewGateway(GatewayOptions{Config: fc, Router: rt, Policies: pm, AllowedOrigins: local.CORS.AllowedOrigins, RequireAuth: local.RequireAuth})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func keyed(fc *config.FileConfig) {
	fc.Listeners.Local.RequireAuth = true
	fc.Clients = map[string]config.ClientConfig{"personal": {Key: "fixture", AllowWebSockets: true}}
}

func modelServer(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.CloseNow()
			if _, _, err := conn.Read(r.Context()); err == nil {
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`))
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
	}))
	t.Cleanup(up.Close)
	return up
}

// A web page can point its own name at 127.0.0.1. Its reads carry no Origin.
func TestKeylessGatewayRefusesNamesItDoesNotKnow(t *testing.T) {
	up := modelServer(t)
	for _, tc := range []struct {
		name   string
		change func(*config.FileConfig)
		hosts  map[string]bool
	}{
		{"loopback", func(*config.FileConfig) {}, map[string]bool{
			"rebind.example": false, "rebind.example:8317": false, "localhost.example": false, "internal": false,
			"127.0.0.1.example:8317": false, "example.localhost.": true, "rebind.example.": false, "mybox.local:8317": false,
			"127.0.0.1:8317": true, "[::1]:8317": true, "[::1]": true, "192.168.1.5:8317": true, "": true,
			"localhost": true, "LOCALHOST:8317": true, "app.localhost:8317": true, "host.docker.internal:8317": true,
			"chat.example.org": true, "chat.example.org:8317": true, "other.example.org": false,
		}},
		{"a default client needs no key either", func(fc *config.FileConfig) {
			fc.Clients = map[string]config.ClientConfig{"personal": {Key: "fixture"}}
			fc.Listeners.Local.DefaultClient = "personal"
		}, map[string]bool{"rebind.example": false, "localhost": true}},
		{"any page is allowed", func(fc *config.FileConfig) { fc.Listeners.Local.CORS.AllowedOrigins = []string{"*"} }, map[string]bool{"rebind.example": true}},
		{"open to the network", func(fc *config.FileConfig) { fc.Listeners.Local.Addr = "0.0.0.0:8317" }, map[string]bool{"conduit": true, "conduit.example": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := hostGateway(t, up.URL+"/v1", tc.change)
			for host, allowed := range tc.hosts {
				for _, route := range []string{"GET /v1/models", "GET /healthz", "POST /v1/chat/completions"} {
					method, path, _ := strings.Cut(route, " ")
					r := httptest.NewRequest(method, path, strings.NewReader(`{"model":"fixture-model"}`))
					r.Host = host
					w := httptest.NewRecorder()
					srv.ServeHTTP(w, r)
					if !allowed {
						if w.Code != 403 || !strings.Contains(w.Body.String(), "CONDUIT_ALLOWED_ORIGINS") || strings.Contains(w.Body.String(), "fixture-model") || strings.Contains(w.Body.String(), up.URL) {
							t.Errorf("%s from %q: %d %s", route, host, w.Code, w.Body)
						}
					} else if w.Code != 200 {
						t.Errorf("%s from %q: %d %s", route, host, w.Code, w.Body)
					}
				}
			}
		})
	}
	srv := hostGateway(t, up.URL+"/v1", func(fc *config.FileConfig) { fc.ConfigPath = "/fixture/config.yaml" })
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("GET", "http://rebind.example/v1/models", nil))
	if !strings.Contains(w.Body.String(), "listeners.local.cors.allowed_origins in config.yaml") {
		t.Errorf("the refusal names no setting: %s", w.Body)
	}
}

func TestHealthTellsAForeignNameOnlyThatItRuns(t *testing.T) {
	srv := hostGateway(t, "http://127.0.0.1:1/v1", keyed)
	for host, full := range map[string]bool{"127.0.0.1:8317": true, "localhost:8317": true, "host.docker.internal": true, "chat.example.org": true, "rebind.example": false} {
		r := httptest.NewRequest("GET", "/healthz", nil)
		r.Host = host
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got["ok"] != true {
			t.Fatalf("%s: %d %s", host, w.Code, w.Body)
		}
		if full != (got["version"] == Version && got["authRequired"] == true && got["upstreams"] != nil) || !full && len(got) != 1 {
			t.Errorf("%s: %s", host, w.Body)
		}
	}
}

// A tunnel keeps the public name in the Host header. The key is what lets it in.
func TestKeyedGatewayWorksBehindAProxyWithItsOwnName(t *testing.T) {
	up := modelServer(t)
	gw := httptest.NewServer(hostGateway(t, up.URL+"/v1", keyed))
	defer gw.Close()
	target, _ := url.Parse(gw.URL)
	tunnel := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.SetXForwarded()
		r.Out.Host = "conduit.example.net"
	}})
	defer tunnel.Close()
	ask := func(method, path, key string) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, tunnel.URL+path, strings.NewReader(`{"model":"fixture-model"}`))
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, route := range []string{"GET /v1/models", "POST /v1/chat/completions", "POST /v1/responses"} {
		method, path, _ := strings.Cut(route, " ")
		if code, body := ask(method, path, "fixture"); code != 200 || !strings.Contains(body, "fixture-model") {
			t.Errorf("%s: %d %s", route, code, body)
		}
		if code, _ := ask(method, path, ""); code != 401 {
			t.Errorf("%s without a key: %d", route, code)
		}
	}
	if code, body := ask("GET", "/healthz", ""); code != 200 || strings.TrimSpace(body) != `{"ok":true}` {
		t.Errorf("health: %d %s", code, body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(tunnel.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"fixture-model","input":[]}`)); err != nil {
		t.Fatal(err)
	}
	if _, data, err := ws.Read(ctx); err != nil || !strings.Contains(string(data), "response.completed") {
		t.Fatalf("socket: %s %v", data, err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An answer may take ten minutes to start. A list of models may not.
func TestSilentServerDoesNotHoldBackTheModelList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		silent := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: "http://127.0.0.1:1/v1", StaticModels: []string{"known"}}, silent, nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		start, w := time.Now(), httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "http://localhost/v1/models", nil))
		if waited := time.Since(start); waited > time.Minute || !strings.Contains(w.Body.String(), "known") {
			t.Fatalf("after %s: %d %s", waited, w.Code, w.Body)
		}
	})
}
