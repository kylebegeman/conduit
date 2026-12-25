//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

// Run the real command dispatcher in a child with a private HOME. CI repeats
// this test with the release-shaped executable instead of the Go test binary.
func TestCommandProcess(t *testing.T) {
	if os.Getenv("CONDUIT_TEST_CHILD") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"conduit"}, os.Args[i+1:]...)
			main()
			os.Exit(0)
		}
	}
	t.Fatal("missing command")
}

func TestGatewayRuntime(t *testing.T) {
	root := t.TempDir()
	var release sync.Once
	started, finish := make(chan struct{}), make(chan struct{})
	unblock := func() { release.Do(func() { close(finish) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-upstream" {
			t.Error("gateway secret crossed boundary")
		}
		switch r.URL.Path {
		case "/v1/responses":
			close(started)
			select {
			case <-finish:
			case <-r.Context().Done():
				return
			}
			io.WriteString(w, `{"usage":{"input_tokens":10,"output_tokens":12},"completed":true}`)
		case "/v1/messages":
			io.WriteString(w, `{"usage":{"input_tokens":5,"output_tokens":4}}`)
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"claude-test"}]}`)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	defer unblock()
	var listeners []net.Listener
	for range 4 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
	}
	gw, restricted, local, monitor := listeners[0].Addr().String(), listeners[1].Addr().String(), listeners[2].Addr().String(), listeners[3].Addr().String()
	keyFile := filepath.Join(root, "laptop.key")
	if err := os.WriteFile(keyFile, []byte("fixture-device"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.yaml")
	configText := fmt.Sprintf(`version: 1
state_dir: %q
listeners:
  local: {addr: %q, require_auth: true}
  restricted: [{name: hub, addr: %q}]
  control: {addr: %q}
  additional_controls:
    - {addr: %q, basic_auth_key: "env:FIXTURE_PASSWORD", read_only: true}
upstreams:
  fixture: {kind: openai, url: %q, api_key: "fixture-upstream"}
clients:
  personal:
    key: fixture-personal
    device_keys: {laptop: %q}
    allow_websockets: true
    requests_per_day: 3
  app:
    key: fixture-app
    routes: [models, responses]
    allowed_models: ["gpt-test"]
    credits: preserve
  ci:
    key: fixture-ci
    routes: [messages]
    allowed_models: ["claude-test"]
    credits: preserve
    requests_per_day: 1
`, root, gw, restricted, local, monitor, server.URL+"/v1", "file:"+keyFile)
	writeConfig := func(text string) {
		t.Helper()
		if err := os.WriteFile(configPath, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(configText)
	cmd := func(args ...string) *exec.Cmd {
		binary := os.Getenv("CONDUIT_TEST_BINARY")
		if binary == "" {
			binary = os.Args[0]
			args = append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)
		}
		c := exec.Command(binary, args...)
		c.Dir = root
		c.Env = []string{"HOME=" + root, "PATH=/usr/bin:/bin", "CONDUIT_TEST_CHILD=1", "CONDUIT_STATE_DIR=" + root, "CONDUIT_CONTROL_URL=http://" + local, "FIXTURE_PASSWORD=synthetic-monitor-key", "GORACE=atexit_sleep_ms=0"}
		return c
	}
	// The launch arguments name the selected device without including its key.
	line, err := cmd("t3-code", "--client", "personal", "--device", "laptop", "--config", configPath).Output()
	if err != nil || !bytes.Contains(line, []byte("http://"+gw+"/v1")) ||
		!bytes.Contains(line, []byte(`"--device","laptop"`)) || bytes.Contains(line, []byte("fixture-")) {
		t.Fatalf("T3 setup failed: %v, %q", err, line)
	}
	for _, l := range listeners {
		l.Close()
	}
	running := cmd("serve", "--config", configPath, "--drain-seconds", "2")
	var logs bytes.Buffer
	running.Stdout = &logs
	running.Stderr = &logs
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- running.Wait() }()
	defer func() {
		unblock()
		_ = running.Process.Signal(os.Interrupt)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("service exited: %v %.500s", err, logs.String())
			}
		case <-time.After(12 * time.Second):
			_ = running.Process.Kill()
			<-done
			t.Error("service did not drain")
		}
		if strings.Contains(logs.String(), "fixture-device") || strings.Contains(logs.String(), "synthetic-monitor-key") {
			t.Error("credential leaked to logs")
		}
	}()
	client := &http.Client{Timeout: 12 * time.Second}
	deadline := time.Now().Add(12 * time.Second)
	for {
		res, err := client.Get("http://" + local + "/api/v1/health")
		if err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("service never became ready")
		}
		time.Sleep(30 * time.Millisecond)
	}
	request := func(host, path, key, body string, want int) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, _ := http.NewRequestWithContext(context.Background(), method, "http://"+host+path, strings.NewReader(body))
		if key == "monitor" {
			req.SetBasicAuth("conduit", "synthetic-monitor-key")
		} else if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return ""
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d, %.180s", path, resp.StatusCode, want, data)
		}
		return string(data)
	}
	request(monitor, "/api/dashboard", "", "", 401)
	if body := request(monitor, "/api/dashboard", "monitor", "", 200); !strings.Contains(body, `"readOnly":true`) {
		t.Error("monitor dashboard missing read-only access")
	}
	if body := request(local, "/api/dashboard", "", "", 200); !strings.Contains(body, `"readOnly":false`) {
		t.Error("wrong access on primary dashboard")
	}
	if body := request(local, "/api/alerts", "", "", 200); !strings.Contains(body, `"canEdit":true`) || !strings.Contains(body, `"simulated":false`) {
		t.Error("local alert settings unavailable")
	}
	if body := request(monitor, "/api/alerts", "monitor", "", 200); !strings.Contains(body, `"canEdit":false`) {
		t.Error("monitor allowed alert changes")
	}
	request(restricted, "/api/alerts", "fixture-personal", "", 404)
	request(monitor, "/api/v1/reload", "monitor", "{}", 403)
	request(gw, "/healthz", "", "", 200)
	request(restricted, "/healthz", "", "", 404)
	request(restricted, "/healthz", "fixture-personal", "", 404)
	request(restricted, "/v8/management/credentials", "fixture-personal", "", 404)
	request(restricted, "/v1/models", "unknown", "", 401)
	if strings.Contains(request(restricted, "/v1/models", "fixture-app", "", 200), "claude") {
		t.Error("app received hidden model")
	}
	request(restricted, "/v1/responses", "fixture-app", `{"model":"claude-test"}`, 403)
	request(restricted, "/v1/messages", "fixture-ci", `{"model":"gpt-test"}`, 403)
	request(restricted, "/v1/messages", "fixture-ci", `{"model":"claude-test"}`, 200)
	request(restricted, "/v1/messages", "fixture-ci", `{"model":"claude-test"}`, 429)
	result := make(chan string, 1)
	go func() { result <- request(gw, "/v1/responses", "fixture-device", `{"model":"gpt-test"}`, 200) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request never dispatched")
	}
	if raw, err := cmd("rotate-key", "personal", "--device", "laptop", "--apply").CombinedOutput(); err != nil {
		t.Fatalf("rotate-key: %v %.180s", err, raw)
	}
	rotated, _ := os.ReadFile(keyFile)
	if len(bytes.TrimSpace(rotated)) != 64 {
		t.Fatal("key was not replaced")
	}
	resolved, err := cmd("key", "--client", "personal", "--device", "laptop").Output()
	if err != nil || !bytes.Equal(bytes.TrimSpace(rotated), bytes.TrimSpace(resolved)) {
		t.Fatal("configured device key helper mismatch")
	}
	request(gw, "/v1/models", "fixture-device", "", 401)
	request(gw, "/v1/models", strings.TrimSpace(string(rotated)), "", 200)
	writeConfig(strings.Replace(configText, "fixture-ci", "fixture-personal", 1))
	if err := cmd("reload").Run(); err == nil {
		t.Fatal("duplicate secrets accepted")
	}
	request(restricted, "/v1/messages", "fixture-ci", `{"model":"claude-test"}`, 429)
	writeConfig(strings.Replace(configText, "gpt-test", "gpt-next", 1))
	if raw, err := cmd("reload").CombinedOutput(); err != nil {
		t.Fatalf("reload: %v %.180s", err, raw)
	}
	if !strings.Contains(request(gw, "/v1/models", "fixture-app", "", 200), "gpt-next") {
		t.Error("new allowlist missing")
	}
	unblock()
	if !strings.Contains(<-result, "completed") {
		t.Error("rotation interrupted active request")
	}
	var snapshot struct {
		Ledger struct {
			Clients map[string]struct{ Requests, Active int }
		}
	}
	if err := json.Unmarshal([]byte(request(local, "/api/clients", "", "", 200)), &snapshot); err != nil {
		t.Fatal(err)
	}
	if personal := snapshot.Ledger.Clients["personal"]; personal.Requests != 1 || personal.Active != 0 {
		t.Fatalf("reservation not settled: %+v", personal)
	}
}

func TestOccupiedControlPortReleasesGatewayBeforeStartingProviders(t *testing.T) {
	control, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	local, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := local.Addr().String()
	local.Close()
	cfg := config.FileConfig{StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{"fixture": {Kind: "openai", URL: "http://127.0.0.1:1", Managed: true, Binary: filepath.Join(t.TempDir(), "missing")}}}
	cfg.Listeners.Local.Addr = addr
	cfg.Listeners.Control.Addr = control.Addr().String()
	cfg.ApplyDefaults()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err = serveGateway(ctx, &cfg, config.FileConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil || !strings.Contains(err.Error(), control.Addr().String()) {
		t.Fatalf("expected occupied control port before managed startup: %v", err)
	}
	retry, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	retry.Close()
}

func TestOverrideCommandStopsAtRedirect(t *testing.T) {
	var attempted, redirected atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dashboard":
			io.WriteString(w, `{"csrfToken":"fixture"}`)
		case "/api/v1/overrides":
			attempted.Store(true)
			http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
		default:
			redirected.Store(true)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCommandProcess$", "--", "pin", "fixture", "--json")
	cmd.Env = []string{"HOME=" + dir, "CONDUIT_TEST_CHILD=1", "CONDUIT_CONTROL_URL=" + srv.URL, "GORACE=atexit_sleep_ms=0"}
	if err := cmd.Run(); err == nil || !attempted.Load() || redirected.Load() {
		t.Fatalf("expected refusal without replay, err=%v redirected=%v", err, redirected.Load())
	}
}

func TestDemoOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCommandProcess$", "--",
		"serve", "--demo", "--control-addr", listener.Addr().String())
	cmd.Env = []string{"HOME=" + home, "CONDUIT_TEST_CHILD=1"}
	out, err := cmd.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("--control-addr")) || bytes.Contains(out, []byte("dashboard listening")) {
		t.Fatalf("expected a clear bind failure without a dashboard URL: %v: %s", err, out)
	}
}

func initCommand(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	home := t.TempDir()
	argv := []string{"-test.run=^TestCommandProcess$", "--", "init", "--state-dir", dir}
	cmd := exec.Command(os.Args[0], append(argv, args...)...)
	// An empty managed credentials directory prevents native store access
	// and makes any attempt to provision a key fall back to client.key.
	cmd.Env = []string{"HOME=" + home, "CREDENTIALS_DIRECTORY=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}
	return cmd
}

func TestInitRejectsInvalidArgumentsBeforeCreatingState(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"typo", []string{"--preset", "t3-cdoe"}, "unknown preset"},
		{"empty", []string{"--preset="}, "unknown preset"},
		{"positional", []string{"local"}, "unexpected positional"},
		{"extra", []string{"--preset", "local", "--", "extra"}, "unexpected positional"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "conduit")
			out, err := initCommand(t, dir, tc.args...).CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte(tc.want)) {
				t.Errorf("expected %q, got %v: %s", tc.want, err, out)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Errorf("expected no state directory, got %v", err)
			}
		})
	}
}

func TestInitLocalSkipsClientKey(t *testing.T) {
	dir := t.TempDir()
	out, err := initCommand(t, dir, "--preset", "local").CombinedOutput()
	if err != nil {
		t.Fatalf("init local: %v: %s", err, out)
	}
	keyPath := filepath.Join(dir, "client.key")
	if _, err := os.Lstat(keyPath); !os.IsNotExist(err) {
		t.Fatal("local preset created a client key")
	}
	if bytes.Contains(out, []byte("conduit key")) || bytes.Contains(out, []byte("secret store")) {
		t.Errorf("unexpected key instructions: %s", out)
	}
	cfg, err := config.LoadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Upstreams["ollama"].Kind != "ollama" || cfg.Listeners.Local.RequireAuth || len(cfg.Clients) != 0 {
		t.Error("expected local Ollama configuration without client authentication")
	}

	// Even an unusable fallback key must be irrelevant when reinitializing.
	if err := os.Mkdir(keyPath, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := initCommand(t, dir, "--preset", "local", "--force").CombinedOutput(); err != nil {
		t.Fatalf("init local inspected the fallback key: %v: %s", err, out)
	}
}

func TestInitDefaultsToT3Code(t *testing.T) {
	dir := t.TempDir()
	if out, err := initCommand(t, dir).CombinedOutput(); err != nil {
		t.Fatalf("init: %v: %s", err, out)
	}
	cfg, err := config.LoadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "client.key")
	if !cfg.Upstreams["cliproxy"].Embedded || !cfg.Listeners.Local.RequireAuth || cfg.Clients["personal"].Key != "file:"+keyPath {
		t.Error("expected authenticated embedded gateway with a personal client key")
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0600 {
		t.Error("expected a private fallback key")
	}
}

func TestInitWritesPrivateConfigWithoutFollowingLinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := writeStarterConfig(path, []byte("old"), false); err != nil {
		t.Fatal(err)
	}
	if err := writeStarterConfig(path, []byte("new"), false); err == nil {
		t.Error("replaced config without force")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeStarterConfig(path, []byte("new"), true); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Error("replacement is not private")
	}
	link := filepath.Join(dir, "linked.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := writeStarterConfig(link, []byte("other"), true); err == nil {
		t.Error("followed config link")
	}
	if contents, err := os.ReadFile(path); err != nil || string(contents) != "new" {
		t.Error("changed link target")
	}
}

func TestRejectInvalidServeAndServiceCommands(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "bad.yaml"), []byte("version: fxValue"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"serve", "--version", "ignored.yaml"}, "unexpected positional"},
		{[]string{"service", "install", "ignored.yaml"}, "unexpected positional"},
		{[]string{"service", "install", "--config", "~/bad.yaml"}, "cannot read or validate"},
		{[]string{"serve", "--config", "~/bad.yaml"}, "parse config"},
		{[]string{"rotate-key", "fixture", "--config", "~/bad.yaml"}, "parse config"},
		{[]string{"service", "uninstall", "extra"}, "unexpected positional"},
		{[]string{"service", "stop", "extra"}, "unexpected positional"},
		{[]string{"service", "restart", "extra"}, "unexpected positional"},
		{[]string{"service", "logs", "40", "extra"}, "unexpected positional"},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, tc.args...)...)
		cmd.Env = []string{"PATH=" + home, "HOME=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}
		out, err := cmd.CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte(tc.want)) || bytes.Contains(out, []byte("fxValue")) {
			t.Fatalf("%v: %v, %s", tc.args, err, out)
		}
	}
}

func TestPrivateCLIEndpointsStayOutOfDiagnostics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "11")
		http.Error(w, "fixture-private-response", 503)
	}))
	defer srv.Close()
	base := strings.Replace(srv.URL, "://", "://fixture:fixture-private-password@", 1) + "/fixture-private-path"
	for _, args := range [][]string{
		{"serve", "--help"}, {"status", "--help"}, {"models", "--help"}, {"providers", "--help"},
		{"models"}, {"status"}, {"reload"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)...)
			cmd.Env = []string{"HOME=" + t.TempDir(), "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0",
				"CONDUIT_URL=" + base, "CONDUIT_UPSTREAM_URL=" + base, "CONDUIT_CONTROL_URL=" + base}
			out, err := cmd.CombinedOutput()
			help := len(args) == 2
			if help != (err == nil) || !help && !bytes.Contains(out, []byte("HTTP 503. Retry after 11s.")) {
				t.Errorf("unexpected command status %v or missing HTTP status", err)
			}
			if bytes.Contains(out, []byte("fixture-private")) {
				t.Error("diagnostics included URL credentials, a private path or a response body")
			}
		})
	}
}

// Each way of failing to reach Conduit has its own sentence, and none of them
// repeats the private parts of the address.
func TestUnreachableAndSwappedAddresses(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := "http://" + closed.Addr().String()
	closed.Close()
	dashboard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			io.WriteString(w, `{"service":"conduit"}`)
			return
		}
		io.WriteString(w, "<!doctype html>")
	}))
	defer dashboard.Close()
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			io.WriteString(w, `{"service":"conduit"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer gateway.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "<html>") }))
	defer page.Close()
	// A Conduit from before the update answers what it does not know with its page.
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/health" {
			io.WriteString(w, `{"service":"conduit"}`)
			return
		}
		io.WriteString(w, "<!doctype html>")
	}))
	defer older.Close()
	for _, tc := range []struct {
		target string
		args   []string
		wants  []string
	}{
		{nobody, []string{"status"}, []string{"Conduit is not answering at " + nobody + ". Start it with conduit serve, or run conduit doctor"}},
		{nobody, []string{"models"}, []string{"not answering at " + nobody, "conduit serve"}},
		{nobody, []string{"pause", "x"}, []string{"not answering at " + nobody, "conduit serve"}},
		{dashboard.URL, []string{"models"}, []string{dashboard.URL + " is the dashboard address", "8317"}},
		{gateway.URL, []string{"burn"}, []string{gateway.URL + " is the gateway address", "8318"}},
		{gateway.URL, []string{"reload"}, []string{gateway.URL + " is the gateway address"}},
		{page.URL, []string{"status"}, []string{"not as Conduit"}},
		{page.URL, []string{"models"}, []string{"not with a list of models"}},
		{older.URL, []string{"resets"}, []string{"the Conduit running at " + older.URL + " is older than this command", "conduit service restart"}},
		{older.URL, []string{"resets", "auto", "on"}, []string{"the Conduit running at " + older.URL + " is older than this command", "conduit service restart"}},
	} {
		base := strings.Replace(tc.target, "://", "://fixture:fixture-private@", 1)
		cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, tc.args...)...)
		cmd.Env = []string{"HOME=" + t.TempDir(), "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0", "CONDUIT_URL=" + base, "CONDUIT_CONTROL_URL=" + base}
		out, err := cmd.CombinedOutput()
		if err == nil || bytes.Contains(out, []byte("fixture-private")) || bytes.Count(out, []byte("\n")) != 1 {
			t.Errorf("%v: %v, %s", tc.args, err, out)
		}
		for _, want := range tc.wants {
			if !bytes.Contains(out, []byte(want)) {
				t.Errorf("%v: missing %q in %s", tc.args, want, out)
			}
		}
	}
}

