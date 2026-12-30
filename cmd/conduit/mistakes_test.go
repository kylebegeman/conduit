//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What Conduit says about a configuration with a mistake in it, and what it refuses to do.

func writeFile(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

// doctorCommand points the checks at closed ports, and finds no service manager on its PATH.
func doctorCommand(t *testing.T, home string, args ...string) *exec.Cmd {
	t.Helper()
	nobody := "http://" + freeAddress(t)
	return personCommand(t, home, []string{"PATH=" + home, "CONDUIT_URL=" + nobody, "CONDUIT_CONTROL_URL=" + nobody}, append([]string{"doctor"}, args...)...)
}

func hasAll(t *testing.T, name string, out []byte, wants ...string) {
	t.Helper()
	text := strings.Join(strings.Fields(string(out)), " ")
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s: missing %q in\n%s", name, want, out)
		}
	}
}

const fixtureUpstream = "upstreams:\n  local: {kind: openai, url: \"http://127.0.0.1:1/v1\"}\n"

func TestDoctorNamesTheMistake(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		fails      bool
		wants      []string
	}{
		{"broken", fixtureUpstream + "clients:\n  app:\n     key: fxSecret\n    routes: [chat]\n", true, []string{"line 6 is not valid YAML", "Error config", "Correct it, then run conduit doctor again"}},
		{"mistyped limit", fixtureUpstream + "clients:\n  app:\n    key: fxSecret-with-many-characters\n    request_per_day: 1\n", true, []string{`Error config Line 6: unknown setting "request_per_day" in clients.app. Did you mean requests_per_day?`, "Conduit does not start or reload with it"}},
		{"mistyped timeout", fixtureUpstream + "timeouts: {stream_idel: 5m}\n", false, []string{"OK config Valid, with 1 upstream and 0 clients", `Warning config Line 3: unknown setting "stream_idel" in timeouts. Did you mean stream_idle?`, "Conduit ignores it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			writeFile(t, filepath.Join(home, "config.yaml"), tc.text, 0600)
			out, err := doctorCommand(t, home).CombinedOutput()
			if tc.fails != (err != nil) || bytes.Contains(out, []byte("conduit init")) || bytes.Contains(out, []byte("fxSecret")) {
				t.Errorf("%v\n%s", err, out)
			}
			hasAll(t, "doctor", out, tc.wants...)
			for _, command := range []string{"serve", "t3-code"} {
				if tc.fails {
					out, err := personCommand(t, home, nil, command).CombinedOutput()
					if command == "t3-code" && tc.name != "broken" {
						continue // it only reads the client, and says so if that fails
					}
					if err == nil || bytes.Contains(out, []byte("conduit init")) || bytes.Contains(out, []byte("fxSecret")) || bytes.Contains(out, []byte("listener active")) {
						t.Errorf("%s: %v\n%s", command, err, out)
					}
					if command == "serve" && !regexp.MustCompile(`[Ll]ine 6`).Match(out) {
						t.Errorf("serve does not name the line:\n%s", out)
					}
				}
			}
		})
	}
	out, err := doctorCommand(t, t.TempDir()).CombinedOutput()
	if err != nil {
		t.Errorf("no config is only a warning: %v", err)
	}
	hasAll(t, "doctor without a config", out, "Warning config No config at", "Run: conduit init --preset t3-code")
}

