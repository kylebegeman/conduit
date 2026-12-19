package alerts

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateWebhookURL(t *testing.T) {
	for _, endpoint := range []string{
		"https://unresolvable.invalid",
		"HTTPS://Hooks.Example.com.:8443/a%23b?signature=value",
		"https://8.8.8.8/path",
		"https://[2606:4700:4700::1111]:443",
	} {
		if err := validateWebhookURL(endpoint); err != nil {
			t.Errorf("rejected %q: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{
		"", "/relative", "https:opaque", "http://example.com", "https://:443",
		"https://@example.com", "https://user:private@example.com",
		"https://example.com/path#fragment", "https://example.com/#",
		"https://example.com:", "https://example.com:0", "https://example.com:65536",
		"https://example.com:abc", "https://example.com/%zz", "https://bad host.com",
		"https://localhost", "https://LOCALHOST.:443", "https://hooks.LocalHost.",
		"https://127.1", "https://2130706433", "https://0x7f000001",
		"https://0177.0.0.1", "https://127.0.0.1.", "https://[2606:4700::1%25en0]",
	} {
		if err := validateWebhookURL(endpoint); err != errInvalidWebhookURL {
			t.Errorf("expected safe validation error for %q, got %v", endpoint, err)
		}
	}
}

func TestWebhookRejectsSpecialAddresses(t *testing.T) {
	for _, address := range []string{
		"0.1.2.3", "10.1.2.3", "100.64.0.1", "100.127.255.255", "127.0.0.1",
		"168.63.129.16", "169.254.169.254", "172.31.0.1", "192.0.0.9", "192.0.2.1",
		"192.88.99.1", "192.168.1.1", "198.19.0.1", "198.51.100.1", "203.0.113.1",
		"224.1.2.3", "240.1.2.3", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "::ffff:100.64.0.1", "::10.1.2.3",
		"64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "2001::1", "2001:2::1",
		"2001:db8::1", "2002:7f00:1::", "3fff::1", "fc00::1", "fe80::1", "ff02::1",
	} {
		endpoint := "https://" + net.JoinHostPort(address, "443")
		if validateWebhookURL(endpoint) == nil {
			t.Errorf("accepted unsafe address %s", address)
		}
	}
	status, retry, _, err := postWebhook(t.Context(), nil, "https://user:private@localhost/%zz", "private", "event", nil, time.Now())
	if status != 0 || retry || err != errInvalidWebhookURL {
		t.Fatalf("invalid endpoint returned (%d, %v, %v)", status, retry, err)
	}
}

func TestWebhookSignedDelivery(t *testing.T) {
	const endpoint = "https://hooks.example.com:8443/a%2Fb?key=private"
	const secret = "raw_test_secret-123"
	const body = "{ \"alert\": \"quota\" }\n"
	now := time.Unix(1735689600, 987654321)
	for _, tc := range []struct {
		code      int
		ok, retry bool
	}{
		{200, true, false}, {204, true, false}, {299, true, false},
		{301, false, false}, {307, false, false}, {400, false, false},
		{408, false, true}, {429, false, true}, {500, false, true},
		{599, false, true}, {600, false, false},
	} {
		t.Run(strconv.Itoa(tc.code), func(t *testing.T) {
			var lookups, dials, requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodPost || r.Host != "hooks.example.com:8443" ||
					r.TLS.ServerName != "hooks.example.com" || r.RequestURI != "/a%2Fb?key=private" {
					t.Error("original method, authority, TLS name or request target not preserved")
				}
				got, err := io.ReadAll(r.Body)
				if err != nil || string(got) != body {
					t.Error("body bytes changed")
				}
				for name, want := range map[string]string{
					"Content-Type":        "application/json",
					"X-Conduit-Event-ID":  "event-123",
					"X-Conduit-Timestamp": "1735689600",
					// Independent HMAC fixture includes the trailing newline.
					"X-Conduit-Signature": "sha256=38c618a6514c247e07715f358ac97ea2fa7c0c08c44a2bd2f065856c8659ad01",
				} {
					if r.Header.Get(name) != want {
						t.Errorf("unexpected %s header", name)
					}
				}
				w.Header().Set("Location", "https://other.example.com/peer-private")
				w.WriteHeader(tc.code)
				if !tc.ok {
					io.WriteString(w, "peer-private")
				}
			}))
			defer server.Close()

			lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				if _, bounded := ctx.Deadline(); !bounded || network != "ip" || host != "hooks.example.com" {
					t.Error("unexpected or unbounded lookup")
				}
				if lookups.Add(1) != 1 {
					return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8")}, nil
			}
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				if _, bounded := ctx.Deadline(); !bounded || network != "tcp" || addr != "8.8.8.8:8443" {
					t.Error("expected bounded dial to pinned public IP and configured port")
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
			}
			transport := newWebhookTransport(lookup, dial)
			if transport.Proxy != nil {
				t.Fatal("webhook transport permits proxies")
			}
			transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			status, retry, _, err := postWebhook(t.Context(), transport, endpoint, secret, "event-123", []byte(body), now)
			if status != tc.code || retry != tc.retry || (err == nil) != tc.ok {
				t.Fatalf("unexpected delivery result (%d, %v, %v)", status, retry, err)
			}
			if err != nil && (strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), secret)) {
				t.Error("delivery error exposed private data")
			}
			if lookups.Load() != 1 || dials.Load() != 1 || requests.Load() != 1 {
				t.Error("expected one lookup, one dial and one request")
			}
		})
	}
}

