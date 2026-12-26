package ops

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// signInWindow is how long a port waits for the provider to send the browser back. The
// engine gives up on such an attempt after the same five minutes.
const signInWindow = 5 * time.Minute

// signInReceivers hold the loopback ports that providers send the browser back to, for
// sign-ins started from the dashboard. The CLI runs its own receiver. Each provider has
// one fixed port, so a new attempt replaces the one before it.
type signInReceivers struct {
	mu   sync.Mutex
	open map[string]*signInReceiver
	// listen is replaced in tests, which must not depend on the real ports being free.
	listen func(network, addr string) (net.Listener, error)
}

type signInReceiver struct {
	state string
	srv   *http.Server
	timer *time.Timer
}

// signInNotes remember which accounts existed when a sign-in began. The same provider login
// always gives the same account, so a person can believe they added a second one.
type signInNotes struct {
	mu     sync.Mutex
	before map[string]map[string]accountBefore // by state, then by account
}

type accountBefore int

const (
	accountNew accountBefore = iota
	accountHere
	accountArchived
)

func (n *signInNotes) keep(state string, lasts time.Duration, accounts map[string]accountBefore) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.before == nil {
		n.before = make(map[string]map[string]accountBefore)
	}
	n.before[state] = accounts
	time.AfterFunc(lasts+35*time.Minute, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		delete(n.before, state)
	})
}

func (n *signInNotes) knew(state, account string) accountBefore {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.before[state][account]
}

// receive waits for one redirect on this computer's loopback interface and hands it to
// submit. It reports false when the port is taken, for example by a CLI that is signing in
// at the same moment. The caller then asks for the address to be pasted instead.
func (r *signInReceivers) receive(redirect, state, next string, submit func(string) bool) bool {
	u, err := url.Parse(redirect)
	if err != nil || u.Port() == "" {
		return false
	}
	port := u.Port()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked(port)
	listen := r.listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		return false
	}
	// The provider redirects to localhost. Some browsers try only its IPv6 address.
	// Keep IPv4 working on computers without IPv6. Never bind a wildcard address.
	ln6, _ := listen("tcp6", "[::1]:"+port)
	srv := &http.Server{
		Handler: pool.LoginCallbackPage(redirect, state, "Conduit", next, func(callbackURL string) bool {
			if !submit(callbackURL) {
				return false
			}
			// One redirect is all this port is for. Let the page it asked for finish first.
			time.AfterFunc(2*time.Second, func() { r.release(state) })
			return true
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if r.open == nil {
		r.open = make(map[string]*signInReceiver)
	}
	r.open[port] = &signInReceiver{
		state: state,
		srv:   srv,
		timer: time.AfterFunc(signInWindow, func() { r.release(state) }),
	}
	go func() { _ = srv.Serve(ln) }()
	if ln6 != nil {
		go func() { _ = srv.Serve(ln6) }()
	}
	return true
}

// release gives the port back once an attempt has finished, failed or been given up.
func (r *signInReceivers) release(state string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for port, rec := range r.open {
		if rec.state == state {
			r.closeLocked(port)
		}
	}
}

func (r *signInReceivers) closeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for port := range r.open {
		r.closeLocked(port)
	}
}

func (r *signInReceivers) closeLocked(port string) {
	if rec := r.open[port]; rec != nil {
		rec.timer.Stop()
		_ = rec.srv.Close()
		delete(r.open, port)
	}
}

// How a sign-in comes back to Conduit after the provider's own page.
const (
	// callbackAutomatic: this computer is listening, so the browser finishes it by itself.
	callbackAutomatic = "automatic"
	// callbackNewTab: listen locally and keep a fallback open in the original tab.
	callbackNewTab = "new-tab"
	// callbackPaste: no receiver is available. The user supplies the final address.
	callbackPaste = "paste"
	// callbackDevice: the provider gives a code to type. No redirect is involved.
	callbackDevice = "device"
	// callbackDemo: the demo pretends. Nothing leaves the computer.
	callbackDemo = "demo"
)

// A local tunnel can serve a browser on this very computer. Only try its callback
// on an authenticated listener with an explicitly configured HTTPS dashboard.
// ProtectControl and requireMutation have already checked access, origin and CSRF.
// Never take a return address or evidence of a local browser from proxy headers.
func (s *Server) protectedSignIn(r *http.Request) bool {
	if s.fc == nil || !loopbackPeer(r) {
		return false
	}
	c := s.fc.Listeners.Control
	if !c.IsLoopback() || c.ReadOnly || (c.CloudflareAccess == nil && c.BasicAuthKey == "") {
		return false
	}
	origin, ok := config.ParseHTTPOrigin(r.Header.Get("Origin"))
	_, allowed := s.allowedOrigins[origin]
	return ok && allowed && origin.Scheme == "https"
}

// receiveSignIn picks how a new sign-in will come back.
func (s *Server) receiveSignIn(r *http.Request, provider pool.Provider, authURL, state, userCode string, wanted bool) string {
	redirect, ok := pool.LoginRedirect(provider, authURL, state)
	switch {
	case !ok:
		return callbackPaste
	case redirect == "" && userCode != "":
		return callbackDevice
	case redirect == "" || !wanted:
		return callbackPaste
	}
	var next string
	if directLoopback(r) {
		// guardHost has already matched this Host against the listener's own names.
		dashboard := url.URL{Scheme: "http", Host: r.Host, Path: "/", RawQuery: url.Values{"connect": {string(provider)}}.Encode()}
		if r.TLS != nil {
			dashboard.Scheme = "https"
		}
		next = dashboard.String()
	} else if !s.protectedSignIn(r) {
		return callbackPaste
	}
	// Behind a proxy the browser may be elsewhere. Leave the original tab polling
	// and show a local confirmation if the provider reaches us in the second tab.
	mgmt := s.pool.Management()
	listening := s.signIns.receive(redirect, state, next, func(callbackURL string) bool {
		// The request that started this has long been answered.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return mgmt.SubmitLogin(ctx, provider, state, callbackURL) == nil
	})
	if !listening {
		return callbackPaste
	}
	if next == "" {
		return callbackNewTab
	}
	return callbackAutomatic
}

// followSignIn sees an attempt through to its end. The account is only named and read when
// someone asks how the attempt went, and the page that started it may be long gone.
func (s *Server) followSignIn(state string, lasts time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), lasts+time.Minute)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		status, _, connected, err := s.pool.LoginStatus(ctx, state)
		s.noteConnected(connected)
		if err == pool.ErrLoginState || signInEnded(status) {
			s.signIns.release(state)
			return
		}
	}
}

func (s *Server) noteConnected(connected bool) {
	if connected && s.telemetry != nil {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Severity: "info", Category: "account", Title: "An account was connected"})
	}
}

// Close gives back any port that is still waiting for a sign-in.
func (s *Server) Close() { s.signIns.closeAll() }

// signInEnded reports whether polling an attempt again could still change its outcome.
func signInEnded(status string) bool { return status != "" && status != "wait" }
