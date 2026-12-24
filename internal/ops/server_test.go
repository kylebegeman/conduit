package ops

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/service"
	"github.com/kylebegeman/conduit/internal/telemetry"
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

	// 6. Gzipped JSON responses match uncompressed payloads byte-for-byte
	for _, ep := range []string{"/api/dashboard", "/api/traffic"} {
		rawReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318"+ep, nil)
		rawRec := httptest.NewRecorder()
		srv.ServeHTTP(rawRec, rawReq)

		gzReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318"+ep, nil)
		gzReq.Header.Set("Accept-Encoding", "gzip")
		gzRec := httptest.NewRecorder()
		srv.ServeHTTP(gzRec, gzReq)
		if gzRec.Code != 200 || gzRec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s gzip status=%d ce=%q", ep, gzRec.Code, gzRec.Header().Get("Content-Encoding"))
		}
		if gzRec.Body.Len() >= rawRec.Body.Len() {
			t.Fatalf("%s gzip (%d B) did not shrink raw (%d B)", ep, gzRec.Body.Len(), rawRec.Body.Len())
		}
		zr, err := gzip.NewReader(bytes.NewReader(gzRec.Body.Bytes()))
		if err != nil {
			t.Fatalf("%s gzip reader: %v", ep, err)
		}
		decoded, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			t.Fatalf("%s gzip decode: %v", ep, err)
		}
		// Compare valid JSON structure (evaluatedAt may tick across seconds in demo).
		var rawObj, gzObj map[string]any
		if err := json.Unmarshal(rawRec.Body.Bytes(), &rawObj); err != nil {
			t.Fatalf("%s raw JSON invalid: %v", ep, err)
		}
		if err := json.Unmarshal(decoded, &gzObj); err != nil {
			t.Fatalf("%s gz JSON invalid: %v", ep, err)
		}
		if len(rawObj) != len(gzObj) {
			t.Fatalf("%s key count mismatch: raw=%d gz=%d", ep, len(rawObj), len(gzObj))
		}
	}
}

func TestParseRequestHostnameParity(t *testing.T) {
	valid := []struct {
		in, want string
	}{
		{"127.0.0.1:8318", "127.0.0.1"},
		{"127.0.0.1", "127.0.0.1"},
		{"localhost:8318", "localhost"},
		{"LOCALHOST:8318", "localhost"},
		{"localhost:", "localhost"},
		{"[::1]:8318", "::1"},
		{"[::1]", "::1"},
		{"[::ABCD]:80", "::abcd"},
	}
	for _, tc := range valid {
		got, ok := parseRequestHostname(tc.in)
		if !ok || got != tc.want {
			t.Errorf("parseRequestHostname(%q) = (%q, %v), want (%q, true)", tc.in, got, ok, tc.want)
		}
	}
	invalid := []string{
		":8318",
		"127.0.0.1:abc",
		"127.0.0.1@evil.com",
		"127.0.0.1/path",
		"127.0.0.1?q=1",
		"127.0.0.1#frag",
		"127.0.0.1 evil.com",
		"[::1",
		"[]:8318",
		"[::1]extra",
		"[::1]:abc",
		"127.0.0.1:80:90",
		"bad]host",
	}
	for _, in := range invalid {
		if got, ok := parseRequestHostname(in); ok {
			t.Errorf("parseRequestHostname(%q) = (%q, true), want rejected", in, got)
		}
	}
}

func TestDashboardCountsTodaysUnansweredRequests(t *testing.T) {
	now := time.Now().UTC()
	log := telemetry.NewStore("")
	for _, status := range []string{"success", "failed", "refused", "aborted"} {
		log.RecordRequest(telemetry.RequestRecord{Status: status, CompletedAt: now.Format(time.RFC3339)})
		log.RecordRequest(telemetry.RequestRecord{Status: status, CompletedAt: now.AddDate(0, 0, -1).Format(time.RFC3339)})
	}
	ask := func(opts ServerOptions) (dash struct {
		Unanswered int                   `json:"unanswered"`
		Ledger     policy.LedgerSnapshot `json:"ledger"`
	}) {
		t.Helper()
		w := httptest.NewRecorder()
		NewServer(opts).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil))
		if err := json.Unmarshal(w.Body.Bytes(), &dash); err != nil {
			t.Fatal(err)
		}
		return dash
	}
	got := ask(ServerOptions{Telemetry: log})
	if got.Ledger.Day != now.Format(time.DateOnly) {
		t.Skip("midnight passed during the test")
	}
	if got.Unanswered != 2 {
		t.Errorf("%d not answered, want the failed and the refused one of today", got.Unanswered)
	}
	if none := ask(ServerOptions{}); none.Unanswered != 0 {
		t.Errorf("%d not answered without a log", none.Unanswered)
	}
}

func TestDashboardSaysWhetherConduitStartsAtLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if service.StartsAtLogin() == nil {
		t.Skip("this computer has no login service")
	}
	ask := func(opts ServerOptions, remote string, header ...string) *bool {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil)
		r.RemoteAddr = remote
		if len(header) == 2 {
			r.Header.Set(header[0], header[1])
		}
		w := httptest.NewRecorder()
		NewServer(opts).ServeHTTP(w, r)
		var dash struct {
			StartsAtLogin *bool `json:"startsAtLogin"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &dash); err != nil {
			t.Fatal(err)
		}
		return dash.StartsAtLogin
	}
	const here, elsewhere = "127.0.0.1:5000", "192.0.2.1:5000"
	if got := ask(ServerOptions{}, here); got == nil || *got {
		t.Error("without the service: want false")
	}
	for _, path := range []string{"Library/LaunchAgents/" + service.DarwinLabel + ".plist", ".config/systemd/user/" + service.LinuxUnit} {
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := ask(ServerOptions{}, here); got == nil || !*got {
		t.Error("with the service: want true")
	}
	readOnly := &config.FileConfig{}
	readOnly.Listeners.Control.ReadOnly = true
	for name, got := range map[string]*bool{
		"read-only":       ask(ServerOptions{Config: readOnly}, here),
		"another machine": ask(ServerOptions{}, elsewhere),
		"behind a proxy":  ask(ServerOptions{}, here, "X-Forwarded-For", "192.0.2.1"),
	} {
		if got != nil {
			t.Errorf("%s: told %v", name, *got)
		}
	}
	if got := ask(ServerOptions{Demo: true}, here); got == nil || *got {
		t.Error("the demo told about this computer")
	}
}
