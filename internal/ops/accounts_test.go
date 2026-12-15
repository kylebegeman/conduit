package ops

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/pool"
)

func TestProviderAndArchiveControlValidation(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	for _, path := range []string{"/api/providers/name", "/api/accounts/name", "/api/accounts/connect"} {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s without CSRF returned %d", path, w.Code)
		}
	}
	for _, body := range []map[string]any{
		{"provider": "codex"}, {"provider": "unknown", "displayName": "Work"},
		{"provider": "codex", "displayName": "Line\nbreak"},
		{"provider": "codex", "displayName": strings.Repeat("é", 61)},
	} {
		sendControl(t, s, "POST", "/api/providers/name", body, 400)
	}
	sendControl(t, s, "POST", "/api/accounts/connect", map[string]string{"action": "archive", "account": "unknown.json"}, 404)
	sendControl(t, s, "POST", "/api/accounts/connect", map[string]string{"action": "restore", "account": "codex-pro.json"}, 409)
	sendControl(t, s, "POST", "/api/providers/name", map[string]string{"provider": "Codex", "displayName": "  Équipe  "}, 200)
	var list struct {
		Providers []struct{ ID, Name, DisplayName string }
	}
	raw := sendControl(t, s, "GET", "/api/providers", nil, 200)
	if json.Unmarshal(raw, &list) != nil || len(list.Providers) != 4 ||
		list.Providers[1].ID != "codex" || list.Providers[1].Name != "Équipe" || list.Providers[1].DisplayName != "Équipe" ||
		list.Providers[2].Name != "Google" {
		t.Fatalf("provider names: %s", raw)
	}
	sendControl(t, s, "POST", "/api/providers/name", map[string]string{"provider": "codex", "displayName": "  "}, 200)
	if got := sendControl(t, s, "GET", "/api/providers", nil, 200); bytes.Contains(got, []byte("Équipe")) || !bytes.Contains(got, []byte(`"name":"Codex"`)) {
		t.Fatalf("provider reset: %s", got)
	}
}

func TestAccountMembershipAcrossControlViews(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true})
	get := func(path string) []byte {
		return sendControl(t, s, "GET", path, nil, 200)
	}
	dashboard := func() dashboardResponse {
		t.Helper()
		var d dashboardResponse
		if err := json.Unmarshal(get("/api/dashboard"), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	const account = "codex-pro.json"
	const alias = "Project bench"
	const provider = "Engineering subscriptions"
	sendControl(t, s, "POST", "/api/providers/name", map[string]string{"provider": "codex", "displayName": provider}, 200)
	sendControl(t, s, "POST", "/api/accounts/name", map[string]string{"account": account, "displayName": alias}, 200)
	d := dashboard()
	if d.Pool.ProviderNames.Label(pool.ProviderCodex) != provider ||
		!slices.ContainsFunc(d.ResetWindows, func(n pool.ResetWindowNotice) bool { return n.Account == account && n.DisplayName == alias }) ||
		!bytes.Contains(get("/api/v1/availability"), []byte(alias)) {
		t.Fatal("name changes did not reach dashboard, reset notices and model decisions")
	}
	sendControl(t, s, "POST", "/api/v1/overrides", overrideRequest{Op: "pause", Account: "claude-work.json"}, 200)
	out := sendControl(t, s, "POST", "/api/v1/overrides", overrideRequest{Op: "pin", Account: alias, AllowCredits: true}, 200)
	if !bytes.Contains(out, []byte(provider)) {
		t.Fatal("routing summary omitted provider name")
	}
	change := func(action, id string, want int) {
		t.Helper()
		sendControl(t, s, "POST", "/api/accounts/connect", map[string]string{"action": action, "account": id}, want)
	}
	history := "/api/limits/history?account=" + account
	readings := get(history)
	change("archive", "pro2@example.test", 200)
	change("archive", account, 409)
	sendControl(t, s, "POST", "/api/v1/recheck", map[string]string{"account": account}, 404)
	after := dashboard()
	if len(after.Pool.Accounts) != len(d.Pool.Accounts)-1 || len(after.Pool.ArchivedAccounts) != 1 ||
		after.Pool.ArchivedAccounts[0].DisplayName != alias || after.Pool.ArchivedAccounts[0].ArchivedAt == "" ||
		len(after.Overrides) != 1 || after.Overrides[0].Account != "claude-work.json" ||
		slices.ContainsFunc(after.ResetWindows, func(n pool.ResetWindowNotice) bool { return n.Account == account }) ||
		!bytes.Equal(readings, get(history)) || !bytes.Contains(readings, []byte(`"provider":"codex"`)) {
		t.Fatal("archive did not preserve history, labels or unrelated rules, or leaked a reset")
	}
	for _, path := range []string{"/api/v1/availability", "/api/v1/usage", "/api/snapshot"} {
		raw := get(path)
		if bytes.Contains(raw, []byte(account)) || bytes.Contains(raw, []byte(alias)) || bytes.Contains(raw, []byte("pro2@example.test")) {
			t.Fatalf("archived identity leaked into %s", path)
		}
		if bytes.Contains(raw, []byte(provider)) != (path != "/api/snapshot") {
			t.Fatalf("incorrect provider name visibility in %s", path)
		}
	}
	raw := get("/api/accounts/archived")
	if !bytes.Contains(raw, []byte(alias)) || bytes.Contains(raw, []byte("authIndex")) || bytes.Contains(raw, []byte("usage")) {
		t.Fatal("archive should return only identifying details and archive time")
	}
	sendControl(t, s, "POST", "/api/accounts/name", map[string]string{"account": "claude-work.json", "displayName": account}, 200)
	sendControl(t, s, "POST", "/api/v1/overrides", overrideRequest{Op: "pause", Account: account}, 404)
	sendControl(t, s, "POST", "/api/v1/overrides", overrideRequest{Op: "clear"}, 200)
	if len(dashboard().Pool.ArchivedAccounts) != 1 {
		t.Fatal("going back to automatic restored an account")
	}
	sendControl(t, s, "POST", "/api/accounts/name", map[string]string{"account": alias, "displayName": "Later"}, 200)
	change("restore", "Later", 200)
	restored := dashboard()
	a, err := restored.Pool.FindActiveAccount(account)
	if err != nil || a.Provider != pool.ProviderCodex || a.DisplayName != "Later" || a.Manual != nil ||
		len(restored.Pool.ArchivedAccounts) != 0 || !bytes.Contains(get("/api/v1/availability"), []byte("Later")) {
		t.Fatalf("incorrect restored account: %+v %v", a, err)
	}

	for _, a := range restored.Pool.Accounts {
		change("archive", a.ID, 200)
	}
	empty := dashboard()
	if len(empty.Pool.Accounts) != 0 || empty.Pool.Accounts == nil || empty.Availability == nil ||
		len(empty.Availability) != 0 || empty.ResetWindows == nil || len(empty.ResetWindows) != 0 ||
		len(empty.Pool.ArchivedAccounts) != len(restored.Pool.Accounts) {
		t.Fatal("last account archive broke the empty dashboard")
	}
	change("restore", account, 200)
	if len(dashboard().Pool.Accounts) != 1 {
		t.Fatal("could not restore from an empty pool")
	}
}
