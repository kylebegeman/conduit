//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// What a person at a terminal is told, and what a script gets instead. Every command here is
// the real one in a child process, with its own HOME and nothing but stub servers to talk to.

func personCommand(t *testing.T, home string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], append([]string{"-test.run=^TestCommandProcess$", "--"}, args...)...)
	cmd.Dir = home
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "CONDUIT_STATE_DIR=" + home, "CONDUIT_TEST_CHILD=1", "GORACE=atexit_sleep_ms=0"}, env...)
	return cmd
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestErrorsAreJSONWhenAnswersAre(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dashboard":
			io.WriteString(w, `{"csrfToken":"fixture"}`)
		case "/api/v1/availability":
			io.WriteString(w, `{"models":[{"id":"gpt-one"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":"no account matches"}`)
		}
	}))
	defer stub.Close()
	home, nobody := t.TempDir(), "http://"+freeAddress(t)
	for _, tc := range []struct{ base, args, want string }{
		{stub.URL, "pause nosuch", "no account matches"},
		{stub.URL, "explain nosuch", "conduit models"},
		{stub.URL, "explain", "usage: conduit explain"},
		{stub.URL, "traffic --status faild", "Use success, failed, refused or aborted"},
		{stub.URL, "clients bogus", "usage: conduit clients"},
		{stub.URL, "clients apply missing.json", "read policy file"},
		{stub.URL, "watch bogus", "usage: conduit watch"},
		{stub.URL, "accounts bogus", "usage: conduit accounts"},
		{stub.URL, "accounts archive nosuch", "no account matches"},
		{stub.URL, "providers bogus", "usage: conduit providers"},
		{stub.URL, "preflight", "usage: conduit preflight"},
		{stub.URL, "replay missing.json", "read snapshot"},
		{stub.URL, "migrate", "expected --source"},
		{nobody, "pause nosuch", "conduit serve"},
		{nobody, "status", "conduit serve"},
		{nobody, "burn", "conduit serve"},
		{nobody, "models", "conduit serve"},
		{nobody, "traffic", "conduit serve"},
		{nobody, "watch", "conduit serve"},
		{nobody, "auto", "conduit serve"},
		{nobody, "accounts restore x", "conduit serve"},
	} {
		env := []string{"CONDUIT_CONTROL_URL=" + tc.base, "CONDUIT_URL=" + tc.base, "CONDUIT_TEST_TYPED=1"}
		// The flag comes first, because migrate reads its flags in order.
		words := strings.Fields(tc.args)
		cmd := personCommand(t, home, env, append([]string{words[0], "--json"}, words[1:]...)...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var reply map[string]string
		if cmd.ProcessState.ExitCode() != 1 || stderr.Len() > 0 || json.Unmarshal(out, &reply) != nil || len(reply) != 1 || !strings.Contains(reply["error"], tc.want) {
			t.Errorf("%s: %v, stdout %s, stderr %s", tc.args, err, out, stderr.String())
		}
	}
	// Without --json the same error is a sentence, with a command this person can run.
	out, err := personCommand(t, home, []string{"CONDUIT_CONTROL_URL=" + nobody, "CONDUIT_TEST_TYPED=1"}, "status").CombinedOutput()
	if want := "Start it with " + shellWord(os.Args[0]) + " serve, or run " + shellWord(os.Args[0]) + " doctor\n"; err == nil || !strings.HasSuffix(string(out), want) {
		t.Errorf("%v: got %s, want %s", err, out, want)
	}
}

