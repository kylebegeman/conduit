package ops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/ui"
)

func TestOpsServerDemoEndpointsCSRFAndUIOverrides(t *testing.T) {
	uiMgr := ui.NewManager(t.TempDir())
	srv := NewServer(ServerOptions{
		UI:   uiMgr,
		Demo: true,
	})

	// 1. Dashboard returns demo pool, CSRF token, and UI config
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("dashboard = %d %s", rec.Code, rec.Body.String())
	}
	var dash struct {
		Demo      bool   `json:"demo"`
		CSRFToken string `json:"csrfToken"`
		Pool      struct {
			Accounts []any `json:"accounts"`
		} `json:"pool"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatal(err)
	}
	if !dash.Demo || dash.CSRFToken == "" || len(dash.Pool.Accounts) < 5 {
		t.Fatalf("unexpected demo dashboard: %+v", dash)
	}

	// 2. Host guard rejects foreign host
	badHost := httptest.NewRequest(http.MethodGet, "http://evil.example/api/dashboard", nil)
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, badHost)
	if badRec.Code != 403 {
		t.Fatalf("expected 403 for foreign host, got %d", badRec.Code)
	}

	// 3. Mutations require CSRF token
	noCSRF := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/ui/config", strings.NewReader(`{"themeCss":":root{--accent:#22c55e;}"}`))
	noCSRFRec := httptest.NewRecorder()
	srv.ServeHTTP(noCSRFRec, noCSRF)
	if noCSRFRec.Code != 403 {
		t.Fatalf("expected 403 without CSRF token, got %d", noCSRFRec.Code)
	}

	// 4. Valid UI override save updates live /ui/overrides/theme.css immediately
	saveReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/ui/config", strings.NewReader(`{"themeCss":":root{--accent:#22c55e;}"}`))
	saveReq.Header.Set("Origin", "http://127.0.0.1:8318")
	saveReq.Header.Set("X-Conduit-CSRF", dash.CSRFToken)
	saveRec := httptest.NewRecorder()
	srv.ServeHTTP(saveRec, saveReq)
	if saveRec.Code != 200 {
		t.Fatalf("save ui config = %d %s", saveRec.Code, saveRec.Body.String())
	}

	cssReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/ui/overrides/theme.css", nil)
	cssRec := httptest.NewRecorder()
	srv.ServeHTTP(cssRec, cssReq)
	if cssRec.Code != 200 || !strings.Contains(cssRec.Body.String(), "--accent:#22c55e") {
		t.Fatalf("theme.css = %d %q", cssRec.Code, cssRec.Body.String())
	}

	// 4b. Large CSS override (> 64 KiB, <= 256 KiB) succeeds
	largeCSS := ":root { /* " + strings.Repeat("a", 80*1024) + " */ --cd-accent: #123456; }"
	largeBody, _ := json.Marshal(map[string]string{"themeCss": largeCSS})
	largeReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8318/api/ui/config", strings.NewReader(string(largeBody)))
	largeReq.Header.Set("Origin", "http://127.0.0.1:8318")
	largeReq.Header.Set("X-Conduit-CSRF", dash.CSRFToken)
	largeRec := httptest.NewRecorder()
	srv.ServeHTTP(largeRec, largeReq)
	if largeRec.Code != 200 {
		t.Fatalf("save 80 KiB theme.css = %d %s", largeRec.Code, largeRec.Body.String())
	}

	// 5. /api/v1/usage and /api/v1/availability return version 1 contracts
	for _, ep := range []string{"/api/v1/usage", "/api/v1/availability", "/api/v1/health", "/api/traffic", "/status"} {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318"+ep, nil)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s returned %d", ep, w.Code)
		}
	}
}
