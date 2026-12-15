//go:build unix

package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/ops"
)

// Run the real argument parser against the same isolated demo used by the UI.
func TestAccountCommands(t *testing.T) {
	server := httptest.NewServer(ops.NewServer(ops.ServerOptions{Demo: true}))
	defer server.Close()
	dir := t.TempDir()
	run := func(ok bool, args ...string) string {
		t.Helper()
		binary := os.Getenv("CONDUIT_TEST_BINARY")
		if binary == "" {
			binary = os.Args[0]
			args = append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)
		}
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "CONDUIT_STATE_DIR=" + dir, "CONDUIT_TEST_CHILD=1", "CONDUIT_CONTROL_URL=" + server.URL, "GORACE=atexit_sleep_ms=0"}
		out, err := cmd.CombinedOutput()
		if ok != (err == nil) {
			t.Fatalf("%v: %v %.300s", args, err, out)
		}
		return string(out)
	}
	if raw := run(true, "providers", "rename", "codex", "Team", "models", "--json"); !json.Valid([]byte(raw)) || !strings.Contains(raw, `"displayName":"Team models"`) {
		t.Fatalf("provider mutation: %s", raw)
	}
	for _, command := range [][]string{{"providers", "list"}, {"accounts"}, {"burn"}, {"explain", "gpt-6-astra"}, {"preflight", "--provider", "codex"}} {
		if !strings.Contains(run(true, command...), "Team models") {
			t.Errorf("missing provider label in %v", command)
		}
	}
	run(true, "accounts", "rename", "codex-pro.json", "Work")
	if !strings.Contains(run(true, "pause", "Work"), "Team models") || !strings.Contains(run(true, "accounts", "list"), "paused") {
		t.Fatal("missing routing label")
	}
	run(true, "accounts", "archive", "Work", "--control", server.URL)
	run(true, "auto")
	if strings.Contains(run(true, "accounts", "list", "--json"), "codex-pro.json") || !strings.Contains(run(true, "accounts", "--archived", "list"), "Work") {
		t.Fatal("archive did not move the account")
	}
	if raw := run(false, "accounts", "archive", "Work", "--json"); !json.Valid([]byte(raw)) || !strings.Contains(raw, `"error"`) {
		t.Fatalf("expected structured failure: %s", raw)
	}
	run(false, "resume", "Work")
	run(true, "accounts", "restore", "codex-pro.json")
	run(true, "archive", "Work")
	run(true, "restore", "codex-pro.json")
	if !strings.Contains(run(true, "accounts", "list"), "Work") || !strings.Contains(run(true, "accounts", "archived", "--json"), `"accounts":[]`) {
		t.Fatal("restore did not preserve account name")
	}
	run(true, "providers", "reset", "codex")
	if strings.Contains(run(true, "providers", "--json"), "Team models") {
		t.Fatal("provider reset did not take")
	}
	run(false, "providers", "rename", "unknown", "Value")
	run(false, "accounts", "remove", "Work", "extra")
}
