//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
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

// nobody is an address where nothing answers. A port that was free a moment ago is not one: the
// tests of other packages run at the same time, and the system may give it to them.
const nobody = "127.0.0.1:1"

var givenAddresses sync.Map

// freeAddress is one to listen on. It stays below the ports that the system hands out by
// itself, for the same reason.
func freeAddress(t *testing.T) string {
	t.Helper()
	for range 100 {
		addr := fmt.Sprintf("127.0.0.1:%d", 20000+rand.IntN(12000))
		if _, given := givenAddresses.LoadOrStore(addr, true); given {
			continue
		}
		if l, err := net.Listen("tcp", addr); err == nil {
			l.Close()
			return addr
		}
	}
	t.Fatal("no free port")
	return ""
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
	home, nobody := t.TempDir(), "http://"+nobody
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
		{stub.URL, "resets bogus", "usage: conduit resets"},
		{stub.URL, "resets use", "usage: conduit resets use"},
		{stub.URL, "resets use nosuch", "To use it, add --yes"},
		{stub.URL, "resets auto maybe", "usage: conduit resets auto on|off"},
		{stub.URL, "resets auto on --before 3d", "between 5 minutes and 48 hours"},
		{nobody, "pause nosuch", "conduit serve"},
		{nobody, "status", "conduit serve"},
		{nobody, "burn", "conduit serve"},
		{nobody, "models", "conduit serve"},
		{nobody, "traffic", "conduit serve"},
		{nobody, "watch", "conduit serve"},
		{nobody, "auto", "conduit serve"},
		{nobody, "accounts restore x", "conduit serve"},
		{nobody, "resets", "conduit serve"},
		{nobody, "resets use x --yes", "conduit serve"},
		{nobody, "resets auto on", "conduit serve"},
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

// resetStub is a Conduit with one account that has two banked resets. answer replies to every
// change, and asked is what was asked for so far.
func resetStub(t *testing.T, answer http.HandlerFunc, accounts ...pool.AccountStatus) (base string, asked func() string) {
	t.Helper()
	var changes lockedBuffer
	if len(accounts) == 0 {
		accounts = []pool.AccountStatus{bankedAccount("Pro", 54, 38*time.Hour, 20*day)}
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/dashboard":
			io.WriteString(w, `{"csrfToken":"fixture"}`)
		case "GET " + resetsPath:
			_ = json.NewEncoder(w).Encode(resetsOf(false, accounts...))
		case "GET /api/v1/usage":
			_ = json.NewEncoder(w).Encode(reply(accounts...))
		case "POST " + resetsPath:
			if r.Header.Get("X-Conduit-CSRF") != "fixture" {
				t.Error("a change without its token")
			}
			raw, _ := io.ReadAll(r.Body)
			fmt.Fprintf(&changes, "%s\n", raw)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			answer(w, r)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(stub.Close)
	return stub.URL, changes.String
}

const (
	refilled = `{"accepted":true,  "summary":"A banked reset refilled Codex · Pro","detail":"54% of the week came back, and a new week has begun."}`
	usesOne  = `{"account":"Pro.json","op":"use","reset":"pro-1"}` + "\n"
	usesTwo  = `{"account":"Pro.json","op":"use","reset":"pro-2"}` + "\n"
)

// A reset cannot be taken back, so nothing but a yes may use one, and only the one that was shown.
func TestUsingAResetTakesAYes(t *testing.T) {
	const exact = " If this is what you want: conduit resets use Pro.json --reset pro-1 --yes\n"
	for _, tc := range []struct {
		name, args, stdin string
		stdout, stderr    string // How each ends.
		asked             string
	}{
		{"nobody to ask", "use Pro", "", "This cannot be undone.\n\n", "nothing was used, because there is no terminal to ask in." + exact, ""},
		{"a yes from a pipe", "use Pro", "y\n", "This cannot be undone.\n\n", "nothing was used, because there is no terminal to ask in." + exact, ""},
		{"json", "use Pro --json", "", `{"error":"--json does not ask, and a reset cannot be taken back. To use it, add --yes"}` + "\n", "", ""},
		{"yes", "use Pro --yes", "", "This cannot be undone.\n\nA banked reset refilled Codex · Pro. 54% of the week came back, and a new week has begun.\n", "", usesOne},
		{"yes to another", "--yes use --reset pro-2 Pro", "", "and a new week has begun.\n", "", usesTwo},
		{"yes to one that is gone", "use Pro --yes --reset pro-0", "", "", "Codex · Pro has no banked reset \"pro-0\". It has pro-1 and pro-2\n", ""},
		{"yes in json", "use Pro --json --yes", "", refilled + "\n", "", usesOne},
	} {
		base, asked := resetStub(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, refilled) })
		cmd := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, append([]string{"resets"}, strings.Fields(tc.args)...)...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if tc.stdin != "" {
			cmd.Stdin = strings.NewReader(tc.stdin)
		}
		err := cmd.Run()
		if (err == nil) != (tc.asked != "") || !strings.HasSuffix(stdout.String(), tc.stdout) || !strings.HasSuffix(stderr.String(), tc.stderr) || (tc.stderr == "") != (stderr.Len() == 0) || asked() != tc.asked {
			t.Errorf("%s: %v, asked %q\nstdout:\n%s\nstderr:\n%s", tc.name, err, asked(), stdout.String(), stderr.String())
		}
	}
	// The null device passes for a terminal, and never answers.
	base, asked := resetStub(t, func(http.ResponseWriter, *http.Request) {})
	cmd := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resets", "use", "Pro")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil || asked() != "" || stderr.String() != "conduit: nothing was used, because there was no answer."+exact {
		t.Errorf("no answer: %v, asked %q, %s", err, asked(), stderr.String())
	}
}

