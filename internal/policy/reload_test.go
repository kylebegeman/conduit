package policy

import (
	"encoding/json"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestReloadRevokesOneDeviceAndPreservesSharedLedger(t *testing.T) {
	ctx := t.Context()
	c := config.ClientConfig{Key: "fixture-personal", DeviceKeys: map[string]string{"desktop": "fixture-desktop", "phone": "fixture-phone"}, RequestsPerDay: 2}
	fc := &config.FileConfig{StateDir: t.TempDir(), Clients: map[string]config.ClientConfig{"personal": c}}
	fc.Listeners.Local.DefaultClient = "personal"
	fc.ApplyDefaults()
	m, err := NewManager(ctx, fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.ResolveRequest("invalid", false); ok {
		t.Fatal("unknown device gained the default client")
	}
	desktop, ok := m.Authenticate("fixture-desktop")
	if !ok || desktop.Device != "desktop" {
		t.Fatal("missing device")
	}
	phone, _ := m.Authenticate("fixture-phone")
	lease, refusal := m.Admit(desktop, 0)
	if refusal != nil {
		t.Fatal(refusal)
	}
	c.DeviceKeys["desktop"] = "fixture-phone"
	if m.ReloadClients(ctx, fc) == nil {
		t.Fatal("duplicate accepted")
	}
	if lease.Revalidate("gpt") != nil {
		t.Fatal("failed reload changed the live policy")
	}
	c.DeviceKeys["desktop"] = "fixture-replacement"
	if err := m.ReloadClients(ctx, fc); err != nil {
		t.Fatal(err)
	}
	if lease.Revalidate("gpt") == nil {
		t.Fatal("revoked credential could retry")
	}
	if _, ok := m.RefreshClient(desktop); ok {
		t.Fatal("socket acquired parent identity")
	}
	if _, ok := m.Authenticate("fixture-desktop"); ok {
		t.Fatal("old key still accepted")
	}
	if _, ok := m.RefreshClient(phone); !ok {
		t.Fatal("unrelated credential disrupted")
	}
	if _, r := m.Admit(desktop, 0); r == nil {
		t.Fatal("cached credential accepted")
	}
	if m.ActiveRequests() != 1 {
		t.Fatal("stream reservation lost")
	}
	lease.Settle(nil, true)
	next, r := m.Admit(phone, 0)
	if r != nil {
		t.Fatal(r)
	}
	next.Settle(nil, true)
	fresh, _ := m.Authenticate("fixture-replacement")
	if _, r := m.Admit(fresh, 0); r == nil || r.Reason != "requests" {
		t.Fatal("device rotation reset shared budget")
	}
	m.Flush()
	restart, err := NewManager(ctx, fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, ledger := restart.Snapshot()
	if ledger.Clients["personal"].Requests != 2 {
		t.Fatal("incorrect persisted ledger")
	}
}

func TestReloadPreservesIndependentDashboardFields(t *testing.T) {
	fc := &config.FileConfig{StateDir: t.TempDir(), Clients: map[string]config.ClientConfig{"app": {Key: "fixture", RequestsPerDay: 100}}}
	fc.ApplyDefaults()
	m, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	pols, rev, _ := m.Snapshot()
	c := pols.Clients["app"]
	c.RequestsPerDay = 60
	c.MaxOutputTokens = 1000
	pols.Clients["app"] = c
	if _, err = m.ApplyMutablePolicies(pols, rev); err != nil {
		t.Fatal(err)
	}
	cl := fc.Clients["app"]
	cl.RequestsPerDay = 10
	fc.Clients["app"] = cl
	if err = m.ReloadClients(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, manager := range []*Manager{m, restarted} {
		current, _ := manager.CurrentClient("app")
		if current.RequestsPerDay != 10 || current.MaxOutputTokens != 1000 {
			t.Fatal("policy precedence incorrect")
		}
	}
	var out MutablePoliciesFile
	if DecodePolicies([]byte(`{"version":1,"maxConcurrent":0,"interactiveReserved":0,"clients":{"app":{"credits":"preserve"}}}`), &out) == nil {
		t.Fatal("omitted budgets became unlimited")
	}
	data, _ := json.Marshal(pols)
	if err := DecodePolicies(data, &out); err != nil {
		t.Fatal(err)
	}
}

func TestNoFallbackAcrossClientProfiles(t *testing.T) {
	fc := &config.FileConfig{Clients: map[string]config.ClientConfig{"personal": {Key: "personal"}, "app": {Key: "app"}}}
	fc.Listeners.Local.DefaultClient = "personal"
	m, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "unknown"} {
		if _, ok := m.ResolveRequest(key, false); ok {
			t.Fatal("unexpected default access")
		}
	}
}

func TestAnonymousLeaseCannotOutliveAuthReload(t *testing.T) {
	fc := &config.FileConfig{}
	m, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	lease, r := m.Admit(nil, 0)
	if r != nil {
		t.Fatal(r)
	}
	defer lease.Settle(nil, false)
	fc.Clients = map[string]config.ClientConfig{"app": {Key: "fixture"}}
	if err = m.ReloadClients(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	if _, r = m.Admit(nil, 0); r == nil || lease.Revalidate("test") == nil {
		t.Error("anonymous dispatch survived transition to authenticated mode")
	}
}
