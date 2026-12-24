package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// Reaching the running server, and saying what went wrong when that fails. Only
// a bare origin is ever printed: a configured address can carry a password or a
// private path.

func bareOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "the configured address"
	}
	return u.Scheme + "://" + u.Host
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// connectionError replaces a transport error, which contains the full URL.
func connectionError(target *url.URL, err error, timeout time.Duration) error {
	origin := bareOrigin(target.String())
	var certificate *tls.CertificateVerificationError
	var network *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("Conduit did not answer at %s within %s. Run conduit doctor", origin, timeout)
	case errors.As(err, &certificate):
		return fmt.Errorf("the certificate at %s is not trusted, so nothing was sent. Check the tls settings in config.yaml", origin)
	case errors.As(err, &network) && network.Op == "dial" && loopback(target.Hostname()):
		return fmt.Errorf("Conduit is not answering at %s. Start it with conduit serve, or run conduit doctor", origin)
	case errors.As(err, &network) && network.Op == "dial":
		return fmt.Errorf("Conduit is not answering at %s. Start it on that computer with conduit serve", origin)
	}
	return fmt.Errorf("the connection to %s failed. Check that address and its tls settings in config.yaml", origin)
}

// controlGET reads one control endpoint. base may include a private path.
func controlGET(base, path string) ([]byte, error) {
	raw, status, err := httpGET(base+path, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if status == 404 && answersJSON(base+"/healthz") {
		return nil, fmt.Errorf("%s is the gateway address, for tools. This command needs the dashboard address, normally http://127.0.0.1:8318. Correct CONDUIT_CONTROL_URL or --control", bareOrigin(base))
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%s answered %s", bareOrigin(base), extractAPIError(raw))
	}
	if !json.Valid(raw) {
		return nil, fmt.Errorf("%s answered, but not as Conduit. This command needs the dashboard address, normally http://127.0.0.1:8318", bareOrigin(base))
	}
	return raw, nil
}

func mustGET(base, path string) []byte {
	raw, err := controlGET(base, path)
	if err != nil {
		fatalf("%v", err)
	}
	return raw
}

// notModels explains a model list that is not one. The dashboard answers any
// path with its page, so a swapped port looks like success until it is read.
func notModels(base string) error {
	if answersJSON(base + "/api/v1/health") {
		return fmt.Errorf("%s is the dashboard address. Tools use the gateway, normally http://127.0.0.1:8317. Correct CONDUIT_URL or --gateway", bareOrigin(base))
	}
	return fmt.Errorf("%s answered, but not with a list of models. The gateway is normally http://127.0.0.1:8317", bareOrigin(base))
}

func answersJSON(target string) bool {
	raw, status, err := httpGET(target, 2*time.Second)
	return err == nil && status == 200 && json.Valid(raw)
}

// describe gives a command a --help that says what it is for.
func describe(fs *flag.FlagSet, usage string, lines ...string) {
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: %s\n%s\n\n", usage, strings.Join(lines, "\n"))
		fs.PrintDefaults()
	}
}