func TestAResetIsUsedWhenAPersonSaysSo(t *testing.T) {
	for answer, wants := range map[string][]string{
		"n\n": {"", "Nothing was used."}, "\n": {"", "Nothing was used."}, "yep\n": {"", "Nothing was used."},
		"y\n": {usesOne, "A banked reset refilled Codex · Pro."}, "YES\n": {usesOne, "A banked reset refilled Codex · Pro."},
	} {
		t.Run(fmt.Sprintf("%q", answer), func(t *testing.T) {
			t.Parallel()
			base, asked := resetStub(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, refilled) })
			cmd := inTerminal(t, personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resets", "use", "Pro"))
			var out lockedBuffer
			cmd.Stdout, cmd.Stderr = &out, &out
			keys, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for start := time.Now(); !strings.Contains(out.String(), "Use it? [y/N] "); time.Sleep(10 * time.Millisecond) {
				if time.Since(start) > 15*time.Second {
					t.Fatalf("never asked:\n%s", out.String())
				}
			}
			if asked() != "" {
				t.Fatal("used before the answer")
			}
			_, _ = io.WriteString(keys, answer)
			err = cmd.Wait()
			if text := out.String(); (err == nil) != (wants[0] != "") || asked() != wants[0] || !strings.Contains(text, wants[1]) || !strings.Contains(text, "gives back less than waiting would") {
				t.Errorf("%v, asked %q:\n%s", err, asked(), text)
			}
		})
	}
}

