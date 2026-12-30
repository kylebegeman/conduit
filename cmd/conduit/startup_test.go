//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/statefile"
)

// startCommand is the compiled program when CONDUIT_TEST_BINARY names one, and this one
// otherwise. It has nothing on its PATH, so it cannot ask about a login service either.
func startCommand(t *testing.T, home string, env []string, args ...string) (*exec.Cmd, *lockedBuffer) {
	t.Helper()
	binary := os.Getenv("CONDUIT_TEST_BINARY")
	if binary == "" {
		binary, args = os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)
	}
	cmd := exec.CommandContext(t.Context(), binary, args...)
	cmd.Dir = home
	cmd.Env = append([]string{"PATH=" + home, "HOME=" + home, "CONDUIT_STATE_DIR=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}, env...)
	out := new(lockedBuffer)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd, out
}

func waitFor(t *testing.T, what string, out *lockedBuffer, done func() bool) {
	t.Helper()
	for start := time.Now(); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatalf("no %s:\n%s", what, out)
		}
	}
}

// ledgerFiles is every saved count, byte for byte.
func ledgerFiles(t *testing.T, root string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, "state", "*ledger*"))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "%s: %s\n", filepath.Base(path), raw)
	}
	return all.String()
}

func TestASecondConduitLeavesTheRunningOneAlone(t *testing.T) {
	var once sync.Once
	started, finish := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started); <-finish })
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer server.Close()
	unblock := sync.OnceFunc(func() { close(finish) })
	defer unblock()
	home, gateway := t.TempDir(), freeAddress(t)
	write := func(name, addr string) string {
		path := filepath.Join(home, name)
		text := fmt.Sprintf("version: 1\nstate_dir: %q\nlisteners:\n  local: {addr: %q}\nupstreams:\n  local: {kind: openai, url: %q}\n", home, addr, server.URL+"/v1")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := write("config.yaml", gateway)
	run := func() (*exec.Cmd, *lockedBuffer) {
		cmd, out := startCommand(t, home, nil, "serve", "--config", path)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "gateway", out, func() bool { return answersJSON("http://" + gateway + "/healthz") })
		return cmd, out
	}
	ask := func() int {
		res, err := http.Post("http://"+gateway+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m","messages":[]}`))
		if err != nil {
			t.Error(err)
			return 0
		}
		defer res.Body.Close()
		return res.StatusCode
	}

	first, firstOut := run()
	streaming := make(chan int, 1)
	go func() { streaming <- ask() }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatalf("the request never reached the server:\n%s", firstOut)
	}
	before := ledgerFiles(t, home)

	// The same command by mistake, and another configuration with ports of its own.
	var seconds sync.WaitGroup
	for _, config := range []string{path, write("other.yaml", freeAddress(t))} {
		seconds.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd, out := startCommand(t, home, nil, "serve", "--config", config)
			if err := cmd.Start(); err != nil {
				t.Error(err)
				return
			}
			go func() { <-ctx.Done(); _ = cmd.Process.Kill() }()
			if err := cmd.Wait(); cmd.ProcessState.ExitCode() != 1 || !strings.Contains(out.String(), "another Conduit is using the state directory "+home+".") {
				t.Errorf("%s: %v\n%s", filepath.Base(config), err, out)
			}
		})
	}
	seconds.Wait()
	if after := ledgerFiles(t, home); after != before {
		t.Errorf("the second start changed the counts\nfrom %s\nto   %s", before, after)
	}
	unblock()
	if code := <-streaming; code != http.StatusOK {
		t.Errorf("the running request ended with %d", code)
	}
	for range 3 {
		if code := ask(); code != http.StatusOK {
			t.Fatalf("the first Conduit refuses requests after a second one tried to start: %d\n%s", code, firstOut)
		}
	}

	// The lock goes with its process, even when nothing could clean up.
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()
	again, out := run()
	if code := ask(); code != http.StatusOK || strings.Contains(out.String(), "waiting for it to stop") {
		t.Errorf("after a crash: %d\n%s", code, out)
	}
	_ = again.Process.Signal(os.Interrupt)
	if err := again.Wait(); err != nil {
		t.Errorf("stopping: %v\n%s", err, out)
	}
}

