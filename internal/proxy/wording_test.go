package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

// The sentences a person reads inside their editor. Types, codes, statuses and
// headers are checked beside them because clients depend on those.
func TestErrorsNameTheCauseAndTheRemedy(t *testing.T) {
	type reply struct {
		Error struct{ Type, Code, Message string }
	}
	ask := func(srv http.Handler, path, key, body string) (*httptest.ResponseRecorder, reply) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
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

func TestGatewayRootPointsAtTheDashboard(t *testing.T) {
	srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: "http://127.0.0.1:1/v1"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	root, other := get("GET", "/"), get("GET", "/nothing-here")
	if root.Code != 404 || !strings.Contains(root.Body.String(), "conduit dashboard") || strings.Contains(other.Body.String(), "dashboard") {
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
}
