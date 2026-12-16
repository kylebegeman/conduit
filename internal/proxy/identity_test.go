package proxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestCredentialDeviceAndUpstreamIdentity(t *testing.T) {
	r := httptest.NewRequest("GET", "http://localhost", nil)
	r.Header.Set("X-Conduit-Device", "spoof")
	r.Header.Set("X-Switchboard-Device", "trusted-hub")
	r.Header.Set("X-Switchboard-Identity", "forged")
	c := &policy.Client{AllowDeviceHeader: true, UpstreamKey: "fixture-secret", NativeIdentity: "app"}
	if extractDevice(r, c) != "trusted-hub" {
		t.Fatal("Loom device overridden")
	}
	c.Device = "bound"
	if extractDevice(r, c) != "bound" {
		t.Fatal("device credential overridden")
	}
	for _, embedded := range []bool{true, false} {
		h := make(http.Header)
		signedIdentity(h, r, &router.Upstream{Kind: "cliproxyapi", Embedded: embedded}, c)
		if embedded {
			if len(h) > 0 {
				t.Fatal("legacy identity escaped")
			}
			continue
		}
		encoded := h.Get("X-Switchboard-Identity")
		raw, err := base64.RawURLEncoding.DecodeString(encoded)
		var v struct {
			Client, Device, ID string
			Version            int
			At                 int64
		}
		if err != nil || json.Unmarshal(raw, &v) != nil || v.Device != "bound" || v.Client != "app" || v.Version != 1 || len(v.ID) != 36 || v.At == 0 {
			t.Fatal("invalid identity")
		}
		mac := hmac.New(sha256.New, []byte(c.UpstreamKey))
		mac.Write([]byte(encoded))
		if hex.EncodeToString(mac.Sum(nil)) != h.Get("X-Switchboard-Signature") {
			t.Fatal("signature mismatch")
		}
	}
}

func TestExternalSocketChargesTurnsAndRechecksRotation(t *testing.T) {
	fc := &config.FileConfig{Upstreams: map[string]config.UpstreamConfig{"local": {URL: "http://localhost"}}, Clients: map[string]config.ClientConfig{"app": {AllowWebSockets: true, Key: "old", RequestsPerDay: 2, TokensPerDay: 5000}}}
	fc.ApplyDefaults()
	m, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := m.Authenticate("old")
	p := socketPolicy{gateway: &Server{policies: m, router: r}, client: c, upstream: r.Default()}
	for _, frame := range []string{`{"type":"response.create","model":"test"}`, `{"type":"response.append"}`} {
		if _, _, err := p.prepare([]byte(frame)); err != nil {
			t.Fatal(err)
		}
		in, out := int64(20), int64(40)
		p.observe([]byte(`{"type":"response.completed"}`), telemetry.TokenUsage{InputTokens: &in, OutputTokens: &out})
	}
	if _, _, err := p.prepare([]byte(`{"type":"response.append"}`)); err == nil {
		t.Fatal("request budget bypass")
	}
	_, _, ledger := m.Snapshot()
	if got := ledger.Clients["app"]; got.Active != 0 || got.Requests != 2 || got.Tokens != 120 {
		t.Fatalf("wrong counters %+v", got)
	}
	cl := fc.Clients["app"]
	cl.Key = "new"
	fc.Clients["app"] = cl
	if err = m.ReloadClients(t.Context(), fc); err != nil {
		t.Fatal(err)
	}
	if _, _, err = p.prepare([]byte(`{"type":"ping"}`)); err == nil {
		t.Fatal("revoked socket still active")
	}
}

func TestSocketCumulativeUsageAndFailedTurns(t *testing.T) {
	fc := &config.FileConfig{Upstreams: map[string]config.UpstreamConfig{"local": {URL: "http://localhost"}}, Clients: map[string]config.ClientConfig{"app": {AllowWebSockets: true, Key: "test", TokensPerDay: 4000}}}
	fc.ApplyDefaults()
	m, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := m.Authenticate("test")
	p := socketPolicy{gateway: &Server{policies: m, router: r}, client: c, upstream: r.Default()}
	start := func() {
		t.Helper()
		if _, _, err := p.prepare([]byte(`{"type":"response.create","model":"test"}`)); err != nil {
			t.Fatal(err)
		}
	}
	start()
	in, out := int64(80), int64(20)
	p.observe([]byte(`{"type":"response.in_progress"}`), telemetry.TokenUsage{InputTokens: &in})
	p.observe([]byte(`{"type":"response.completed"}`), telemetry.TokenUsage{InputTokens: &in, OutputTokens: &out})
	start()
	p.observe([]byte(`{"type":"response.done","response":{"status":"failed"}}`), telemetry.TokenUsage{InputTokens: &in, OutputTokens: &out})
	start()
	over := int64(1200)
	p.observe([]byte(`{"type":"response.in_progress"}`), telemetry.TokenUsage{InputTokens: &over})
	total, failed := p.finish(false)
	if !failed || *total.InputTokens != 1360 || *total.OutputTokens != 40 {
		t.Fatalf("unexpected usage %+v, failed=%t", total, failed)
	}
	_, _, ledger := m.Snapshot()
	if got := ledger.Clients["app"]; got.Active != 0 || got.Requests != 3 || got.Tokens != 2300 {
		t.Fatalf("incorrect charge %+v", got)
	}
}

func TestSocketRespectsListenerAndClientLimits(t *testing.T) {
	for _, tc := range []struct{ listener, client, want int64 }{
		{32 << 20, 8 << 20, 8 << 20},
		{8 << 20, 32 << 20, 8 << 20},
		{64 << 20, 64 << 20, 64 << 20},
		{128 << 20, 128 << 20, 128 << 20},
		{256 << 20, 256 << 20, 128 << 20},
		{32 << 20, 0, 32 << 20},
	} {
		s := &Server{maxBodyBytes: tc.listener}
		if got := s.socketReadLimit(&policy.Client{MaxBodyBytes: tc.client}); got != tc.want {
			t.Fatalf("limits %+v: got %d", tc, got)
		}
	}
}
