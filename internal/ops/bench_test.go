package ops

import (
	"context"
	"fmt"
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
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/kylebegeman/conduit/internal/ui"
)

func newBenchOpsServer(b *testing.B) (*Server, string, string) {
	b.Helper()
	dir := b.TempDir()
	uiDir := filepath.Join(dir, "ui")
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, "layout.json"), []byte(`{"version":3,"title":"Conduit","appearance":"system","accent":"plum","density":"comfortable","view":"dials","masthead":"match","showRemaining":true}`), 0o600); err != nil {
		b.Fatal(err)
	}

	now := time.Now()
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			var files []string
			for i := 0; i < 40; i++ {
				prov := []string{"claude", "codex", "antigravity", "xai"}[i%4]
				files = append(files, fmt.Sprintf(`{"name":"%s-%02d.json","auth_index":"%d","provider":"%s","email":"u%02d@example.test"}`, prov, i, i, prov, i))
			}
			_, _ = io.WriteString(w, `{"files":[`+strings.Join(files, ",")+`]}`)
		case "/v8/management/credentials/models":
			q := r.URL.Query().Get("name")
			switch {
			case strings.HasPrefix(q, "codex-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gpt-6.2-sol"},{"id":"gpt-6-luna"},{"id":"gpt-5.4"},{"id":"gpt-5.3-codex"},{"id":"o4-mini"},{"id":"gpt-5-mini"},{"id":"gpt-5-nano"},{"id":"gpt-5.2"}]}`)
			case strings.HasPrefix(q, "claude-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"claude-opus-4-6"},{"id":"claude-sonnet-4-6"},{"id":"claude-haiku-4-5"},{"id":"claude-opus-4-5"},{"id":"claude-sonnet-4-5"},{"id":"claude-3-7-sonnet"},{"id":"claude-3-5-sonnet"},{"id":"claude-3-5-haiku"}]}`)
			case strings.HasPrefix(q, "antigravity-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gemini-4-neon"},{"id":"gemini-4-flash"},{"id":"gemini-3-pro"},{"id":"gemini-3-flash"},{"id":"gemini-2.5-pro"},{"id":"gemini-2.5-flash"},{"id":"gemini-2.5-lite"},{"id":"gemini-2.0-flash"}]}`)
			default:
				_, _ = io.WriteString(w, `{"models":[{"id":"grok-4"},{"id":"grok-4-fast"},{"id":"grok-3"},{"id":"grok-3-mini"},{"id":"grok-code-fast"},{"id":"grok-2"},{"id":"grok-2-vision"},{"id":"grok-2-mini"}]}`)
			}
		case "/v8/management/requests/api-call":
			resetUnix := now.Add(48 * time.Hour).Unix()
			sessUnix := now.Add(3 * time.Hour).Unix()
			_, _ = fmt.Fprintf(w, `{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":25,"reset_at":%d,"limit_window_seconds":18000},"secondary_window":{"used_percent":35,"reset_at":%d,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":40},"five_hour":{"utilization":25,"resets_at":%q},"seven_day":{"utilization":35,"resets_at":%q},"extra_usage":{"is_enabled":false}}}`,
				sessUnix, resetUnix, now.Add(3*time.Hour).UTC().Format(time.RFC3339), now.Add(48*time.Hour).UTC().Format(time.RFC3339))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	b.Cleanup(mgmtSrv.Close)

	fc := &config.FileConfig{
		Version:  1,
		StateDir: "",
		Listeners: config.ListenersConfig{
			Local:   config.LocalListenerConfig{Addr: "127.0.0.1:8317"},
			Control: config.ControlListenerConfig{Addr: "127.0.0.1:8318", UIOverridesDir: uiDir},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
		},
		Clients: map[string]config.ClientConfig{
			"personal": {Key: "k1", Interactive: true},
			"app":      {Key: "k2", Interactive: false},
		},
	}
	fc.ApplyDefaults()
	rtr, err := router.New(context.Background(), fc, nil)
	if err != nil {
		b.Fatal(err)
	}
	polMgr, err := policy.NewManager(context.Background(), fc, nil)
	if err != nil {
		b.Fatal(err)
	}
	tel := telemetry.NewStore("")
	inTok, outTok, cr := int64(2400), int64(510), int64(1600)
	for i := 0; i < telemetry.MaxTrafficRecords; i++ {
		tel.RecordRequest(telemetry.RequestRecord{
			StartedAt:       "2026-12-11T10:00:00Z",
			CompletedAt:     fmt.Sprintf("2026-12-11T10:%02d:%02dZ", (i/60)%60, i%60),
			LatencyMs:       int64(100 + (i*29)%1200),
			Client:          "personal",
			ThreadKey:       fmt.Sprintf("th_%04d", i%30),
			Method:          http.MethodPost,
			Route:           "/v1/responses",
			Transport:       "http",
			Upstream:        "cliproxy",
			Model:           "gpt-6.2-sol",
			Status:          "success",
			HTTPStatus:      200,
			Reason:          "none",
			Attempts:        1,
			InputTokens:     &inTok,
			OutputTokens:    &outTok,
			CacheReadTokens: &cr,
		})
	}
	mgmt := pool.NewManagementClient(mgmtSrv.URL, "k", mgmtSrv.Client())
	ps := pool.DefaultPolicySettings()
	ps.DryRun = true
	poolCtrl := pool.NewController(mgmt, ps, "", false, nil, nil)
	if err := poolCtrl.RunPass(context.Background(), true); err != nil {
		b.Fatal(err)
	}
	uiMgr := ui.NewManager(uiDir)
	srv := NewServer(ServerOptions{
		Config:    fc,
		Router:    rtr,
		Policies:  polMgr,
		Cooldowns: proxy.NewCooldownTracker(nil),
		Telemetry: tel,
		Pool:      poolCtrl,
		UI:        uiMgr,
	})

	// Discover current entry JS & CSS paths from embedded index.html
	idxReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/", nil)
	idxRec := httptest.NewRecorder()
	srv.ServeHTTP(idxRec, idxReq)
	html := idxRec.Body.String()
	var jsPath, cssPath string
	for _, tok := range strings.Fields(html) {
		if strings.HasPrefix(tok, `src="/assets/`) {
			jsPath = strings.TrimSuffix(strings.TrimPrefix(tok, `src="`), `"`)
			if idx := strings.IndexByte(jsPath, '"'); idx >= 0 {
				jsPath = jsPath[:idx]
			}
		}
		if strings.HasPrefix(tok, `href="/assets/`) && strings.Contains(tok, ".css") {
			cssPath = strings.TrimSuffix(strings.TrimPrefix(tok, `href="`), `"`)
			if idx := strings.IndexByte(cssPath, '"'); idx >= 0 {
				cssPath = cssPath[:idx]
			}
		}
	}
	return srv, jsPath, cssPath
}

