package ops

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/ingress"
)

func TestMutationOriginIncludesSchemeAndPort(t *testing.T) {
	cfg := &config.FileConfig{}
	cfg.Listeners.Control.AllowedOrigins = []string{"https://dashboard.test:443/"}
	s := NewServer(ServerOptions{Config: cfg, Demo: true})
	for _, tc := range []struct {
		origins []string
		want    int
	}{
		{nil, 204},
		{[]string{"http://localhost:18318"}, 204},
		{[]string{"https://dashboard.test"}, 204},
		{[]string{"http://localhost:18319"}, 403},
		{[]string{"https://localhost:18318"}, 403},
		{[]string{"http://dashboard.test"}, 403},
		{[]string{"https://dashboard.test:8443"}, 403},
		{[]string{"https://dashboard.test/page"}, 403},
		{[]string{"https://dashboard.test", "http://localhost:18318"}, 403},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://localhost:18318/api/v1/watches", nil)
		for _, o := range tc.origins {
			req.Header.Add("Origin", o)
		}
		req.Header.Set("X-Conduit-CSRF", s.csrfToken)
		rec := httptest.NewRecorder()
		s.requireMutation(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })(rec, req)
		if rec.Code != tc.want {
			t.Errorf("origin %q: got %d, want %d", tc.origins, rec.Code, tc.want)
		}
	}
}

func TestAllControlMutationsRequireUnambiguousCSRF(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true, Reload: func(context.Context) error {
		t.Error("denied request reached reload")
		return nil
	}})
	readOnly, err := ingress.ProtectControl(t.Context(), config.ControlListenerConfig{ReadOnly: true}, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"POST /api/v1/reload", "POST /api/v1/watches", "DELETE /api/v1/watches",
		"POST /api/v1/refresh", "POST /api/v1/recheck", "POST /api/v1/overrides",
		"POST /api/alerts", "POST /api/alerts/test", "POST /api/policy/preview", "POST /api/policy",
		"POST /api/providers/name", "POST /api/accounts/name", "POST /api/accounts/connect",
		"POST /api/clients", "POST /api/ui/config",
	} {
		method, path, _ := strings.Cut(route, " ")
		for _, mode := range []string{"missing", "different origin", "repeated", "conflicting alias", "read-only"} {
			req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader("{}"))
			req.RemoteAddr = "127.0.0.1:1234"
			var handler http.Handler = s
			if mode != "missing" {
				req.Header.Set("X-Conduit-CSRF", s.csrfToken)
			}
			switch mode {
			case "different origin":
				req.Header.Set("Origin", "https://other.example")
			case "repeated":
				req.Header.Add("X-Conduit-CSRF", "other")
			case "conflicting alias":
				req.Header.Set("X-Switchboard-CSRF", "other")
			case "read-only":
				handler = readOnly
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s with %s token: got %d, want 403", route, mode, rec.Code)
			}
		}
	}
}

func TestControlCSRFAliases(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	for _, names := range [][]string{{"X-Conduit-CSRF"}, {"X-Switchboard-CSRF"}, {"X-Conduit-CSRF", "X-Switchboard-CSRF"}} {
		req := httptest.NewRequest("POST", "http://localhost/api/v1/watches", nil)
		for _, name := range names {
			req.Header.Set(name, s.csrfToken)
		}
		rec := httptest.NewRecorder()
		s.requireMutation(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })(rec, req)
		if rec.Code != 204 {
			t.Errorf("matching %v headers refused", names)
		}
	}
}
func TestControlHostRequired(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	for _, host := range []string{"", "[localhost]:8318", "localhost:65536", "localhost:0"} {
		req := httptest.NewRequest("GET", "http://localhost/status", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Host %q: got %d, want 403", host, rec.Code)
		}
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (w *deadlineRecorder) SetReadDeadline(d time.Time) error {
	w.deadline = d
	return nil
}

func TestControlMutationReadDeadline(t *testing.T) {
	for _, timeout := range []time.Duration{0, 5 * time.Second} {
		cfg := &config.FileConfig{}
		cfg.Timeouts.BodyRead.Duration = timeout
		s := NewServer(ServerOptions{Config: cfg, Demo: true})
		req := httptest.NewRequest("POST", "http://localhost/api/v1/watches", strings.NewReader("{}"))
		req.Header.Set("X-Conduit-CSRF", s.csrfToken)
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		if timeout == 0 {
			timeout = 30 * time.Second
		}
		minDeadline := time.Now().Add(timeout)
		s.requireMutation(func(_ http.ResponseWriter, _ *http.Request) {
			if rec.deadline.Before(minDeadline) || rec.deadline.After(time.Now().Add(timeout)) {
				t.Error("missing or incorrect body read deadline")
			}
		})(rec, req)
	}
}
