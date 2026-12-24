package ops

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// signInWindow is how long Conduit waits for the provider to send the browser back. The
// engine keeps an attempt for longer, so a late one can still be finished by pasting its
// address.
const signInWindow = 10 * time.Minute

// signInReceivers hold the loopback ports that providers send the browser back to, for
// sign-ins started from the dashboard. The CLI runs its own receiver. Each provider has
// one fixed port, so a new attempt replaces the one before it.
type signInReceivers struct {
	mu   sync.Mutex
	open map[string]*signInReceiver
	// listen is replaced in tests, which must not depend on the real ports being free.
	listen func(addr string) (net.Listener, error)
}

type signInReceiver struct {
	state string
	srv   *http.Server
	timer *time.Timer
}

// receive waits for one redirect on this computer's loopback interface and hands it to
// submit. It reports false when the port is taken, for example by a CLI that is signing in
// at the same moment. The caller then asks for the address to be pasted instead.
func (r *signInReceivers) receive(redirect, state string, submit func(string) bool) bool {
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
		listen = func(addr string) (net.Listener, error) { return net.Listen("tcp4", addr) }
	}
	ln, err := listen("127.0.0.1:" + port)
	if err != nil {
		return false
	}
	srv := &http.Server{
		Handler: pool.LoginCallbackPage(redirect, state, "Conduit", func(callbackURL string) bool {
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
	// callbackPaste: nothing can listen, so the reader pastes the address they end up on.
	callbackPaste = "paste"
	// callbackDevice: the provider gives a code to type. No redirect is involved.
	callbackDevice = "device"
	// callbackDemo: the demo pretends. Nothing leaves the computer.
	callbackDemo = "demo"
)

// receiveSignIn picks how a new sign-in will come back. The loopback port is opened only
// for a dashboard on this same computer that asked for it. A request that crossed a proxy
// or came from another device has its browser somewhere else, where the redirect to
// localhost could never reach this port.
func (s *Server) receiveSignIn(r *http.Request, provider pool.Provider, authURL, state, userCode string, wanted bool) string {
	redirect, ok := pool.LoginRedirect(provider, authURL, state)
	switch {
	case !ok:
		return callbackPaste
	case redirect == "" && userCode != "":
		return callbackDevice
	case redirect == "" || !wanted || !directLoopback(r):
		return callbackPaste
	}
	mgmt := s.pool.Management()
	if s.signIns.receive(redirect, state, func(callbackURL string) bool {
		// The request that started this has long been answered.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return mgmt.SubmitLogin(ctx, provider, state, callbackURL) == nil
	}) {
		return callbackAutomatic
	}
	return callbackPaste
}

// Close gives back any port that is still waiting for a sign-in.
func (s *Server) Close() { s.signIns.closeAll() }

// signInEnded reports whether polling an attempt again could still change its outcome.
func signInEnded(status string) bool { return status != "" && status != "wait" }