// What became of the reset is the one thing that matters when it did not work.
func TestAResetThatWasRefusedOrLost(t *testing.T) {
	const look = "The reset may have been used. Look before you try again: conduit resets\n"
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"refused", 409, `{"error":"Codex · Pro has no such reset. It was used, or it has expired"}`, "conduit: Codex · Pro has no such reset. It was used, or it has expired\n"},
		{"not read", 503, `{"error":"Conduit could not read Codex · Pro just now, so it used nothing. Try again in a minute"}`, "conduit: Conduit could not read Codex · Pro just now, so it used nothing. Try again in a minute\n"},
		{"unconfirmed", 502, `{"error":"The answer from OpenAI got lost. Look here again before you try another"}`, "conduit: The answer from OpenAI got lost. Look here again before you try another\n"},
		{"not from Conduit", 502, "<html>fixture-private", "conduit: HTTP 502. " + look},
		{"cut off", 0, "", ". " + look},
	} {
		base, asked := resetStub(t, func(w http.ResponseWriter, _ *http.Request) {
			if tc.status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		})
		env := []string{"CONDUIT_CONTROL_URL=" + base}
		var stderr strings.Builder
		cmd := personCommand(t, t.TempDir(), env, "resets", "use", "Pro", "--yes")
		cmd.Stderr = &stderr
		if err := cmd.Run(); err == nil || asked() != usesOne || !strings.HasSuffix(stderr.String(), tc.want) || strings.Contains(stderr.String(), "private") {
			t.Errorf("%s: %v, asked %q, %s", tc.name, err, asked(), stderr.String())
		}
		out, err := personCommand(t, t.TempDir(), env, "resets", "use", "Pro", "--yes", "--json").Output()
		var said struct{ Error string }
		if err == nil || json.Unmarshal(out, &said) != nil || said.Error == "" || strings.HasPrefix(tc.body, "{") && string(out) != tc.body+"\n" {
			t.Errorf("%s in json: %v, %s", tc.name, err, out)
		}
	}
}

