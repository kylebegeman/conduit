package ops

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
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
