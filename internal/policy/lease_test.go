package policy

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

func budgetConfig(t *testing.T, requests int, tokens int64) *config.FileConfig {
	t.Helper()
	return &config.FileConfig{
		StateDir: t.TempDir(),
		Clients: map[string]config.ClientConfig{
			"client-a": {
				RequestsPerDay: requests, TokensPerDay: tokens,
				AllowedModels: &[]string{"model-a"}, ProviderPins: map[string]string{"model-*": "provider/"},
				Routes: []string{"chat"}, MaxOutputTokens: 100,
			},
		},
	}
}

func openBudget(t *testing.T, fc *config.FileConfig, now *time.Time) (*Manager, *Client) {
	t.Helper()
	m, err := NewManager(context.Background(), fc, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	client, ok := m.CurrentClient("client-a")
	if !ok {
		t.Fatal("missing client")
	}
	return m, client
}

func mustAdmit(t *testing.T, m *Manager, client *Client, reserve int64) *Lease {
	t.Helper()
	l, err := m.Admit(client, reserve)
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	return l
}

func checkCounter(t *testing.T, m *Manager, want ClientCounter) {
	t.Helper()
	_, _, snapshot := m.Snapshot()
	if got := snapshot.Clients["client-a"]; got != want || m.ActiveRequests() != want.Active {
		t.Fatalf("counter %+v (active total %d), want %+v", got, m.ActiveRequests(), want)
	}
}

func TestConcurrentLastAdmissionsAndDuplicateSettlement(t *testing.T) {
	for _, tc := range []struct {
		name     string
		requests int
		tokens   int64
	}{
		{"requests", 4, 1_000},
		{"tokens", 100, 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := budgetConfig(t, tc.requests, tc.tokens)
			now := time.Unix(1_700_000_000, 0)
			m, client := openBudget(t, fc, &now)
			start := make(chan struct{})
			admitted := make(chan *Lease, 32)
			var wg sync.WaitGroup
			for range cap(admitted) {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					lease, refusal := m.Admit(client, 10)
					if refusal == nil {
						admitted <- lease
					} else if refusal.Reason != tc.name || lease != nil {
						t.Errorf("admit: %v", refusal)
					}
				}()
			}
			close(start)
			wg.Wait()
			close(admitted)
			checkCounter(t, m, ClientCounter{Requests: 4, Active: 4, ReservedTokens: 40})
			for lease := range admitted {
				for range 5 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						lease.Settle(nil, false)
					}()
				}
			}
			wg.Wait()
			want := ClientCounter{Requests: 4, Tokens: 40}
			checkCounter(t, m, want)
			m, client = openBudget(t, fc, &now)
			checkCounter(t, m, want)
			if _, refusal := m.Admit(client, 1); refusal == nil || refusal.Reason != tc.name {
				t.Fatalf("restarted budget: %v", refusal)
			}
		})
	}
}

