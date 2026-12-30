package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/statefile"
)

// What conduit serve settles before it touches any saved state: that no other Conduit uses the
// same directory, and that its ports are free.

// stateWait is how long a start waits for a Conduit that is still stopping.
var stateWait = 5 * time.Second

// holdState takes the state directory for as long as this Conduit runs. A second one would
// replace the request counts under the first.
func holdState(ctx context.Context, dir string, logger *slog.Logger) (release func(), err error) {
	if dir == "" {
		return func() {}, nil // Nothing is saved.
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := statefile.EnsureStorage(dir); err != nil {
		return nil, fmt.Errorf("cannot use the state directory %s: %w", dir, err)
	}
	deadline := time.Now().Add(stateWait)
	for waiting := false; ; waiting = true {
		release, ok, err := statefile.Lock(dir)
		switch {
		case ok:
			return release, nil
		case errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.ENOLCK):
			logger.Warn("The disk with the state directory has no file locks, so Conduit cannot tell whether another one uses it. Run only one.", "state_dir", dir)
			return func() {}, nil
		case err != nil:
			return nil, fmt.Errorf("cannot lock the state directory %s: %w", dir, err)
		case time.Now().After(deadline):
			return nil, fmt.Errorf("another Conduit is using the state directory %s. This one did not start and changed nothing. Use the one that runs, or stop it and try again. To run two, give each its own state_dir and ports", dir)
		}
		if !waiting {
			logger.Info("another Conduit is using the state directory, waiting for it to stop", "state_dir", dir, "timeout", stateWait.String())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// openListeners binds every configured address, in the order serveGateway serves them: the
// gateway, the restricted listeners, then the dashboards. It is all of them or none.
func openListeners(fc *config.FileConfig, original config.FileConfig) (listeners []net.Listener, err error) {
	defer func() {
		if err != nil {
			closeAll(listeners)
			listeners = nil
		}
	}()
	open := func(addr, change string) error {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return listenError(addr, change, err)
		}
		listeners = append(listeners, listener)
		return nil
	}
	inFile := func(setting string) string { return "change " + setting + " in " + fc.ConfigPath }

	change := inFile("listeners.local.addr")
	if fc.ConfigPath == "" {
		change = "choose another address with --addr or CONDUIT_ADDR"
	} else if fc.Listeners.Local.Addr != original.Listeners.Local.Addr {
		change = "choose another address with --addr"
	}
	if err := open(fc.Listeners.Local.Addr, change); err != nil {
		return listeners, err
	}
	for i, r := range fc.Listeners.Restricted {
		if err := open(r.Addr, inFile(fmt.Sprintf("listeners.restricted[%d].addr", i))); err != nil {
			return listeners, err
		}
	}
	for i, c := range fc.Listeners.Controls() {
		if c.Addr == "" {
			continue
		}
		change := inFile("listeners.control.addr")
		if i > 0 {
			change = inFile(fmt.Sprintf("listeners.additional_controls[%d].addr", i-1))
		} else if fc.ConfigPath == "" || c.Addr != original.Listeners.Control.Addr {
			change = "choose another address with --control-addr"
		}
		if err := open(c.Addr, change); err != nil {
			return listeners, err
		}
	}
	return listeners, nil
}

func closeAll(listeners []net.Listener) {
	for _, l := range listeners {
		_ = l.Close()
	}
}

// listenError says which port is taken and what to change. Any other cause stands as it is.
func listenError(addr, change string, err error) error {
	const windowsInUse = syscall.Errno(10048) // WSAEADDRINUSE, which syscall.EADDRINUSE is not
	if !errors.Is(err, syscall.EADDRINUSE) && (runtime.GOOS != "windows" || !errors.Is(err, windowsInUse)) {
		return fmt.Errorf("cannot listen on %s: %w. To use another address, %s", addr, err, change)
	}
	_, port, _ := net.SplitHostPort(addr)
	hint := ""
	if port == "8317" {
		hint = " CLIProxyAPI also uses port 8317 by default."
	}
	return fmt.Errorf("port %s is already in use, so Conduit cannot listen on %s.%s Stop the program that has it, which can be another Conduit, or %s", port, addr, hint, change)
}

// requireKey is how to make the gateway ask for a key.
func requireKey(fc *config.FileConfig) string {
	if fc.ConfigPath == "" {
		return "set CONDUIT_API_KEY and restart Conduit"
	}
	return fmt.Sprintf("set listeners.local.require_auth to true and give a client a key in %s, then restart Conduit", fc.ConfigPath)
}

// accountingCheck is what conduit doctor says about the state a gateway reports in /healthz.
// An older gateway reports none.
func accountingCheck(state, dir string) (message, repair string) {
	switch state {
	case policy.AccountingUnsaved:
		return "Conduit cannot save its request counts, so it refuses every request",
			fmt.Sprintf("Check that the disk has free space and that Conduit may write to %s. It keeps trying, and recovers by itself", dir)
	case policy.AccountingClockBehind:
		return "The clock is behind the last day Conduit counted, so it refuses every request",
			fmt.Sprintf("Correct the clock. If it is right, stop Conduit, move ledger.json and ledger.journal out of %s and start it again", dir)
	}
	return "", ""
}
