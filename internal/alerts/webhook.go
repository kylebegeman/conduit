package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errInvalidWebhookURL = errors.New("webhook requires a public HTTPS endpoint without credentials or fragments")

// Require a fully qualified DNS name with an alphabetic start to the final
// label. This also excludes legacy numeric IP forms such as 127.1 and 0x7f000001.
var webhookDNSName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// validateWebhookURL runs when saving the endpoint, without resolving it.
func validateWebhookURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" ||
		strings.Contains(raw, "#") || strings.HasSuffix(u.Host, ":") {
		return errInvalidWebhookURL
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return errInvalidWebhookURL
		}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		if !publicWebhookIP(ip) {
			return errInvalidWebhookURL
		}
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if len(host) > 253 || !webhookDNSName.MatchString(host) || strings.HasSuffix(host, ".localhost") {
		return errInvalidWebhookURL
	}
	return nil
}

// IsGlobalUnicast includes private, reserved and documentation addresses.
// Restrict IPv6 to allocated global unicast space, excluding transition
// mechanisms and other special-purpose networks within it.
var webhookIPv6Unicast = netip.MustParsePrefix("2000::/3")
var webhookSpecialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure virtual platform address
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3ffe::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicWebhookIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !webhookIPv6Unicast.Contains(ip)) {
		return false
	}
	for _, prefix := range webhookSpecialNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func newWebhookTransport(
	lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, string, string) (net.Conn, error),
) *http.Transport {
	return &http.Transport{
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
		TLSHandshakeTimeout:    5 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			// The transport can detach dials from the request deadline.
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errInvalidWebhookURL
			}
			ips, err := lookup(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("webhook lookup failed")
			}
			// Reject mixed answers. Pin the connection to the checked IP,
			// leaving the original hostname intact for TLS and the Host header.
			for _, ip := range ips {
				if !publicWebhookIP(ip) {
					return nil, errInvalidWebhookURL
				}
			}
			return dial(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
		},
	}
}

func postWebhook(ctx context.Context, endpoint, secret, eventID string, body []byte, now time.Time) (status int, retry bool, err error) {
	transport := newWebhookTransport(net.DefaultResolver.LookupNetIP, (&net.Dialer{}).DialContext)
	return postWebhookWithTransport(ctx, transport, endpoint, secret, eventID, body, now)
}

func postWebhookWithTransport(ctx context.Context, transport http.RoundTripper, endpoint, secret, eventID string, body []byte, now time.Time) (int, bool, error) {
	if err := validateWebhookURL(endpoint); err != nil {
		return 0, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, false, errInvalidWebhookURL
	}
	timestamp := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conduit-Event-ID", eventID)
	req.Header.Set("X-Conduit-Timestamp", timestamp)
	req.Header.Set("X-Conduit-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))

	// RoundTrip performs a single exchange without following redirects.
	// Neither transport errors nor response text are safe to persist.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		if errors.Is(err, errInvalidWebhookURL) {
			return 0, false, errInvalidWebhookURL
		}
		return 0, true, errors.New("webhook delivery failed")
	}
	resp.Body.Close()
	status := resp.StatusCode
	if status >= 200 && status < 300 {
		return status, false, nil
	}
	retry := status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || (status >= 500 && status < 600)
	return status, retry, errors.New("webhook returned an unsuccessful status")
}
