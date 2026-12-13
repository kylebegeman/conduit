package ingress

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestAccessCoversDashboardAndAPIs(t *testing.T) {
	const pw = "fixture-strong-password"
	t.Setenv("TEST_CONTROL_PASSWORD", pw)
	cfg := config.ControlListenerConfig{BasicAuthKey: "env:TEST_CONTROL_PASSWORD", ReadOnly: true}
	handler, err := ProtectControl(t.Context(), cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials forwarded")
		}
		w.WriteHeader(200)
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/api/dashboard", "/status", "/ui/overrides/theme.css"} {
		for _, tc := range []struct {
			method, password string
			code             int
		}{{"GET", "", 401}, {"GET", "wrong", 401}, {"GET", pw, 200}, {"POST", pw, 403}, {"DELETE", pw, 403}} {
			r := httptest.NewRequest(tc.method, path, nil)
			if tc.password != "" {
				r.SetBasicAuth("conduit", tc.password)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Errorf("%s %s returned %d, want %d", tc.method, path, w.Code, tc.code)
			}
		}
	}
}