func BenchmarkOpsDashboard40Accounts(b *testing.B) {
	srv, _, _ := newBenchOpsServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/dashboard", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
		if i == 0 {
			b.ReportMetric(float64(rec.Body.Len()), "wire_bytes")
		}
	}
}

func BenchmarkOpsTraffic500(b *testing.B) {
	srv, _, _ := newBenchOpsServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/traffic", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
		if i == 0 {
			b.ReportMetric(float64(rec.Body.Len()), "wire_bytes")
		}
	}
}

func BenchmarkOpsStaticDashboardInitialLoad(b *testing.B) {
	srv, jsPath, cssPath := newBenchOpsServer(b)
	if jsPath == "" || cssPath == "" {
		b.Fatalf("could not discover assets: js=%q css=%q", jsPath, cssPath)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		totalBytes := 0
		for _, p := range []string{"/", jsPath, cssPath} {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318"+p, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				b.Fatalf("%s status=%d", p, rec.Code)
			}
			totalBytes += rec.Body.Len()
		}
		if i == 0 {
			b.ReportMetric(float64(totalBytes), "wire_bytes")
		}
	}
}

func BenchmarkOpsReadiness40Accounts(b *testing.B) {
	srv, _, _ := newBenchOpsServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/v1/readiness?model=gpt-6.2-sol&client=personal", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkOpsLimitsHistory6h(b *testing.B) {
	srv, _, _ := newBenchOpsServer(b)
	// Populate history via repeated RunPass calls so realistic history points exist across 40 accounts.
	for i := 0; i < 60; i++ {
		if err := srv.pool.RunPass(context.Background(), true); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/limits/history?hours=6", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
		if i == 0 {
			b.ReportMetric(float64(rec.Body.Len()), "wire_bytes")
		}
	}
}