func TestLeaseRetryUsesLivePolicyWithoutChargingAgain(t *testing.T) {
	fc := budgetConfig(t, 2, 20)
	fc.Resources = config.ResourcesConfig{MaxConcurrent: 3, InteractiveReserved: 1}
	now := time.Unix(1_700_000_000, 0)
	m, client := openBudget(t, fc, &now)
	if unknown, ok := m.CurrentClient("unknown"); ok || unknown != nil {
		t.Fatal("found unconfigured client")
	}
	one := mustAdmit(t, m, client, 10)
	two := mustAdmit(t, m, client, 10)
	for range 3 {
		if err := two.Revalidate("model-a"); err != nil {
			t.Fatalf("retry at exact limits: %v", err)
		}
	}
	checkCounter(t, m, ClientCounter{Requests: 2, Active: 2, ReservedTokens: 20})
	m.SetDraining(true)
	if err := two.Revalidate("model-a"); err == nil || err.Type != "maintenance_drain" {
		t.Fatalf("retry while draining: %v", err)
	}
	m.SetDraining(false)

	base, _, _ := m.Snapshot()
	apply := func(p MutableClientPolicy, maxConcurrent, interactiveReserved int) {
		t.Helper()
		next := MutablePoliciesFile{Version: 1, MaxConcurrent: maxConcurrent, InteractiveReserved: interactiveReserved,
			Clients: map[string]MutableClientPolicy{"client-a": p}}
		if _, err := m.ApplyMutablePolicies(next, ""); err != nil {
			t.Fatal(err)
		}
	}
	original := base.Clients["client-a"]
	original.Credits = "inherit"
	for _, tc := range []struct {
		want              string
		maxConc, reserved int
		change            func(*MutableClientPolicy)
	}{
		{"daily_request_budget", 3, 1, func(p *MutableClientPolicy) { p.RequestsPerDay = 1 }},
		{"daily_token_budget", 3, 1, func(p *MutableClientPolicy) { p.TokensPerDay = 19 }},
		{"client_concurrency_limit", 3, 1, func(p *MutableClientPolicy) { p.MaxConcurrent = 1 }},
		{"concurrency_limit", 1, 0, nil},
		{"interactive_slots_reserved", 3, 2, nil},
		{"credits_policy_changed", 3, 1, func(p *MutableClientPolicy) { p.Credits = "preserve" }},
		{"output_limit_changed", 3, 1, func(p *MutableClientPolicy) { p.MaxOutputTokens = 50 }},
		{"model_not_allowed", 3, 1, func(p *MutableClientPolicy) { p.AllowedModels = &[]string{} }},
	} {
		p := original
		if tc.change != nil {
			tc.change(&p)
		}
		apply(p, tc.maxConc, tc.reserved)
		if err := two.Revalidate("model-a"); err == nil || err.Type != tc.want {
			t.Fatalf("retry: got %v, want %s", err, tc.want)
		}
	}
	if pinned, refusal := client.ValidateModel("model-a"); refusal != nil || pinned != "provider/model-a" {
		t.Fatalf("previous snapshot changed: %q, %v", pinned, refusal)
	}
	updated, _ := m.CurrentClient(client.Name)
	if _, refusal := updated.ValidateModel("model-a"); refusal == nil {
		t.Fatal("stale current policy")
	}
	delete(updated.Routes, "chat")
	updated.ProviderPins["model-*"] = "changed/"
	updated.AllowedModels = nil
	updated.RequestsPerDay = 0
	fresh, _ := m.CurrentClient(client.Name)
	if len(fresh.Routes) != 1 || fresh.ProviderPins["model-*"] != "provider/" || fresh.AllowedModels == nil || fresh.RequestsPerDay != 2 {
		t.Fatal("client snapshot shared mutable data")
	}

	one.Settle(nil, false)
	two.Settle(nil, true)
	if err := two.Revalidate("model-a"); err == nil || err.Type != "lease_expired" {
		t.Fatalf("settled retry: %v", err)
	}
	checkCounter(t, m, ClientCounter{Requests: 2, Tokens: 20})
	_, client = openBudget(t, fc, &now)
	if _, refusal := client.ValidateModel("model-a"); refusal == nil {
		t.Fatal("empty allowlist became unrestricted on restart")
	}
}

func TestLeaseSettlementAndOverflow(t *testing.T) {
	fc := budgetConfig(t, 0, math.MaxInt64)
	now := time.Unix(1_700_000_000, 0)
	m, client := openBudget(t, fc, &now)
	for _, reserve := range []int64{0, -1} {
		if _, err := m.Admit(client, reserve); err == nil || err.Reason != "tokens" {
			t.Fatalf("nonpositive hold: %v", err)
		}
	}
	small, large, negative := int64(2), int64(21), int64(-1)
	for _, tc := range []struct {
		usage   *int64
		success bool
	}{
		{nil, true}, {nil, false}, {&small, false}, {&large, false}, {&negative, true}, {&small, true},
	} {
		l := mustAdmit(t, m, client, 10)
		duplicate := *l
		l.Settle(tc.usage, tc.success)
		duplicate.Settle(&large, true)
	}
	checkCounter(t, m, ClientCounter{Requests: 6, Tokens: 63})
	if _, err := m.Admit(client, math.MaxInt64); err == nil || err.Reason != "tokens" {
		t.Fatalf("overflowing hold: %v", err)
	}
	huge := int64(math.MaxInt64)
	mustAdmit(t, m, client, 1).Settle(&huge, true)
	m, client = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 7, Tokens: math.MaxInt64})
	if _, err := m.Admit(client, 1); err == nil || err.Reason != "tokens" {
		t.Fatalf("overflowing usage: %v", err)
	}
}

