package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/proxy"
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

func initCommand(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	home := t.TempDir()
	argv := []string{"-test.run=^TestCommandProcess$", "--", "init", "--state-dir", dir}
	cmd := exec.Command(os.Args[0], append(argv, args...)...)
	// An empty managed credentials directory prevents native store access
	// and makes any attempt to provision a key fall back to client.key.
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "CREDENTIALS_DIRECTORY=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}
	return cmd
}

// Releases ship for macOS, Linux and Windows, so CI runs this on each of them, also with the
// compiled program.
func TestDemoServesTheDashboardAndStops(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		bin := os.Getenv("CONDUIT_TEST_BINARY")
		if bin == "" {
			bin, args = os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "CONDUIT_STATE_DIR=" + filepath.Join(home, "state"), "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}
		return cmd
	}
	if out, err := command("--version").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "conduit "+proxy.Version {
		t.Fatalf("version: %v: %s", err, out)
	}

	demo := command("serve", "--demo", "--control-addr", "127.0.0.1:0")
	prepareInterrupt(demo)
	stderr, err := demo.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := demo.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = demo.Process.Kill() }()
	log := bufio.NewReader(stderr)
	var said strings.Builder
	var origin string
	for listening := regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+)`); origin == ""; {
		line, err := log.ReadString('\n')
		said.WriteString(line)
		if match := listening.FindStringSubmatch(line); match != nil {
			origin = match[1]
		} else if err != nil {
			t.Fatalf("the demo never started: %v\n%s", err, said.String())
		}
	}

	get := func(path, contentType string) []byte {
		t.Helper()
		resp, err := http.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), contentType) {
			t.Fatalf("%s: HTTP %d %s %v", path, resp.StatusCode, resp.Header.Get("Content-Type"), err)
		}
		return body
	}
	script := regexp.MustCompile(`src="(/assets/[^"]+\.js)"`).FindSubmatch(get("/", "text/html"))
	if script == nil {
		t.Fatal("the page loads no script")
	}
	get(string(script[1]), "application/javascript")
	var dash struct {
		Demo bool `json:"demo"`
	}
	if err := json.Unmarshal(get("/api/dashboard", "application/json"), &dash); err != nil || !dash.Demo {
		t.Fatalf("dashboard API: demo %v, %v", dash.Demo, err)
	}

	if err := interrupt(demo); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	rest, _ := io.ReadAll(log)
	if err := demo.Wait(); err != nil || !bytes.Contains(rest, []byte("conduit demo stopped")) {
		t.Fatalf("Ctrl+C did not stop the demo cleanly: %v\n%s%s", err, said.String(), rest)
	}
}

// Without a system secret store the key is a file. A second init must keep it, because
// every tool set up since the first one uses it.
func TestInitKeepsALeftoverClientKey(t *testing.T) {
	dir := t.TempDir()
	key, cfg := filepath.Join(dir, "client.key"), filepath.Join(dir, "config.yaml")
	if out, err := initCommand(t, dir).CombinedOutput(); err != nil {
		t.Fatalf("init: %v: %s", err, out)
	}
	before, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if out, err := initCommand(t, dir).CombinedOutput(); err != nil {
		t.Fatalf("second init: %v: %s", err, out)
	}
	if after, err := os.ReadFile(key); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the key changed: %v", err)
	}
	if runtime.GOOS == "windows" {
		return // Windows uses ACLs instead of POSIX permission bits.
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := initCommand(t, dir).CombinedOutput(); err == nil || !bytes.Contains(out, []byte("client.key must be a private regular file")) {
		t.Fatalf("init took a key that others can read: %v: %s", err, out)
	}
}