func TestStartWaitsForAConduitThatIsStopping(t *testing.T) {
	cfg := config.FileConfig{StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{"one": {Kind: "openai", URL: "http://127.0.0.1:1"}}}
	cfg.Listeners.Local.Addr = freeAddress(t)
	cfg.ApplyDefaults()
	if err := statefile.EnsureStorage(cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	stop, ok, err := statefile.Lock(cfg.StateDir)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	var stopped atomic.Bool
	time.AfterFunc(300*time.Millisecond, func() {
		stopped.Store(true)
		stop()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready := false
	err = serveGateway(ctx, &cfg, config.FileConfig{}, slog.New(slog.DiscardHandler), func() {
		ready = true
		cancel()
	})
	if err != nil || !ready || !stopped.Load() {
		t.Fatalf("started %v, after the other one stopped %v: %v", ready, stopped.Load(), err)
	}

	// One that does not stop is named, and stopping this one instead is not a failure.
	release, ok, err := statefile.Lock(cfg.StateDir)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer release()
	before := stateWait
	defer func() { stateWait = before }()
	stateWait = 200 * time.Millisecond
	never := func() { t.Error("said it was ready") }
	if err := serveGateway(t.Context(), &cfg, config.FileConfig{}, slog.New(slog.DiscardHandler), never); err == nil || !strings.Contains(err.Error(), cfg.StateDir) {
		t.Fatalf("a state directory in use: %v", err)
	}
	stateWait = time.Minute
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := serveGateway(ctx, &cfg, config.FileConfig{}, slog.New(slog.DiscardHandler), never); err != nil {
		t.Fatalf("stopped while it waited: %v", err)
	}
}

// The counts hold a request that has not ended, which any later start turns into spent budget.
func TestABusyPortStopsTheStartBeforeItTouchesTheCounts(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	cfg := config.FileConfig{ConfigPath: "/fixture/config.yaml", StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{"one": {Kind: "openai", URL: "http://127.0.0.1:1"}}}
	cfg.Listeners.Local.Addr = busy.Addr().String()
	cfg.ApplyDefaults()
	running, err := policy.NewManager(t.Context(), &cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, refusal := running.Admit(nil, 0); refusal != nil {
		t.Fatal(refusal)
	}
	before := ledgerFiles(t, cfg.StateDir)
	err = serveGateway(t.Context(), &cfg, cfg, slog.New(slog.DiscardHandler), func() { t.Error("said it was ready") })
	if err == nil || !strings.Contains(err.Error(), "listeners.local.addr in /fixture/config.yaml") {
		t.Errorf("busy port: %v", err)
	}
	if after := ledgerFiles(t, cfg.StateDir); before == "" || after != before {
		t.Errorf("a start that failed changed the counts\nfrom %s\nto   %s", before, after)
	}
}

func TestABusyPortSaysWhatToChange(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	taken := busy.Addr().String()
	_, port, _ := net.SplitHostPort(taken)
	var file config.FileConfig
	file.ConfigPath = "/fixture/config.yaml"
	file.Listeners.Local.Addr = "127.0.0.1:0"
	for _, tc := range []struct {
		name   string
		change func(fc, original *config.FileConfig)
		want   string
	}{
		{"gateway", func(fc, original *config.FileConfig) {
			fc.Listeners.Local.Addr, original.Listeners.Local.Addr = taken, taken
		}, "change listeners.local.addr in /fixture/config.yaml"},
		{"gateway by flag", func(fc, _ *config.FileConfig) { fc.Listeners.Local.Addr = taken }, "choose another address with --addr"},
		{"gateway without a file", func(fc, _ *config.FileConfig) { fc.ConfigPath, fc.Listeners.Local.Addr = "", taken }, "choose another address with --addr or CONDUIT_ADDR"},
		{"restricted", func(fc, _ *config.FileConfig) {
			fc.Listeners.Restricted = []config.RestrictedListenerConfig{{Name: "one", Addr: "127.0.0.1:0"}, {Name: "two", Addr: taken}}
		}, "change listeners.restricted[1].addr in /fixture/config.yaml"},
		{"dashboard", func(fc, original *config.FileConfig) {
			fc.Listeners.Control.Addr, original.Listeners.Control.Addr = taken, taken
		}, "change listeners.control.addr in /fixture/config.yaml"},
		{"dashboard by flag", func(fc, _ *config.FileConfig) { fc.Listeners.Control.Addr = taken }, "choose another address with --control-addr"},
		{"second dashboard", func(fc, _ *config.FileConfig) {
			fc.Listeners.AdditionalControls = []config.ControlListenerConfig{{Addr: taken}}
		}, "change listeners.additional_controls[0].addr in /fixture/config.yaml"},
	} {
		fc, original := file, file
		tc.change(&fc, &original)
		listeners, err := openListeners(&fc, original)
		if err == nil || listeners != nil || !strings.Contains(err.Error(), "port "+port+" is already in use") || !strings.HasSuffix(err.Error(), tc.want) || strings.Contains(err.Error(), "CLIProxyAPI") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	inUse := &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	if err := listenError("127.0.0.1:8317", "change it", inUse); !strings.Contains(err.Error(), "port 8317 is already in use") || !strings.Contains(err.Error(), "CLIProxyAPI also uses port 8317 by default") {
		t.Errorf("the usual port: %v", err)
	}
	if err := listenError("127.0.0.1:80", "change it", syscall.EACCES); !errors.Is(err, syscall.EACCES) || strings.Contains(err.Error(), "already in use") {
		t.Errorf("another cause: %v", err)
	}
}

// Setup printed the addresses first and then failed, which reads like a start.
func TestSetupNamesNoAddressItCannotServe(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	text := fmt.Sprintf("version: 1\nstate_dir: %q\nlisteners:\n  local: {addr: %q}\n  control: {addr: %q}\nupstreams:\n  local: {kind: openai, url: \"http://127.0.0.1:1/v1\"}\n", home, busy.Addr(), freeAddress(t))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, out := startCommand(t, home, nil, "setup", "--no-browser")
	if err := cmd.Run(); err == nil {
		t.Fatalf("started on a busy port:\n%s", out)
	}
	for _, promise := range []string{"Starting Conduit", "Dashboard:", "Address for tools:", "Open the dashboard"} {
		if strings.Contains(out.String(), promise) {
			t.Errorf("printed %q and then failed:\n%s", promise, out)
		}
	}
	if !strings.Contains(out.String(), "change listeners.local.addr in "+path) {
		t.Errorf("does not say what to change:\n%s", out)
	}
}

func TestStartWarnsWhenOtherDevicesNeedNoKey(t *testing.T) {
	for _, tc := range []struct {
		name, host string
		env        []string
		warns      bool
	}{
		{"loopback", "127.0.0.1", nil, false},
		{"every address", "0.0.0.0", nil, true},
		{"every address with a key", "0.0.0.0", []string{"CONDUIT_API_KEY=fixture-key-of-a-usual-length"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.host != "127.0.0.1" && runtime.GOOS != "linux" {
				t.Skip("macOS may ask the person at the computer about the open port")
			}
			_, port, _ := net.SplitHostPort(freeAddress(t))
			cmd, out := startCommand(t, t.TempDir(), append(tc.env, "CONDUIT_ADDR="+tc.host+":"+port, "CONDUIT_UPSTREAM_URL=http://127.0.0.1:1/v1"), "serve")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "gateway", out, func() bool { return answersJSON("http://127.0.0.1:" + port + "/healthz") })
			_ = cmd.Process.Signal(os.Interrupt)
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			warnings := strings.Count(out.String(), "level=WARN")
			if tc.warns && (warnings != 1 || !strings.Contains(out.String(), "without a key") || !strings.Contains(out.String(), "set CONDUIT_API_KEY")) || !tc.warns && warnings != 0 {
				t.Errorf("%d warnings:\n%s", warnings, out)
			}
		})
	}
}

func TestDoctorReportsCountsAndAccess(t *testing.T) {
	var health atomic.Value
	health.Store("")
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			io.WriteString(w, health.Load().(string))
			return
		}
		io.WriteString(w, `{}`)
	}))
	defer stub.Close()
	type check struct{ Name, Status, Message, Repair string }
	doctor := func(home string, env ...string) (map[string]check, int) {
		t.Helper()
		cmd, _ := startCommand(t, home, append(env, "CONDUIT_URL="+stub.URL, "CONDUIT_CONTROL_URL="+stub.URL), "doctor", "--json")
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		_ = cmd.Run()
		var report struct{ Checks []check }
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("%v: %s", err, out.String())
		}
		byName := map[string]check{}
		for _, c := range report.Checks {
			byName[c.Name] = c
		}
		return byName, cmd.ProcessState.ExitCode()
	}

	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	write := func(local, more string) {
		t.Helper()
		text := fmt.Sprintf("version: 1\nstate_dir: %q\nlisteners:\n  local: %s\nupstreams:\n  local: {kind: openai, url: %q}\n%s", home, local, stub.URL+"/v1", more)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{addr: "127.0.0.1:9001"}`, "")
	for _, tc := range []struct{ health, message, repair string }{
		{`{"ok":false,"accounting":"unsaved"}`, "cannot save its request counts", filepath.Join(home, "state")},
		{`{"ok":false,"accounting":"clock_behind"}`, "The clock is behind", "move ledger.json and ledger.journal out of " + filepath.Join(home, "state")},
		{`{"ok":true,"accounting":"ok"}`, "", ""},
		{`{"ok":true}`, "", ""}, // Before 0.3.6.
	} {
		health.Store(tc.health)
		checks, code := doctor(home)
		got, found := checks["accounting"]
		if tc.message == "" {
			if found || code != 0 {
				t.Errorf("%s: exit %d, %+v", tc.health, code, got)
			}
			continue
		}
		if code != 1 || got.Status != "error" || !strings.Contains(got.Message, tc.message) || !strings.Contains(got.Repair, tc.repair) {
			t.Errorf("%s: exit %d, %+v", tc.health, code, got)
		}
	}

	if checks, _ := doctor(home); checks["access"] != (check{}) {
		t.Errorf("warned about loopback: %+v", checks["access"])
	}
	write(`{addr: "0.0.0.0:9001"}`, "")
	checks, code := doctor(home)
	if got := checks["access"]; code != 0 || got.Status != "warn" || !strings.Contains(got.Message, "without a key") || !strings.Contains(got.Message, "0.0.0.0:9001") || !strings.Contains(got.Repair, "listeners.local.require_auth to true") || !strings.Contains(got.Repair, path) {
		t.Errorf("open gateway: exit %d, %+v", code, got)
	}
	write(`{addr: "0.0.0.0:9001", require_auth: true}`, "clients:\n  one: {key: fixture}\n")
	if checks, _ := doctor(home); checks["access"] != (check{}) {
		t.Errorf("warned about a gateway that asks for a key: %+v", checks["access"])
	}

	// Without a file, conduit serve takes the environment, and so does this check.
	empty := t.TempDir()
	if checks, _ := doctor(empty, "CONDUIT_ADDR=0.0.0.0:9001"); checks["access"].Status != "warn" || !strings.Contains(checks["access"].Repair, "set CONDUIT_API_KEY") {
		t.Errorf("open gateway without a file: %+v", checks["access"])
	}
	if checks, _ := doctor(empty, "CONDUIT_ADDR=0.0.0.0:9001", "CONDUIT_API_KEY=fixture"); checks["access"] != (check{}) {
		t.Errorf("warned about a key that is set: %+v", checks["access"])
	}
}
