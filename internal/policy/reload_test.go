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

func TestDefaultAccessDoesNotBecomeAuthenticatedOnReload(t *testing.T) {
	for _, change := range []string{"new client", "new device"} {
		t.Run(change, func(t *testing.T) {
			fc := &config.FileConfig{Clients: map[string]config.ClientConfig{"user": {Key: "fixture"}}}
			fc.Listeners.Local.DefaultClient = "user"
			fc.ApplyDefaults()
			m, err := NewManager(t.Context(), fc, nil)
			if err != nil {
				t.Fatal(err)
			}
			implicit, ok := m.ResolveRequest("placeholder", false)
			if !ok || implicit == nil {
				t.Fatal("missing default")
			}
			implicit, ok = m.RefreshClient(implicit)
			if !ok {
				t.Fatal("failed to refresh implicit client")
			}
			explicit, _ := m.ResolveRequest("fixture", false)
			first := mustAdmit(t, m, implicit, 0)
			second := mustAdmit(t, m, explicit, 0)
			defer first.Settle(nil, false)
			defer second.Settle(nil, false)
			if change == "new client" {
				fc.Clients["other"] = config.ClientConfig{Key: "other"}
			} else {
				c := fc.Clients["user"]
				c.DeviceKeys = map[string]string{"tablet": "tablet"}
				fc.Clients["user"] = c
			}
			if err = m.ReloadClients(t.Context(), fc); err != nil {
				t.Fatal(err)
			}
			if _, ok := m.RefreshClient(implicit); ok || first.Revalidate("test") == nil {
				t.Fatal("default client inherited authenticated access")
			}
			if _, refusal := m.Admit(implicit, 0); refusal == nil {
				t.Fatal("stale default admitted")
			}
			if _, ok := m.RefreshClient(explicit); !ok || second.Revalidate("test") != nil {
				t.Fatal("authenticated client was revoked")
			}
		})
	}
}

func TestAnonymousLeaseCannotSkipNewDefaultPolicy(t *testing.T) {
	fc := &config.FileConfig{}
	m, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	lease := mustAdmit(t, m, nil, 0)
	defer lease.Settle(nil, false)
	fc.Clients = map[string]config.ClientConfig{"user": {AllowedModels: &[]string{}}}
	fc.Listeners.Local.DefaultClient = "user"
	if err = m.ReloadClients(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	if lease.Revalidate("test") == nil {
		t.Fatal("anonymous lease bypassed default policy")
	}
	if _, refusal := m.Admit(nil, 0); refusal == nil {
		t.Fatal("anonymous socket bypassed default policy")
	}
	if cl, ok := m.ResolveRequest("", false); !ok || cl == nil || cl.AllowedModels == nil {
		t.Fatal("default client is not applied")
	}
}

func TestDecodePoliciesRejectsAmbiguousLimits(t *testing.T) {
	for _, fields := range []string{
		`"allowedModels":[],"allowedModels":null,"tokensPerDay":20`,
		`"allowedModels":[],"tokensPerDay":20,"TokensPerDay":0`,
		`"allowedModels":[],"tokensPerDay":20,"tokensPerD\u0061y":0`,
	} {
		raw := []byte(`{"version":1,"maxConcurrent":2,"interactiveReserved":0,"clients":{"app":{` + fields + `,"requestsPerDay":1,"maxConcurrent":1,"maxOutputTokens":10}}}`)
		var out MutablePoliciesFile
		if DecodePolicies(raw, &out) == nil {
			t.Error("accepted a repeated client limit")
		}
	}
}