func TestAnEmptyModelListSaysWhatToDo(t *testing.T) {
	for _, tc := range []struct{ name, health, accounts, want string }{
		{"pool", `{"upstreams":[{"kind":"ollama","origin":"http://127.0.0.1:1"},{"kind":"cliproxyapi","origin":"embedded"}]}`, "", "No models yet. Connect an account in the dashboard (conduit dashboard), or run conduit login codex (or claude, antigravity, xai).\n"},
		{"pool with an account", `{"upstreams":[{"kind":"cliproxyapi","origin":"embedded"}]}`, `{"name":"a.json"}`, "No models for this client now, though Conduit has 1 account. See what they need with conduit status, and what the client may use with conduit clients.\n"},
		{"one server", `{"upstreams":[{"kind":"openai","origin":"http://127.0.0.1:11434"}]}`, "", "No models yet. The server behind Conduit at http://127.0.0.1:11434 offers none. Add a model there, then run conduit models again.\n"},
		{"two servers", `{"upstreams":[{"kind":"openai"},{"kind":"ollama"}]}`, "", "No models yet. The servers behind Conduit offer none. Add a model to one of them, then run conduit models again.\n"},
		{"unknown", `not found`, "", "No models yet. Look for the cause: conduit doctor\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/models":
					io.WriteString(w, `{"object":"list","data":[]}`)
				case "/healthz":
					io.WriteString(w, tc.health)
				case "/api/v1/usage":
					fmt.Fprintf(w, `{"accounts":[%s]}`, tc.accounts)
				}
			}))
			defer stub.Close()
			env := []string{"CONDUIT_URL=" + stub.URL, "CONDUIT_CONTROL_URL=" + stub.URL, "CONDUIT_API_KEY=fixture"}
			if out, err := personCommand(t, t.TempDir(), env, "models").CombinedOutput(); err != nil || string(out) != tc.want {
				t.Errorf("%v\ngot  %s\nwant %s", err, out, tc.want)
			}
			if out, err := personCommand(t, t.TempDir(), env, "models", "--json").CombinedOutput(); err != nil || string(out) != `{"object":"list","data":[]}`+"\n" {
				t.Errorf("--json changed: %v %s", err, out)
			}
		})
	}
}

// xAI signs in with a code, so no provider port is opened here.
func TestLoginEndsWithAnAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		code         int
		wants        []string
	}{
		{"known", `{"status":"completed","account":"xai-one.json","known":true}`, 200, []string{
			"This xAI account was already here, as Home. It is signed in again.",
			"It keeps that name. To change it: conduit accounts rename xai-one.json Second",
			"To add a second xAI account, sign out on xAI's page first",
		}},
		{"new", `{"status":"completed","account":"xai-one.json"}`, 200, []string{"Connected xai account: xai-one.json"}},
		{"denied", `{"status":"error","reason":"denied"}`, 200, []string{"conduit: the sign-in was declined on xAI's page. To approve it, try again: conduit login xai"}},
		{"no reason", `{"status":"failed"}`, 200, []string{"conduit: the sign-in did not finish. Try again: conduit login xai"}},
		{"lost", `{"error":"invalid or expired sign-in state"}`, 400, []string{"conduit: Conduit lost track of this sign-in"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Action, Name string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch {
				case r.URL.Path == "/api/dashboard":
					io.WriteString(w, `{"csrfToken":"fixture"}`)
				case r.URL.Path == "/api/v1/usage":
					io.WriteString(w, `{"accounts":[{"name":"xai-one.json","provider":"xai","displayName":"Home"}]}`)
				case body.Action == "start" && body.Name == "Second":
					io.WriteString(w, `{"authUrl":"https://example.test/device","state":"fixture","userCode":"AB-12"}`)
				case body.Action == "status":
					w.WriteHeader(tc.code)
					io.WriteString(w, tc.status)
				default:
					t.Errorf("unexpected %s %s", r.URL.Path, body.Action)
				}
			}))
			defer stub.Close()
			out, err := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + stub.URL}, "login", "xai", "--name", "Second", "--no-open").CombinedOutput()
			if (err == nil) != strings.Contains(tc.status, "completed") {
				t.Errorf("exit: %v", err)
			}
			for _, want := range tc.wants {
				if !strings.Contains(string(out), want) {
					t.Errorf("missing %q in\n%s", want, out)
				}
			}
			before, _, _ := strings.Cut(string(out), "https://example.test/device")
			if want := "xAI's subscription allowance covers its own apps. API use is billed separately.\nxAI's limits: https://docs.grok.com/x-subscription/usage-limits\n"; !strings.HasPrefix(before, want) {
				t.Errorf("the provider's rule does not come before the sign-in address:\n%s", out)
			}
		})
	}
}