func TestShortClientKeysAreNamedAndNotShown(t *testing.T) {
	home := t.TempDir()
	key := filepath.Join(home, "app.key")
	writeFile(t, key, "fxShort\n", 0600)
	writeFile(t, filepath.Join(home, "config.yaml"), fmt.Sprintf("%slisteners: {local: {addr: %q}}\nclients:\n  app: {key: \"file:%s\", device_keys: {laptop: fxAlso}}\n  long: {key: fixture-key-of-many-characters}\n  build: {key: \"file:%s/build.key\"}\n",
		fixtureUpstream, freeAddress(t), key, home), 0600)
	out, _ := doctorCommand(t, home).CombinedOutput()
	hasAll(t, "doctor", out,
		"Warning secret:client:app Its key is shorter than 16 characters, so it could be guessed Replace it with a random one: conduit rotate-key app --apply",
		"Warning secret:device:app:laptop Its key is shorter", "Use a random key of 32 characters or more",
		"OK secret:client:long",
		"Error secret:client:build Could not read the key of client \"build\" Create it: conduit rotate-key build --apply")
	if bytes.Contains(out, []byte("fxShort")) || bytes.Contains(out, []byte("fxAlso")) {
		t.Errorf("a key was printed:\n%s", out)
	}
	out, err := personCommand(t, home, nil, "serve").CombinedOutput()
	if err == nil {
		t.Fatal("started without a client's key")
	}
	hasAll(t, "serve", out, "Create the missing key: conduit rotate-key build --apply")
}

// A gateway that is running keeps its rules when the file it is asked to reload is wrong.
func TestReloadKeepsTheRunningRules(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"data":[{"id":"one"},{"id":"two"}]}`)
	}))
	defer upstream.Close()
	home, gateway, control := t.TempDir(), freeAddress(t), freeAddress(t)
	path := filepath.Join(home, "config.yaml")
	text := fmt.Sprintf(`version: 1
state_dir: %q
listeners:
  local: {addr: %q, require_auth: true}
  control: {addr: %q}
upstreams:
  local: {kind: openai, url: "%s/v1"}
clients:
  app:
    key: fxShortKey
    allowed_models: [one]
`, home, gateway, control, upstream.URL)
	writeFile(t, path, text+"cooldown: {default: 1s}\n", 0600)
	running := personCommand(t, home, nil, "serve")
	var logs lockedBuffer
	running.Stdout, running.Stderr = &logs, &logs
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = running.Process.Signal(os.Interrupt)
		_ = running.Wait()
	}()
	wait := func(want string) {
		t.Helper()
		for start := time.Now(); !strings.Contains(logs.String(), want); time.Sleep(20 * time.Millisecond) {
			if time.Since(start) > 15*time.Second {
				t.Fatalf("never logged %q:\n%s", want, logs.String())
			}
		}
	}
	wait("role=control")
	hasAll(t, "serve", []byte(logs.String()), `unknown setting \"cooldown\". Did you mean cooldowns?`, "client key is shorter than 16 characters and could be guessed", "client=app")

	env := []string{"CONDUIT_URL=http://" + gateway, "CONDUIT_CONTROL_URL=http://" + control}
	models := func(key string) string {
		out, _ := personCommand(t, home, append(env, "CONDUIT_API_KEY="+key), "models").CombinedOutput()
		return string(out)
	}
	if out := models("fxShortKey"); !strings.Contains(out, "one") || strings.Contains(out, "two") {
		t.Fatalf("the client's list is not in force: %s", out)
	}
	for _, bad := range []struct{ text, want string }{
		{strings.Replace(text, "allowed_models", "allowed_model", 1), `Line 11: unknown setting "allowed_model" in clients.app. Did you mean allowed_models?`},
		{text + "\tbad", "line 12 is not valid YAML"},
	} {
		writeFile(t, path, bad.text, 0600)
		out, err := personCommand(t, home, env, "reload").CombinedOutput()
		if err == nil || strings.Contains(string(out), "fxShortKey") {
			t.Errorf("reloaded a file with a mistake: %s", out)
		}
		hasAll(t, "reload", out, "The running configuration is unchanged.", bad.want)
		if out := models("fxShortKey"); !strings.Contains(out, "one") || strings.Contains(out, "two") {
			t.Fatalf("a refused reload changed the rules: %s", out)
		}
	}
	_ = running.Process.Signal(syscall.SIGHUP)
	for start := time.Now(); strings.Count(logs.String(), "reload rejected") < 3; time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 15*time.Second {
			t.Fatalf("SIGHUP said nothing:\n%s", logs.String())
		}
	}

	// A new client needs one command for its key, and no restart.
	key := filepath.Join(home, "keys", "build.key")
	added := text + fmt.Sprintf("  build: {key: \"file:%s\"}\ntimeout: {}\n", key)
	writeFile(t, path, added, 0600)
	out, err := personCommand(t, home, env, "rotate-key", "build").CombinedOutput()
	if _, missing := os.Lstat(key); err != nil || !os.IsNotExist(missing) {
		t.Fatalf("a dry run: %v %s", err, out)
	}
	hasAll(t, "dry run", out, "The key file does not exist yet. Run again with --apply to create it")
	out, err = personCommand(t, home, env, "rotate-key", "build", "--apply").CombinedOutput()
	if err != nil {
		t.Fatalf("create: %v %s", err, out)
	}
	hasAll(t, "create", out, "Created a random key for build. Only you can read its file. To copy it: conduit key --client build --copy", "Conduit has reloaded and accepts it now.")
	raw, err := os.ReadFile(key)
	info, statErr := os.Lstat(key)
	if err != nil || statErr != nil || info.Mode().Perm() != 0600 || !regexp.MustCompile(`^[0-9a-f]{64}\n$`).Match(raw) || bytes.Contains(out, bytes.TrimSpace(raw)) {
		t.Fatalf("not a private random key: %v %v", err, info)
	}
	if out := models(strings.TrimSpace(string(raw))); !strings.Contains(out, "two") {
		t.Errorf("the new key does not work: %s", out)
	}
	if strings.Contains(logs.String(), "fxShortKey") || strings.Contains(logs.String(), strings.TrimSpace(string(raw))) {
		t.Error("a key reached the log")
	}
}

