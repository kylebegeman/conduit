package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func sendControl(t *testing.T, s *Server, method, path string, body any, want int) []byte {
	t.Helper()
	data, _ := json.Marshal(body)
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, bytes.NewReader(data))
	r.Header.Set("X-Conduit-CSRF", s.csrfToken)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s: %d, want %d: %.200s", path, w.Code, want, w.Body.Bytes())
	}
	return w.Body.Bytes()
}

func TestDemoHistoryAndConcurrentDrafts(t *testing.T) {
	now := time.Now()
	s := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
	get := func() dashboardResponse {
		var dash dashboardResponse
		if err := json.Unmarshal(sendControl(t, s, "GET", "/api/dashboard", nil, 200), &dash); err != nil {
			t.Fatal(err)
		}
		return dash
	}
	before := get()
	now = now.Add(45 * time.Second)
	var result struct{ Points []pool.HistoryPoint }
	if err := json.Unmarshal(sendControl(t, s, "GET", "/api/limits/history?hours=6", nil, 200), &result); err != nil {
		t.Fatal(err)
	}
	for _, a := range before.Pool.Accounts {
		var points []pool.HistoryPoint
		for _, point := range result.Points {
			if point.Account == a.Name {
				points = append(points, point)
			}
		}
		if len(points) < 3 {
			t.Fatal("missing history", a.Name)
		}
		current := points[len(points)-1]
		at, _ := time.Parse(time.RFC3339, *a.UsageAt)
		if current.At != at.UnixMilli() || current.At-points[len(points)-2].At != 900000 || !reflect.DeepEqual(current.Windows, a.Usage.Windows) {
			t.Fatal("history does not match snapshot for", a.Name)
		}
		if week := a.Usage.Weekly; week != nil && (*current.WeeklyUsed != week.UsedPercent || *current.WeeklyRst != *week.ResetsAt) {
			t.Fatal("the week in the history does not match the snapshot for", a.Name)
		}
	}
	for path, body := range map[string]any{"/api/policy": map[string]any{"settings": before.Pool.Settings, "revision": before.Pool.SettingsRevision}, "/api/clients": map[string]any{"policies": before.ClientPolicy, "revision": before.ClientRev}} {
		sendControl(t, s, "POST", path, body, 200)
		sendControl(t, s, "POST", path, body, 409)
	}
	after := get()
	if after.ClientRev == before.ClientRev || after.Pool.SettingsRevision == before.Pool.SettingsRevision {
		t.Fatal("revision unchanged")
	}
}

func TestLoomCompatShapeAndHistory(t *testing.T) {
	cfg := &config.FileConfig{Compat: config.CompatConfig{SwitchboardAPI: true}}
	store := telemetry.NewStore("")
	bad := "auto"
	store.RecordServiceTier("session", telemetry.ServiceTierDecision{Model: "model", Requested: "ultrafast", Effective: "priority", Observed: &bad, At: 100})
	store.RecordServiceTier("session", telemetry.ServiceTierDecision{Model: "model", Requested: "priority", Effective: "priority", At: 120})
	s := NewServer(ServerOptions{Config: cfg, Telemetry: store})
	if !bytes.Contains(sendControl(t, s, "GET", "/api/v1/usage", nil, 200), []byte(`"accounts":[]`)) {
		t.Fatal("expected empty list")
	}
	for _, tc := range []struct {
		since string
		want  string
	}{{"99", `"observed":null`}, {"101", `"decision":null`}} {
		if !bytes.Contains(sendControl(t, s, "GET", "/api/v1/service-tier?session=session&since="+tc.since, nil, 200), []byte(tc.want)) {
			t.Fatal("tier incompatibility")
		}
	}
	s = NewServer(ServerOptions{Config: cfg, Demo: true})
	data := sendControl(t, s, "GET", "/api/v1/availability", nil, 200)
	for _, field := range []string{`"service":"switchboard"`, `"health":`, `"resetAt":`} {
		if !bytes.Contains(data, []byte(field)) {
			t.Error("missing", field)
		}
	}
	if bytes.Contains(data, []byte("primaryAccount")) || bytes.Contains(data, []byte("example.test")) {
		t.Fatal("remote availability exposed account metadata")
	}
}

func TestReloadRequiresDirectLoopbackAndCSRF(t *testing.T) {
	calls := 0
	s := NewServer(ServerOptions{Reload: func(context.Context) error { calls++; return errors.New("sensitive details") }})
	for _, tc := range []struct {
		remote          string
		csrf, forwarded bool
		code            int
	}{{"192.0.2.1:1", true, false, 403}, {"127.0.0.1:1", false, false, 403}, {"127.0.0.1:1", true, true, 403}, {"[::1]:2", true, false, 409}} {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/reload", nil)
		r.RemoteAddr = tc.remote
		if tc.csrf {
			r.Header.Set("X-Conduit-CSRF", s.csrfToken)
		}
		if tc.forwarded {
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.code || bytes.Contains(w.Body.Bytes(), []byte("sensitive")) {
			t.Fatalf("bad reply %d %s", w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal("reload count", calls)
	}
}

func TestAmbiguousControlWritesLeaveSettingsIntact(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	rev := s.alerts.View(true).Revision
	for _, tc := range []struct{ path, body string }{
		{"/api/policy", `{"revision":"demo-policy-v1","settings":{"codexCreditModels":[],"CodexCreditModels":["fixture"]}}`},
		{"/api/alerts", `{"revision":"` + rev + `","rules":[],"webhooks":[],"webhooks":[]}`},
		{"/api/providers/name", `{"provider":"codex","displayName":"Work","displayN\u0061me":"Other"}`},
	} {
		r := httptest.NewRequest("POST", "http://127.0.0.1"+tc.path, bytes.NewBufferString(tc.body))
		r.Header.Set("X-Conduit-CSRF", s.csrfToken)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("%s accepted an ambiguous write, status %d", tc.path, w.Code)
		}
	}
	if s.demoPolicyVersion != 1 || s.alerts.View(true).Revision != rev || len(s.demoProviderNames) != 0 {
		t.Error("ambiguous writes changed saved settings")
	}
}