func TestLeaseRolloverAndClockRollback(t *testing.T) {
	now := time.Date(2026, 3, 1, 23, 59, 59, 0, time.UTC)
	fc := budgetConfig(t, 1, 10)
	fc.Resources.MaxConcurrent = 2
	m, client := openBudget(t, fc, &now)
	old := mustAdmit(t, m, client, 10)
	now = now.Add(time.Second)
	if err := old.Revalidate("model-a"); err == nil || err.Type != "lease_expired" {
		t.Fatalf("prior-day retry: %v", err)
	}
	checkCounter(t, m, ClientCounter{Active: 1})
	fresh := mustAdmit(t, m, client, 10)
	if _, err := m.Admit(client, 1); err == nil || err.Reason != "concurrency" {
		t.Fatalf("previous day's slot lost: %v", err)
	}
	old.Settle(nil, false)
	checkCounter(t, m, ClientCounter{Requests: 1, Active: 1, ReservedTokens: 10})
	now = now.Add(-time.Second)
	if _, err := m.Admit(client, 1); err == nil || err.Type != "accounting_unavailable" {
		t.Fatalf("backwards clock: %v", err)
	}
	if _, err := NewManager(context.Background(), fc, func() time.Time { return now }); err == nil {
		t.Fatal("future-dated ledger bypassed on restart")
	}
	now = now.Add(time.Second)
	fresh.Settle(nil, false)
	checkCounter(t, m, ClientCounter{Requests: 1, Tokens: 10})

	now = now.Add(24 * time.Hour)
	m, _ = openBudget(t, fc, &now)
	m.Flush()
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{})
}

func TestLeaseNewTokenLimitRequiresPositiveReservation(t *testing.T) {
	fc := budgetConfig(t, 3, 0)
	now := time.Unix(1_700_000_000, 0)
	m, stale := openBudget(t, fc, &now)
	lease := mustAdmit(t, m, stale, 0)
	next, revision, _ := m.Snapshot()
	p := next.Clients[stale.Name]
	p.TokensPerDay = 10
	next.Clients[stale.Name] = p
	if _, err := m.ApplyMutablePolicies(next, revision); err != nil {
		t.Fatal(err)
	}
	if err := lease.Revalidate("model-a"); err == nil || err.Reason != "tokens" {
		t.Fatalf("unreserved retry after enabling token limit: %v", err)
	}
	lease.Settle(nil, false)
	if _, err := m.Admit(stale, 0); err == nil || err.Reason != "tokens" {
		t.Fatalf("stale client bypassed new budget: %v", err)
	}
	mustAdmit(t, m, stale, 10).Settle(nil, true)
	checkCounter(t, m, ClientCounter{Requests: 2, Tokens: 10})
}

// A client may be called "anonymous", and "local". Neither may share a row with nobody.
func TestKeylessIsNoClientsName(t *testing.T) {
	valid := func(name string) error {
		fc := &config.FileConfig{
			Upstreams: map[string]config.UpstreamConfig{"pool": {URL: "http://127.0.0.1:1"}},
			Clients:   map[string]config.ClientConfig{name: {Key: "fixture"}},
		}
		fc.ApplyDefaults()
		return fc.Validate()
	}
	if err := valid("anonymous"); err != nil {
		t.Fatal(err)
	}
	if valid(Keyless) == nil {
		t.Errorf("a client can be called %q", Keyless)
	}

	fc := &config.FileConfig{StateDir: t.TempDir()}
	m, err := NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	lease, refusal := m.Admit(nil, 0)
	if refusal != nil {
		t.Fatal(refusal)
	}
	lease.Settle(nil, true)
	if _, _, ledger := m.Snapshot(); len(ledger.Clients) != 1 || ledger.Clients[Keyless].Requests != 1 {
		t.Errorf("counted as %+v", ledger.Clients)
	}
	if client, refusal := m.ClientReadiness(Keyless); client != nil || refusal != nil {
		t.Errorf("without clients: %v, %v", client, refusal)
	}
	fc.Clients = map[string]config.ClientConfig{"anonymous": {Key: "fixture"}}
	if err := m.ReloadClients(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	if _, _, ledger := m.Snapshot(); ledger.Clients["anonymous"].Requests != 0 {
		t.Errorf("a client was charged for requests without a key: %+v", ledger.Clients)
	}
	if _, refusal := m.ClientReadiness(Keyless); refusal == nil {
		t.Error("ready without a key where one is needed")
	}
}