func TestCreatingAKeyBeforeTheFirstStart(t *testing.T) {
	home := t.TempDir()
	key := filepath.Join(home, "build.key")
	nobody := []string{"CONDUIT_CONTROL_URL=http://" + freeAddress(t)}
	config := func(more string) {
		writeFile(t, filepath.Join(home, "config.yaml"), fmt.Sprintf("%sclients:\n  build: {key: \"file:%s\"}\n%s", fixtureUpstream, key, more), 0600)
	}
	refused := func(name string, args ...string) {
		t.Helper()
		out, err := personCommand(t, home, nobody, append([]string{"rotate-key"}, args...)...).CombinedOutput()
		if _, missing := os.Lstat(key); err == nil || !os.IsNotExist(missing) {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
	config("")
	refused("unknown client", "nobody", "--apply")
	config(fmt.Sprintf("  other: {key: \"file:%s/./build.key\"}\n", home))
	refused("shared path", "build", "--apply")
	config("  other: {request_per_day: 1}\n")
	refused("a file Conduit would refuse", "build", "--apply")
	config("")
	if err := os.Symlink(filepath.Join(home, "elsewhere"), key); err != nil {
		t.Fatal(err)
	}
	if out, err := personCommand(t, home, nobody, "rotate-key", "build", "--apply").CombinedOutput(); err == nil {
		t.Errorf("wrote through a link: %s", out)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	out, err := personCommand(t, home, nobody, "rotate-key", "build", "--apply").CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	hasAll(t, "create", out, "Created a random key for build.", "Conduit is not running. To use the key, start it with conduit serve.")
	if info, err := os.Lstat(key); err != nil || info.Mode().Perm() != 0600 || info.Size() != 65 {
		t.Errorf("not a private random key: %v %v", info, err)
	}
}

func TestInitForceKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if out, err := initCommand(t, dir, "--preset", "local", "--force").CombinedOutput(); err != nil || bytes.Contains(out, []byte("Kept")) {
		t.Fatalf("nothing to keep: %v %s", err, out)
	}
	var backups []string
	for _, old := range []string{"clients: mine\n   broken", "a second one"} {
		writeFile(t, path, old, 0644)
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		out, err := initCommand(t, dir, "--preset", "local", "--force").CombinedOutput()
		found := regexp.MustCompile(`Kept the old configuration as (.+/config\.yaml\.\d{4}-\d\d-\d\d-\d{6}(-2)?\.bak)\n`).FindSubmatch(out)
		if err != nil || found == nil {
			t.Fatalf("%v: %s", err, out)
		}
		backup := string(found[1])
		kept, err := os.ReadFile(backup)
		info, statErr := os.Lstat(backup)
		if err != nil || statErr != nil || string(kept) != old || info.Mode().Perm() != 0600 {
			t.Errorf("kept %q with %v: %v", kept, info, err)
		}
		backups = append(backups, backup)
	}
	if backups[0] == backups[1] {
		t.Error("the second backup replaced the first")
	}
	if fresh, err := os.ReadFile(path); err != nil || !bytes.Contains(fresh, []byte("ollama")) {
		t.Errorf("no new configuration: %v", err)
	}
}

func TestASetupWithoutAPoolSaysHowToGetOne(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dashboard":
			io.WriteString(w, `{"csrfToken":"fixture"}`)
		case "/api/accounts/connect":
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"account management is not configured"}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer stub.Close()
	home := t.TempDir()
	setup := strings.Replace(fixtureUpstream, "local:", "ollama:", 1) + "listeners: {control: {addr: \"127.0.0.1:1\"}}\n"
	writeFile(t, filepath.Join(home, "config.yaml"), setup, 0600)
	env := []string{"CONDUIT_CONTROL_URL=" + stub.URL}
	const advice = "To use subscriptions, stop Conduit, run conduit init --preset t3-code --force, then conduit setup. The old config.yaml is kept as a backup."
	out, err := personCommand(t, home, env, "setup", "--no-browser").CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("first account")) {
		t.Errorf("%v %s", err, out)
	}
	hasAll(t, "setup", out, "has no subscription pool, so there is no account to connect. Requests go straight to ollama.", advice, "Open the dashboard on this computer: "+stub.URL)
	out, err = personCommand(t, home, env, "login", "codex", "--no-open").CombinedOutput()
	if err == nil {
		t.Error("signed in without a pool")
	}
	hasAll(t, "login", out, "this Conduit has no subscription pool, so there is no account to sign in to. "+advice)

	// CONDUIT_CONFIG can name a file in another folder. Init has to replace that one.
	elsewhere := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, elsewhere, setup, 0600)
	out, _ = personCommand(t, home, append(env, "CONDUIT_CONFIG="+elsewhere), "setup", "--no-browser").CombinedOutput()
	hasAll(t, "setup elsewhere", out, "conduit init --preset t3-code --force --state-dir "+shellWord(filepath.Dir(elsewhere))+", then")

	// Setup does not start with a file that needs correcting.
	for more, want := range map[string]string{
		"cleints: {}\n": `Line 4: unknown setting "cleints". Did you mean clients?`,
		"  bad":         "line 4 is not valid YAML",
	} {
		writeFile(t, filepath.Join(home, "config.yaml"), setup+more, 0600)
		out, err = personCommand(t, home, []string{"CONDUIT_CONTROL_URL=http://" + freeAddress(t)}, "setup", "--no-browser").CombinedOutput()
		if err == nil || bytes.Contains(out, []byte("Starting Conduit")) || bytes.Contains(out, []byte("conduit init")) {
			t.Errorf("%v %s", err, out)
		}
		hasAll(t, "setup with a mistake", out, want)
	}
}

