package alerts

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestCreditRuleToSignedReceiverAndRecovery(t *testing.T) {
	dir := t.TempDir()
	m := openTestManager(t, dir)
	c := testConfig(m)
	c.Rules[0].Desktop = false
	if err := m.Save(c); err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 4)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		var e Event
		if json.Unmarshal(body, &e) != nil || e.ID == "" || e.ID != r.Header.Get("X-Conduit-Event-ID") || strings.Contains(string(body), "private") || e.Account != "" || e.Name != "" {
			t.Error("unsafe or malformed payload")
		}
		mac := hmac.New(sha256.New, []byte(c.Webhooks[0].Secret))
		mac.Write([]byte(r.Header.Get("X-Conduit-Timestamp") + "."))
		mac.Write(body)
		if r.Header.Get("X-Conduit-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("invalid signature")
		}
		select {
		case events <- e:
		default:
			t.Error("duplicate deliveries")
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	tr := newWebhookTransport(
		func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, receiver.Listener.Addr().String())
		})
	tr.TLSClientConfig = receiver.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	m.transport = tr
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, nil, nil, slog.Default()) }()
	defer func() { cancel(); <-done }()
	for _, step := range []struct {
		balance float64
		phase   string
	}{{9980, "firing"}, {15000, "recovered"}} {
		now := time.Now()
		for range 2 {
			if err := m.Observe(testReading(now, step.balance), nil, nil, now); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case got := <-events:
			if got.Phase != step.phase || got.Kind != "low_credits" || got.Value == nil || *got.Value != step.balance {
				t.Fatalf("unexpected delivery %+v", got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing delivery", step.phase)
		}
		deadline := time.Now().Add(3 * time.Second)
		for m.View(true).History[0].Deliveries[0].Status != "delivered" {
			if time.Now().After(deadline) {
				t.Fatal("delivery result missing")
			}
			time.Sleep(time.Millisecond)
		}
	}
	v := openTestManager(t, dir).View(true)
	if len(v.History) != 2 || v.History[0].IncidentID != v.History[1].ID || len(v.Active) != 0 || len(events) != 0 || v.History[0].Deliveries[0].HTTPStatus != 204 {
		t.Fatalf("unexpected history %+v", v)
	}
}