// inTerminal runs a command the way a person does. script gives it a terminal of its own.
func inTerminal(t *testing.T, cmd *exec.Cmd) *exec.Cmd {
	t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("no script command here")
	}
	args := append([]string{"-q", "/dev/null"}, cmd.Args...)
	if runtime.GOOS == "linux" {
		words := make([]string, len(cmd.Args))
		for i, arg := range cmd.Args {
			words[i] = shellWord(arg)
		}
		args = []string{"-qefc", "exec " + strings.Join(words, " "), "/dev/null"}
	} else if runtime.GOOS != "darwin" {
		t.Skip("script takes other arguments here")
	}
	in := exec.CommandContext(t.Context(), script, args...)
	in.Dir, in.Env = cmd.Dir, cmd.Env
	return in
}

// The bare program and conduit serve, seen by a person and by a service log.
func TestStartingInATerminalSaysWhereToGo(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config bool
		person []string
		log    string
	}{
		{"no config", false, []string{"Requests go to the server at http://127.0.0.1:1.", "Subscriptions and a dashboard start with conduit setup."}, "role=gateway"},
		{"config", true, []string{"Dashboard:          http://CONTROL", "It runs for as long as this window is open."}, "role=control addr=CONTROL tls=false dashboard=http://CONTROL"},
	} {
		for _, terminal := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, terminal %v", tc.name, terminal), func(t *testing.T) {
				t.Parallel()
				home, gateway, control := t.TempDir(), freeAddress(t), freeAddress(t)
				var args, env []string
				if tc.config {
					args = []string{"serve"}
					text := fmt.Sprintf("version: 1\nstate_dir: %q\nlisteners:\n  local: {addr: %q}\n  control: {addr: %q}\nupstreams:\n  local: {kind: openai, url: \"http://127.0.0.1:1/v1\"}\n", home, gateway, control)
					if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				} else {
					env = []string{"CONDUIT_ADDR=" + gateway, "CONDUIT_UPSTREAM_URL=http://127.0.0.1:1/v1"}
				}
				cmd := personCommand(t, home, env, args...)
				if terminal {
					cmd = inTerminal(t, cmd)
				}
				var out lockedBuffer
				cmd.Stdout, cmd.Stderr = &out, &out
				keys, err := cmd.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if terminal {
						// Ctrl+C. A signal would reach only script and leave Conduit running.
						_, _ = keys.Write([]byte{3})
					} else {
						_ = cmd.Process.Signal(os.Interrupt)
					}
					_ = cmd.Wait()
					if !strings.Contains(out.String(), "conduit stopped") {
						t.Errorf("did not stop:\n%s", out.String())
					}
				}()
				logged := strings.ReplaceAll(tc.log, "CONTROL", control)
				for start := time.Now(); !strings.Contains(out.String(), logged); time.Sleep(20 * time.Millisecond) {
					if time.Since(start) > 15*time.Second {
						t.Fatalf("never logged %q:\n%s", logged, out.String())
					}
				}
				before, _, _ := strings.Cut(out.String(), "time=")
				if !terminal {
					if strings.TrimSpace(before) != "" || strings.Contains(out.String(), "Starting Conduit") {
						t.Fatalf("a log got lines meant for a person:\n%s", out.String())
					}
					return
				}
				for _, want := range append(tc.person, "Address for tools:  http://"+gateway+"/v1") {
					if want = strings.ReplaceAll(want, "CONTROL", control); !strings.Contains(before, want) {
						t.Errorf("missing %q before the log:\n%s", want, out.String())
					}
				}
			})
		}
	}
}
