package pool

import (
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"
)

// The command line and the dashboard wait for a sign-in in the same places.
func TestServeLoginAnswersOnBothLoopbackAddresses(t *testing.T) {
	var asked []string
	var opened []net.Listener
	listen := func(network, addr string) (net.Listener, error) {
		asked = append(asked, network+" "+addr)
		host, _, _ := net.SplitHostPort(addr)
		ln, err := net.Listen(network, net.JoinHostPort(host, "0"))
		if err == nil {
			opened = append(opened, ln)
		}
		return ln, err
	}
	hello := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") })
	srv, err := ServeLogin(listen, "1455", hello)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if want := []string{"tcp4 127.0.0.1:1455", "tcp6 [::1]:1455"}; !slices.Equal(asked, want) {
		t.Fatalf("listened on %q, want %q", asked, want)
	}
	if len(opened) != 2 {
		t.Skip("IPv6 loopback unavailable")
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	for _, ln := range opened {
		resp, err := client.Get("http://" + ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	srv.Close()
	for _, ln := range opened {
		if _, err := client.Get("http://" + ln.Addr().String()); err == nil {
			t.Errorf("%s still answers", ln.Addr())
		}
	}

	// A computer without IPv6 still signs in. One where the port is taken pastes the address.
	only := func(network, addr string) (net.Listener, error) {
		if network == "tcp6" {
			return nil, errors.New("no IPv6")
		}
		return net.Listen(network, "127.0.0.1:0")
	}
	if srv, err := ServeLogin(only, "1455", hello); err != nil {
		t.Error(err)
	} else {
		srv.Close()
	}
	if _, err := ServeLogin(func(string, string) (net.Listener, error) { return nil, errors.New("taken") }, "1455", hello); err == nil {
		t.Error("the port was taken")
	}
}