func TestCLILaunchDestinations(t *testing.T) {
	home := t.TempDir()
	// Use inert local executables instead of launching an editor or browser.
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude"} {
		if err := os.Symlink(bin, filepath.Join(home, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"dashboard"}, {"run", "codex"}, {"run", "claude"}} {
		for _, tc := range []struct {
			base string
			ok   bool
		}{
			{"http://127.0.0.1:8123/fixture-private", true},
			{"https://fixture-private@localhost", false},
			{"file:///fixture-private", false},
		} {
			cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)...)
			cmd.Env = []string{"HOME=" + home, "PATH=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0",
				"CONDUIT_URL=" + tc.base, "CONDUIT_CONTROL_URL=" + tc.base, "CONDUIT_API_KEY=fixture-token"}
			out, err := cmd.CombinedOutput()
			if tc.ok != (err == nil) || bytes.Contains(out, []byte("fixture-private")) || bytes.Contains(out, []byte("fixture-token")) {
				t.Errorf("%v: incorrect destination check or private diagnostic", args)
			}
		}
	}
}

// Setup is one command for a first run, and harmless to run again.
func TestSetupStartsOnceAndThenOnlyPointsAtTheDashboard(t *testing.T) {
	root := t.TempDir()
	var addrs []string
	for range 2 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addrs = append(addrs, l.Addr().String())
		l.Close()
	}
	path := filepath.Join(root, "config.yaml")
	text := fmt.Sprintf("version: 1\nstate_dir: %q\nlisteners:\n  local: {addr: %q}\n  control: {addr: %q, dashboard: true}\nupstreams:\n  local: {kind: openai, url: \"http://127.0.0.1:1/v1\"}\n", root, addrs[0], addrs[1])
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	command := func(ctx context.Context, env string) *exec.Cmd {
		bin, args := os.Args[0], []string{"-test.run=^TestCommandProcess$", "--", "setup", "--no-browser"}
		if compiled := os.Getenv("CONDUIT_TEST_BINARY"); compiled != "" {
			bin, args = compiled, []string{"setup", "--no-browser"}
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"CONDUIT_TEST_CHILD=1", "HOME=" + root, "CONDUIT_STATE_DIR=" + root, "CONDUIT_CONFIG=" + env}
		return cmd
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// A path that leads nowhere is a mistake to point out, not a place to write a new setup.
	missing := filepath.Join(root, "elsewhere", "conduit.yaml")
	if out, err := command(ctx, missing).CombinedOutput(); err == nil || !strings.Contains(string(out), "does not exist") {
		t.Fatalf("missing config: %v\n%s", err, out)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("setup wrote a config at the missing path")
	}

	first := command(ctx, path)
	var out lockedBuffer
	first.Stdout, first.Stderr = &out, &out
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = first.Process.Signal(os.Interrupt)
		_ = first.Wait()
	}()
	want := "connect your first account: http://" + addrs[1]
	for start := time.Now(); !strings.Contains(out.String(), want); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatalf("setup never pointed at the dashboard:\n%s", out.String())
		}
	}
	again, err := command(ctx, path).CombinedOutput()
	if err != nil || !strings.Contains(string(again), "already running") || !strings.Contains(string(again), want) {
		t.Fatalf("a second setup: %v\n%s", err, again)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
