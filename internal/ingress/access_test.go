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
	for _, path := range []string{
		"/", "/status", "/ui/overrides/theme.css", "/ui/overrides/custom.css", "/assets/app.js",
		"/api/v1/health", "/api/v1/availability", "/api/v1/usage", "/api/v1/readiness",
		"/api/v1/service-tier", "/api/v1/watches", "/api/v1/overrides", "/api/dashboard",
		"/api/alerts", "/api/traffic", "/api/limits/history", "/api/snapshot", "/api/providers",
		"/api/accounts/archived", "/api/clients", "/api/ui/config",
	} {
		for _, tc := range []struct {
			method, password string
			code             int
		}{{"GET", "", 401}, {"GET", "wrong", 401}, {"GET", pw, 200}, {"HEAD", pw, 200}, {"HEAD", "", 401}, {"POST", pw, 403}, {"DELETE", pw, 403}} {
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