func TestModelsRepeatsTheGatewaysExplanation(t *testing.T) {
	const reason = "Could not reach the upstream model catalog. Check your model runner and upstream URL."
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{401, `{"error":{"type":"authentication_error","message":"This request has no client key, and Conduit needs one."}}`, "answered HTTP 401: This request has no client key, and Conduit needs one."},
		{403, `{"error":{"type":"policy","message":"Not for this client."}}`, "answered HTTP 403: Not for this client."},
		{502, `{"error":{"type":"model_discovery_error","message":"` + reason + `"}}`, "answered HTTP 502: " + reason},
		{500, `{"error":{"message":"fixture-private"}}`, "answered HTTP 500"},
		{502, `<html>fixture-private</html>`, "answered HTTP 502"},
		{502, `{"error":{"message":"fixture-private \u001b[2J"}}`, "answered HTTP 502"},
		{502, `{"error":{"message":"fixture-private \u202e"}}`, "answered HTTP 502"},
	} {
		stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		}))
		env := []string{"CONDUIT_URL=" + stub.URL, "CONDUIT_CONTROL_URL=" + stub.URL, "CONDUIT_API_KEY=fixture"}
		out, err := personCommand(t, t.TempDir(), env, "models").CombinedOutput()
		if want := "conduit: " + stub.URL + " " + tc.want + "\n"; err == nil || string(out) != want {
			t.Errorf("%v\ngot  %q\nwant %q", err, out, want)
		}
		stub.Close()
	}
}

