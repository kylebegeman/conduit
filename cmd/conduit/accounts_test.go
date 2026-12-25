//go:build unix

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/ops"
)

// onPath is a PATH where conduit is the compiled program under test, as after an install.
func onPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if binary := os.Getenv("CONDUIT_TEST_BINARY"); binary != "" {
		if err := os.Symlink(binary, filepath.Join(dir, "conduit")); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Run the real argument parser against the same isolated demo used by the UI.
func TestAccountCommands(t *testing.T) {
	server := httptest.NewServer(ops.NewServer(ops.ServerOptions{Demo: true}))
	defer server.Close()
	dir := t.TempDir()
	path := onPath(t)
	run := func(ok bool, args ...string) string {
		t.Helper()
		binary := os.Getenv("CONDUIT_TEST_BINARY")
		if binary == "" {
			binary = os.Args[0]
			args = append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)
		}
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + path, "HOME=" + dir, "CONDUIT_STATE_DIR=" + dir, "CONDUIT_TEST_CHILD=1", "CONDUIT_CONTROL_URL=" + server.URL, "GORACE=atexit_sleep_ms=0"}
		out, err := cmd.CombinedOutput()
		if ok != (err == nil) {
			t.Fatalf("%v: %v %.300s", args, err, out)
		}
		return string(out)
	}
	// The attention fixture offers this model on an eligible account while
	// a separate gateway hold blocks dispatch.
	fixture := ops.NewServer(ops.ServerOptions{Demo: true})
	attention := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		q.Set("scenario", "attention")
		r.URL.RawQuery = q.Encode()
		fixture.ServeHTTP(w, r)
	}))
	defer attention.Close()
	for _, command := range []string{"explain", "preflight"} {
		args := []string{command, "claude-fable-5-2", "--control", attention.URL}
		out := run(command == "explain", args...)
		if !strings.Contains(out, "is cooling down after a rate limit (HTTP 429). Try again in ") && !strings.Contains(out, "It is cooling down after a rate limit (HTTP 429). Try again in ") || !strings.Contains(out, "m, at ") {
			t.Fatalf("%s lost retry timing: %s", command, out)
		}
		raw := run(command == "explain", append(args, "--json")...)
		var v struct {
			ReasonCode, CooldownUntil, State string
			RetryAfterSeconds                int
			Accounts                         []struct{ Eligible bool }
		}
		if json.Unmarshal([]byte(raw), &v) != nil || v.ReasonCode != "cooldown" || v.CooldownUntil == "" || v.RetryAfterSeconds <= 0 || command == "explain" && (v.State != "unavailable" || len(v.Accounts) != 3) {
			t.Fatalf("%s lost cooldown details: %s", command, raw)
		}
	}
	if out := run(true, "explain", "claude-sonnet-5-5", "--control", attention.URL); strings.Contains(out, "Try again") {
		t.Fatal("cooldown changed an unrelated model")
	}
	// Scripts read exactly what the server sent, whatever the text form says.
	for path, args := range map[string][]string{"/api/v1/health": {"status", "--json"}, "/api/v1/usage": {"burn", "--used", "--json"}, resetsPath: {"resets", "--json"}} {
		fixed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				t.Errorf("%v also read %s", args, r.URL.Path)
			}
			w.Write([]byte(`{"z":1,  "a":[2]}`))
		}))
		if out := run(true, append(args, "--control", fixed.URL)...); out != `{"z":1,  "a":[2]}`+"\n" {
			t.Errorf("%v changed the reply: %q", args, out)
		}
		fixed.Close()
	}
	if out := run(false, "traffic", "--status", "faild"); !strings.Contains(out, "Use success, failed, refused or aborted") {
		t.Errorf("unknown status accepted: %s", out)
	}
	if out := run(false, "brun"); out != "conduit: unknown command \"brun\". Did you mean conduit burn?\n" {
		t.Errorf("unknown command: %q", out)
	}
	if out := run(true, "traffic"); !strings.Contains(out, "Codex · Pro Max was rate limited, then Codex · Pro #2 answered.") {
		t.Errorf("failover does not name the accounts: %s", out)
	}
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"models":[],"cooldowns":[{"model":"external-demo","until":"2030-12-12T00:00:00.123456Z","retryAfterSec":7,"reason":"Upstream returned HTTP 503"}]}`))
	}))
	defer external.Close()
	if out := run(true, "explain", "external-demo", "--control", external.URL); !strings.Contains(out, "Try again in 7s") || !strings.Contains(out, "HTTP 503") {
		t.Fatalf("missing external cooldown: %s", out)
	}
	run(false, "explain", "one", "extra")
	if raw := run(true, "providers", "rename", "codex", "Team", "models", "--json"); !json.Valid([]byte(raw)) || !strings.Contains(raw, `"displayName":"Team models"`) {
		t.Fatalf("provider mutation: %s", raw)
	}
	for _, command := range [][]string{{"providers", "list"}, {"accounts"}, {"burn"}, {"explain", "gpt-6-astra"}, {"preflight", "--provider", "codex"}} {
		if !strings.Contains(run(true, command...), "Team models") {
			t.Errorf("missing provider label in %v", command)
		}
	}
	run(true, "accounts", "rename", "codex-pro.json", "Work")
	if !strings.Contains(run(true, "pause", "Work"), "Paused Work.") || !strings.Contains(run(true, "accounts", "list"), "Paused") {
		t.Fatal("missing routing label")
	}
	if !strings.Contains(run(true, "unpin", "codex"), "Team models has no pin to remove.") {
		t.Fatal("missing provider label")
	}
	// The tables show "Studio" under Claude, so that is what a person types.
	if out := run(true, "pause", "studio"); !strings.Contains(out, "Paused Claude · Studio.") {
		t.Fatalf("a short name was not understood: %s", out)
	}
	run(true, "resume", "Studio")
	run(true, "pin", "codex-promax.json")
	if out := run(false, "resume", "Codex · Reserve"); !strings.Contains(out, "Codex · Reserve is set aside while Codex · Pro Max is pinned. Bring it back: conduit unpin codex") {
		t.Fatalf("a refusal needs names and a command: %s", out)
	}
	run(true, "unpin", "codex")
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
	// Using a reset takes a yes and names the very one, so the same command cannot use another.
	const exact = "conduit resets use codex-promax.json --reset rc-4-1 --yes"
	if out := run(false, "resets", "use", "Pro Max"); !strings.Contains(out, "54% of the week comes back") || !strings.Contains(out, exact) {
		t.Fatalf("no numbers, or no command: %s", out)
	}
	if out := run(true, strings.Fields(exact)[1:]...); !strings.Contains(out, "A banked reset refilled Codex · Pro Max. 54% of the week came back, and a new week has begun.") {
		t.Fatalf("not used: %s", out)
	}
	if out := run(false, strings.Fields(exact)[1:]...); !strings.Contains(out, `has no banked reset "rc-4-1". It has rc-4-2`) {
		t.Fatalf("used twice: %s", out)
	}
	run(true, "resets", "auto", "on", "--before", "1d")
	if out := run(true, "resets"); !strings.Contains(out, "Uses it in ") && !strings.Contains(out, "Leaves it: ") || !strings.Contains(out, "The last one was used just now on Codex · Pro Max, by hand.") {
		t.Fatalf("no plan, or no trace of the last one: %s", out)
	}
	if out := run(true, "resets", "auto", "off"); !strings.Contains(out, "The time is kept for later: 24 hours before the end.") {
		t.Fatalf("the time was lost: %s", out)
	}
	run(true, "providers", "reset", "codex")
	if strings.Contains(run(true, "providers", "--json"), "Team models") {
		t.Fatal("provider reset did not take")
	}
	run(false, "providers", "rename", "unknown", "Value")
	run(false, "accounts", "remove", "Work", "extra")
}
