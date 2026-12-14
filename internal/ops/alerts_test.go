package ops

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/alerts"
	"github.com/kylebegeman/conduit/internal/config"
)

func alertView(t *testing.T, data []byte) alerts.View {
	t.Helper()
	for _, needle := range []string{"secret-webhook-token", "private-destination-path", "secret-signature-key"} {
		if bytes.Contains(data, []byte(needle)) {
			t.Fatal("response disclosed webhook credentials")
		}
	}
	var v alerts.View
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func alertSettings(v alerts.View) alerts.Config {
	return alerts.Config{
		Revision: v.Revision,
		Rules:    []alerts.Rule{{ID: "low", Name: "Low balance", Kind: "low_credits", Enabled: true, Provider: "codex", Account: "codex-credits.json", Threshold: 10000, Webhooks: []string{"hook"}}},
		Webhooks: []alerts.Webhook{{ID: "hook", Name: "Example", URL: "https://example.com/private-destination-path?auth=secret-webhook-token", Secret: "secret-signature-key"}},
	}
}

func TestDemoAlertsLifecycle(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	get := func() alerts.View { return alertView(t, sendControl(t, s, "GET", "/api/alerts", nil, 200)) }
	before := get()
	if !before.Simulated || !before.CanEdit || before.Rules == nil || before.History == nil {
		t.Fatalf("initial state %+v", before)
	}
	c := alertSettings(before)
	v := alertView(t, sendControl(t, s, "POST", "/api/alerts", c, 200))
	if v.Revision == before.Revision || len(v.Active) != 1 || len(v.History) != 1 || v.Active[0].Deliveries[0].Status != "simulated" {
		t.Fatalf("simulated firing %+v", v)
	}
	sendControl(t, s, "POST", "/api/alerts", c, 409)
	var dashboard dashboardResponse
	if err := json.Unmarshal(sendControl(t, s, "GET", "/api/dashboard", nil, 200), &dashboard); err != nil || dashboard.AlertCount != 1 {
		t.Fatalf("dashboard count %d", dashboard.AlertCount)
	}
	test := map[string]string{"revision": v.Revision, "webhookId": "hook"}
	tested := alertView(t, sendControl(t, s, "POST", "/api/alerts/test", test, 200))
	if len(tested.History) != 2 || tested.History[0].Phase != "test" || tested.History[0].Deliveries[0].Status != "simulated" {
		t.Fatal("not a simulated test")
	}
	sendControl(t, s, "POST", "/api/alerts/test", test, 429)
	c.Webhooks[0].URL = ""
	c.Webhooks[0].Secret = ""
	c.Revision = v.Revision
	c.Rules[0].Enabled = false
	v = alertView(t, sendControl(t, s, "POST", "/api/alerts", c, 200))
	if len(v.Active) != 0 || len(v.History) != 2 || v.Webhooks[0].Host != "example.com" {
		t.Fatalf("pause %+v", v)
	}
	v = alertView(t, sendControl(t, s, "POST", "/api/alerts", alerts.Config{Revision: v.Revision, Rules: []alerts.Rule{}, Webhooks: []alerts.Webhook{}}, 200))
	if len(v.Webhooks)+len(v.Rules) != 0 || len(get().History) != 2 {
		t.Fatal("history lost after deletion")
	}
}

func TestDemoDashboardUpdatesAlertsWithoutOpeningSettings(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	c := alertSettings(s.alerts.View(true))
	c.Rules[0].Kind, c.Rules[0].Threshold = "depletion", 20
	if err := s.alerts.Save(c); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scenario string
		count    int
	}{{"healthy", 1}, {"empty", 0}} {
		var dashboard dashboardResponse
		body := sendControl(t, s, "GET", "/api/dashboard?scenario="+tc.scenario, nil, 200)
		if err := json.Unmarshal(body, &dashboard); err != nil || dashboard.AlertCount != tc.count {
			t.Fatalf("%s: dashboard count %d, want %d: %v", tc.scenario, dashboard.AlertCount, tc.count, err)
		}
	}
}

func TestAlertMutationsRequireLocalPrimaryAndCSRF(t *testing.T) {
	m, err := alerts.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v := m.View(true)
	raw, _ := json.Marshal(alertSettings(v))
	for _, tc := range []struct {
		name                        string
		remote, header              string
		readonly, secondary, noCSRF bool
	}{
		{name: "remote", remote: "192.0.2.1:9001"},
		{name: "forwarded", header: "X-Forwarded-For"},
		{name: "cloudflare", header: "CF-Connecting-IP"},
		{name: "read-only", readonly: true},
		{name: "secondary", secondary: true},
		{name: "CSRF", noCSRF: true},
		{name: "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.FileConfig{}
			cfg.Listeners.Control.ReadOnly = tc.readonly
			s := NewServer(ServerOptions{Alerts: m, AllowAlertChanges: !tc.secondary, Config: cfg})
			do := func(method, path string, body []byte, want int) []byte {
				t.Helper()
				req := httptest.NewRequest(method, "http://127.0.0.1"+path, bytes.NewReader(body))
				req.RemoteAddr = "127.0.0.1:9000"
				if tc.remote != "" {
					req.RemoteAddr = tc.remote
				}
				if tc.header != "" {
					req.Header.Set(tc.header, "127.0.0.1")
				}
				if !tc.noCSRF {
					req.Header.Set("X-Conduit-CSRF", s.csrfToken)
				}
				w := httptest.NewRecorder()
				s.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("%s returned %d, expected %d", path, w.Code, want)
				}
				return w.Body.Bytes()
			}
			state := alertView(t, do("GET", "/api/alerts", nil, 200))
			if state.CanEdit != (tc.name == "local" || tc.noCSRF) {
				t.Fatal("incorrect write capability")
			}
			if tc.name != "local" {
				do("POST", "/api/alerts", raw, 403)
				do("POST", "/api/alerts/test", nil, 403)
				return
			}
			for _, bad := range []string{`{"secret-webhook-token":"unexpected"}`, string(raw) + " {}", strings.Repeat(" ", 257<<10) + string(raw)} {
				if bytes.Contains(do("POST", "/api/alerts", []byte(bad), 400), []byte("secret-webhook-token")) {
					t.Fatal("echoed invalid data")
				}
			}
			saved := alertView(t, do("POST", "/api/alerts", raw, 200))
			body, _ := json.Marshal(map[string]string{"revision": saved.Revision, "webhookId": "hook"})
			queued := alertView(t, do("POST", "/api/alerts/test", body, 200))
			if queued.Simulated || len(queued.History) != 1 || queued.History[0].Deliveries[0].Status != "pending" {
				t.Fatal("test must queue locally")
			}
			for _, path := range []string{"/api/dashboard", "/api/snapshot", "/api/alerts"} {
				out := do("GET", path, nil, 200)
				if bytes.Contains(out, []byte("secret-")) || bytes.Contains(out, []byte("private-destination-path")) {
					t.Errorf("secret leak via %s", path)
				}
			}
		})
	}
}