func TestAutomaticUseIsSwitchedWithItsTime(t *testing.T) {
	const saved = `{"accepted":true,  "summary":"Conduit uses banked resets before they expire","automatic":true,"leadMinutes":60}`
	for args, want := range map[string]string{
		"auto on":                 `{"on":true,"op":"automatic"}`,
		"auto on --before 1h":     `{"leadMinutes":60,"on":true,"op":"automatic"}`,
		"--before=2d auto ON":     `{"leadMinutes":2880,"on":true,"op":"automatic"}`,
		"auto off":                `{"on":false,"op":"automatic"}`,
		"auto on --before 1m":     "",
		"auto on --before x":      "",
		"auto on off":             "",
		"auto on --before 1h now": "",
	} {
		base, asked := resetStub(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, saved) })
		cmd := func(more ...string) *exec.Cmd {
			return personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, append(append([]string{"resets"}, strings.Fields(args)...), more...)...)
		}
		out, err := cmd().CombinedOutput()
		if want == "" {
			if err == nil || asked() != "" {
				t.Errorf("%s: asked %q: %s", args, asked(), out)
			}
			continue
		}
		if err != nil || asked() != want+"\n" || !strings.HasPrefix(string(out), "Conduit uses banked resets before they expire: 1 hour before the end,") {
			t.Errorf("%s: %v, asked %q: %s", args, err, asked(), out)
		}
		if out, err := cmd("--json").CombinedOutput(); err != nil || string(out) != saved+"\n" {
			t.Errorf("%s --json: %v %s", args, err, out)
		}
	}
	base, _ := resetStub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"error":"settings revision conflict"}`)
	})
	if out, err := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resets", "auto", "on").CombinedOutput(); err == nil || string(out) != "conduit: settings revision conflict\n" {
		t.Errorf("a refusal: %v %s", err, out)
	}
}

// Switching it on can use resets in the same second. Conduit then wants to hear that somebody
// knows on which accounts, and the terminal asks.
func TestSwitchingOnAsksBeforeItUsesOne(t *testing.T) {
	const saved = `{"accepted":true,"summary":"Conduit uses banked resets before they expire","automatic":true,"leadMinutes":2880}`
	const warning = "This uses a banked reset on Codex · Work and Codex · Spare now, and that cannot be undone"
	stub := func(t *testing.T, due bool) (base string, accepted func() string) {
		var done lockedBuffer
		base, _ = resetStub(t, func(w http.ResponseWriter, r *http.Request) {
			var body struct{ Named []string }
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			if named := strings.Join(body.Named, " "); due && named != "*" && named != "Work.json Spare.json" {
				w.WriteHeader(http.StatusPreconditionRequired)
				io.WriteString(w, `{"error":"`+warning+`","atOnce":[{"account":"Work.json","title":"Codex · Work"},{"account":"Spare.json","title":"Codex · Spare"}]}`)
				return
			}
			fmt.Fprintf(&done, "%s\n", raw)
			io.WriteString(w, saved)
		})
		return base, done.String
	}
	for _, tc := range []struct {
		args           string
		due            bool
		stdout, stderr string
		accepted       string
	}{
		{"auto on --before 2d", true, warning + ".\n", "conduit: nothing was changed, because there is no terminal to ask in. If this is what you want: conduit resets auto on --before 2d --yes\n", ""},
		{"auto on --control BASE", true, warning + ".\n", "conduit: nothing was changed, because there is no terminal to ask in. If this is what you want: conduit resets auto on --control BASE --yes\n", ""},
		{"auto on --before 2d --json", true, `{"error":"` + warning + `. To do it, add --yes"}` + "\n", "", ""},
		{"auto on --before 2d --yes", true, "Conduit uses banked resets before they expire: 48 hours before the end,", "", `{"leadMinutes":2880,"named":["*"],"on":true,"op":"automatic"}` + "\n"},
		{"auto on --yes --json", true, saved + "\n", "", `{"named":["*"],"on":true,"op":"automatic"}` + "\n"},
		{"auto on", false, "Conduit uses banked resets before they expire:", "", `{"on":true,"op":"automatic"}` + "\n"},
	} {
		base, accepted := stub(t, tc.due)
		fill := func(text string) string { return strings.ReplaceAll(text, "BASE", base) }
		cmd := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, append([]string{"resets"}, strings.Fields(fill(tc.args))...)...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if said := strings.Join(strings.Fields(stdout.String()), " "); (err == nil) != (tc.accepted != "") || accepted() != tc.accepted || !strings.HasPrefix(said, strings.TrimSpace(tc.stdout)) || strings.Join(strings.Fields(stderr.String()), " ") != strings.TrimSpace(fill(tc.stderr)) {
			t.Errorf("%s: %v, accepted %q\nstdout:\n%s\nstderr:\n%s", tc.args, err, accepted(), stdout.String(), stderr.String())
		}
	}
	for answer, want := range map[string]string{"n\n": "", "y\n": `{"named":["Work.json","Spare.json"],"on":true,"op":"automatic"}` + "\n"} {
		base, accepted := stub(t, true)
		cmd := inTerminal(t, personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resets", "auto", "on"))
		var out lockedBuffer
		cmd.Stdout, cmd.Stderr = &out, &out
		keys, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for start := time.Now(); !strings.Contains(out.String(), "Turn it on? [y/N] "); time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 15*time.Second {
				t.Fatalf("never asked:\n%s", out.String())
			}
		}
		_, _ = io.WriteString(keys, answer)
		if err := cmd.Wait(); (err == nil) != (want != "") || accepted() != want {
			t.Errorf("%q: %v, accepted %q:\n%s", answer, err, accepted(), out.String())
		}
	}
}

// Within the hour, and while the figure is still the old one, another reset would be wasted.
func TestASecondResetWaitsUntilTheFirstShows(t *testing.T) {
	a := bankedAccount("Pro", 54, 38*time.Hour, 20*day)
	a.LastReset = &pool.ResetUse{ID: "pro-0", At: fixtureNow.Add(-6 * time.Minute).Format(time.RFC3339), Window: "weekly", Refilled: 54}
	base, asked := resetStub(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, refilled) }, a)
	out, err := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resets", "use", "Pro", "--yes").CombinedOutput()
	if err == nil || asked() != "" || !strings.Contains(string(out), "a reset was used on Codex · Pro 6m ago, and OpenAI does not show it yet") {
		t.Errorf("%v, asked %q: %s", err, asked(), out)
	}
}

func TestEveryFormOfResetsHasHelp(t *testing.T) {
	for args, wants := range map[string][]string{
		"resets":      {"Usage: conduit resets [--json]", "conduit resets use <account>", "conduit resets auto on", "on the providers' own pages"},
		"resets use":  {"Usage: conduit resets use <account> [--reset ID] [--yes] [--json]", "It cannot be undone.", "once more than 20% of an allowance is used", "-reset ID"},
		"resets auto": {"Usage: conduit resets auto on|off [--before 1h] [--yes] [--json]", "It is off until you turn", "its computer awake", "-before time"},
	} {
		out, err := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=http://127.0.0.1:1"}, append(strings.Fields(args), "--help")...).CombinedOutput()
		if err != nil {
			t.Errorf("%s --help: %v", args, err)
		}
		for _, want := range wants {
			if !strings.Contains(string(out), want) {
				t.Errorf("%s --help lacks %q:\n%s", args, want, out)
			}
		}
	}
}

// Ending a pin or a pause can use a banked reset in the same second. The terminal asks first.
func TestEndingARuleAsksBeforeItUsesOne(t *testing.T) {
	const warning = "This uses a banked reset on Codex · Work now, and that cannot be undone"
	stub := func(t *testing.T) (base string, accepted func() string) {
		var done lockedBuffer
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/dashboard":
				io.WriteString(w, `{"csrfToken":"fixture"}`)
			case "GET /api/v1/usage":
				_ = json.NewEncoder(w).Encode(reply(bankedAccount("Work", 100, 38*time.Hour)))
			case "POST /api/v1/overrides":
				var body struct{ Named []string }
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &body)
				if named := strings.Join(body.Named, " "); named != "*" && named != "Work.json" {
					w.WriteHeader(http.StatusPreconditionRequired)
					io.WriteString(w, `{"error":"`+warning+`","atOnce":[{"account":"Work.json","title":"Codex · Work"}]}`)
					return
				}
				fmt.Fprintf(&done, "%s\n", raw)
				io.WriteString(w, `{"accepted":true,"changed":true,"overrides":[]}`)
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			}
		}))
		t.Cleanup(srv.Close)
		return srv.URL, done.String
	}
	for args, want := range map[string]struct{ says, accepted string }{
		"unpin codex":       {"nothing was changed, because there is no terminal to ask in. If this is what you want: conduit unpin codex --yes", ""},
		"auto":              {"If this is what you want: conduit auto --yes", ""},
		"resume Work":       {warning + ".", ""},
		"unpin --json":      {`{"error":"` + warning + `. To do it, add --yes"}`, ""},
		"unpin codex --yes": {"Removed the Codex pin.", `{"named":["*"],"op":"unpin","provider":"codex"}` + "\n"},
	} {
		base, accepted := stub(t)
		out, err := personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, strings.Fields(args)...).CombinedOutput()
		if (err == nil) != (want.accepted != "") || accepted() != want.accepted || !strings.Contains(strings.Join(strings.Fields(string(out)), " "), want.says) {
			t.Errorf("%s: %v, accepted %q:\n%s", args, err, accepted(), out)
		}
	}
	for answer, want := range map[string]string{"n\n": "", "y\n": `{"account":"Work","named":["Work.json"],"op":"resume"}` + "\n"} {
		base, accepted := stub(t)
		cmd := inTerminal(t, personCommand(t, t.TempDir(), []string{"CONDUIT_CONTROL_URL=" + base}, "resume", "Work"))
		var out lockedBuffer
		cmd.Stdout, cmd.Stderr = &out, &out
		keys, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for start := time.Now(); !strings.Contains(out.String(), "Do it? [y/N] "); time.Sleep(10 * time.Millisecond) {
			if time.Since(start) > 15*time.Second {
				t.Fatalf("never asked:\n%s", out.String())
			}
		}
		_, _ = io.WriteString(keys, answer)
		if err := cmd.Wait(); (err == nil) != (want != "") || accepted() != want {
			t.Errorf("%q: %v, accepted %q:\n%s", answer, err, accepted(), out.String())
		}
	}
}