func TestNamesFromAServerCannotDriveTheTerminal(t *testing.T) {
	const name = `\u001b]0;PWNED\u0007\u001b[2J\u009b31mfake\u202e`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"`+name+`","owned_by":"`+name+`"}]}`)
		case "/api/v1/availability":
			io.WriteString(w, `{"models":[{"id":"asked","provider":"codex","state":"unavailable","alternatives":["`+name+`"]},{"id":"asked-for-mini\u001b"}]}`)
		case "/api/v1/readiness":
			io.WriteString(w, `{"model":"asked","reasonCode":"pool_unavailable","alternatives":["`+name+`"]}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer stub.Close()
	env := []string{"CONDUIT_URL=" + stub.URL, "CONDUIT_CONTROL_URL=" + stub.URL, "CONDUIT_API_KEY=fixture"}
	for args, want := range map[string]string{
		"models": "PWNED[2J31mfake", "explain asked": "PWNED[2J31mfake", "preflight asked": "PWNED[2J31mfake", "explain asked-for-mimi": "Did you mean asked-for-mini?",
	} {
		out, _ := personCommand(t, t.TempDir(), env, strings.Fields(args)...).CombinedOutput()
		if !bytes.Contains(out, []byte(want)) || strings.ContainsAny(string(out), "\x1b\a\u009b\u202e") {
			t.Errorf("%v printed %q", args, out)
		}
	}
}

func TestExplainKnowsAModelThatNeedsNoAccount(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/availability":
			io.WriteString(w, `{"models":[{"id":"both","provider":"codex","state":"available","eligibleCount":1}]}`)
		case "/api/v1/readiness":
			io.WriteString(w, `{"ready":true,"reasonCode":"ready","upstream":"ollama"}`)
		}
	}))
	defer stub.Close()
	env := []string{"CONDUIT_CONTROL_URL=" + stub.URL}
	for _, model := range []string{"llama3.2:latest", "both"} {
		out, err := personCommand(t, t.TempDir(), env, "explain", model).CombinedOutput()
		if want := model + " goes straight to ollama. It needs no account, so there are none to choose from.\n"; err != nil || string(out) != want {
			t.Errorf("%v\ngot  %s\nwant %s", err, out, want)
		}
	}
	out, err := personCommand(t, t.TempDir(), env, "explain", "llama3.2:latest", "--json").Output()
	var reply struct {
		ID, State, ReasonCode string
		Accounts              []any
	}
	if err != nil || json.Unmarshal(out, &reply) != nil || reply.ID != "llama3.2:latest" || reply.State != "available" || reply.ReasonCode != "no-account-needed" || reply.Accounts == nil {
		t.Errorf("%v %s", err, out)
	}
}