func TestWebhookNetworkErrors(t *testing.T) {
	public := netip.MustParseAddr("2606:4700:4700::1111")
	private := netip.MustParseAddr("::ffff:169.254.169.254")
	rawErr := errors.New("private transport information")
	for _, tc := range []struct {
		name            string
		ips             []netip.Addr
		lookupErr       error
		wantDial, retry bool
	}{
		{"unsafe", []netip.Addr{private}, nil, false, false},
		{"mixed", []netip.Addr{public, private}, nil, false, false},
		{"empty", nil, nil, false, true},
		{"lookup failure", nil, rawErr, false, true},
		{"dial failure", []netip.Addr{public}, nil, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dialed atomic.Bool
			transport := newWebhookTransport(
				func(context.Context, string, string) ([]netip.Addr, error) { return tc.ips, tc.lookupErr },
				func(_ context.Context, _, addr string) (net.Conn, error) {
					dialed.Store(true)
					if addr != "[2606:4700:4700::1111]:443" {
						t.Errorf("incorrect IPv6 address or port %q", addr)
					}
					return nil, rawErr
				},
			)
			status, retry, _, err := postWebhook(t.Context(), transport, "https://private.example.com/", "private", "id", nil, time.Now())
			if status != 0 || retry != tc.retry || err == nil || dialed.Load() != tc.wantDial {
				t.Fatalf("unexpected result (%d, %v, %v), dialed %v", status, retry, err, dialed.Load())
			}
			if strings.Contains(err.Error(), "private") || errors.Is(err, rawErr) {
				t.Error("returned raw network error or endpoint")
			}
		})
	}
}

type webhookRoundTripFunc func(*http.Request) (*http.Response, error)

func (f webhookRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestWebhookDeadlineAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := webhookRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 10*time.Second {
			t.Error("request lacks a bounded deadline")
		}
		cancel()
		if !errors.Is(r.Context().Err(), context.Canceled) {
			t.Error("request ignored caller cancellation")
		}
		return nil, r.Context().Err()
	})
	status, retry, _, err := postWebhook(ctx, transport, "https://example.com/", "secret", "id", nil, time.Now())
	if status != 0 || !retry || err == nil {
		t.Fatalf("unexpected cancellation result (%d, %v, %v)", status, retry, err)
	}
}

func TestDeliveryHonorsRetryAfterAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		header string
		delay  time.Duration
	}{
		{"54", 54 * time.Second}, {"1", 15 * time.Second}, {"invalid", 15 * time.Second}, {"1800", 0},
	} {
		t.Run(tc.header, func(t *testing.T) {
			dir := t.TempDir()
			m := openTestManager(t, dir)
			if err := m.Save(testConfig(m)); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			if err := m.Test(m.View(true).Revision, "home", now); err != nil {
				t.Fatal(err)
			}
			j, ok := m.nextJob(now, nil)
			if !ok {
				t.Fatal("missing webhook test")
			}
			result := j.send(t.Context(), webhookRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {tc.header}}, Body: http.NoBody}, nil
			}))
			if err := m.finish(result, now); err != nil {
				t.Fatal(err)
			}
			m = openTestManager(t, dir)
			d := m.View(false).History[0].Deliveries[0]
			if tc.delay == 0 {
				if d.Status != "failed" || d.NextAttemptAt != nil {
					t.Fatalf("retried past delivery lifetime: %+v", d)
				}
				return
			}
			if d.Status != "retrying" || d.NextAttemptAt == nil || !d.NextAttemptAt.Equal(now.Add(tc.delay)) {
				t.Fatalf("unexpected retry: %+v", d)
			}
			if _, ok := m.nextJob(now.Add(tc.delay-time.Nanosecond), nil); ok {
				t.Fatal("retry escaped early")
			}
			if _, ok := m.nextJob(now.Add(tc.delay), nil); !ok {
				t.Fatal("lost retry")
			}
		})
	}
}
