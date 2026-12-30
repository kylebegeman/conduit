package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
)

// Tests run this program under another name, and suggest commands under its own.
func init() {
	if os.Getenv("CONDUIT_TEST_TYPED") == "" {
		programName = func() string { return "conduit" }
	}
}

func TestTextHelpers(t *testing.T) {
	now := time.Date(2026, 12, 24, 11, 20, 0, 0, time.Local)
	for got, want := range map[string]string{
		inTime(now.Add(44*time.Minute), now):                         "in 44m",
		inTime(now.Add(18*time.Hour), now):                           "in 18h",
		inTime(now.Add(4*24*time.Hour), now):                         "in 4d",
		inTime(now.Add(-time.Hour), now):                             "now",
		ago(now.Add(-3*time.Minute), now):                            "3m ago",
		ago(now.Add(-20*time.Second), now):                           "just now",
		clock(now, now):                                              "11:20 AM",
		clock(time.Date(2026, 12, 25, 5, 21, 0, 0, time.Local), now): "Fri 5:21 AM",
		clock(time.Date(2027, 1, 4, 5, 21, 0, 0, time.Local), now):   "Jan 4, 5:21 AM",
		waitTime(7):           "7s",
		waitTime(61):          "2m",
		waitTime(240):         "4m",
		shortCount(640):       "640",
		shortCount(1180):      "1.2K",
		shortCount(412000):    "412K",
		shortCount(999_600):   "1M",
		shortCount(1420000):   "1.42M",
		shortCount(5000000):   "5M",
		shortCount(20000000):  "20M",
		latencyText(890):      "890 ms",
		latencyText(1840):     "1.8 s",
		countOf(1, "request"): "1 request",
		countOf(0, "request"): "0 requests",
		listWords([]string{"Claude", "Google", "xAI"}):   "Claude, Google and xAI",
		listWords([]string{"Claude"}):                    "Claude",
		sentence("usage reading stale"):                  "Usage reading stale.",
		shellWord("claude-work.json"):                    "claude-work.json",
		shellWord("Codex · Pro #2"):                      "'Codex · Pro #2'",
		shellWord("it's"):                                `'it'\''s'`,
		clip("a rather long account name", 12):           "a rather ...",
		strings.Join(wrap("one two three four", 9), "|"): "one two|three|four",
		retryLine(0, now):                                "",
		retryLine(90, now.Add(30*time.Second)):           " Try again in 2m, at 11:22 AM.",
		cooldownCause("Upstream returned HTTP 429"):      " after a rate limit (HTTP 429)",
		cooldownCause("something newer"):                 "",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	for used, want := range map[float64]int{0: 100, 62: 38, 99.4: 1, 100: 0, 140: 0, -3: 100} {
		if got := percentLeft(used); got != want {
			t.Errorf("percentLeft(%v) = %d, want %d", used, got, want)
		}
	}
}

func TestUnknownCommandSuggestsOneLine(t *testing.T) {
	for word, want := range map[string]string{
		"brun": "conduit burn", "statsu": "conduit status", "dashbord": "conduit dashboard", "STATUS": "conduit status", "acounts": "conduit accounts",
		"reset": "conduit resets", "resest": "conduit resets", "restor": "conduit restore",
	} {
		if got := unknownCommand(word); !strings.Contains(got, "Did you mean "+want+"?") || strings.Contains(got, "\n") {
			t.Errorf("%s: %s", word, got)
		}
	}
	for _, word := range []string{"zz", "frobnicate", ""} {
		if got := unknownCommand(word); strings.Contains(got, "Did you mean") || !strings.Contains(got, "conduit help") {
			t.Errorf("%s: %s", word, got)
		}
	}
}

func TestHelpListsEveryCommandWithSetupFirst(t *testing.T) {
	var out strings.Builder
	printUsage(&out)
	text := out.String()
	last := -1
	for _, group := range []string{"\nSet up\n", "\nEvery day\n", "\nRouting\n", "\nClients and keys\n", "\nMaintenance\n"} {
		at := strings.Index(text, group)
		if at <= last {
			t.Errorf("%q is missing or out of order", group)
		}
		last = at
	}
	for _, name := range commandNames {
		if !strings.Contains(text, name) {
			t.Errorf("help does not mention %s", name)
		}
	}
	assertWidth(t, "help", text)
}

func TestTableAlignsWithColourAndNotes(t *testing.T) {
	tb := table{right: map[int]bool{2: true}, note: 1}
	tb.head("", "ACCOUNT", "LEFT")
	tb.add([]string{"A reason."}, cell{text: "1"}, cell{text: "Pro · é", tone: good}, cell{text: "7%"})
	tb.add(nil, cell{text: "-"}, cell{}, cell{text: "100%"})
	var plainOut, colourOut strings.Builder
	tb.write(&plainOut, false)
	tb.write(&colourOut, true)
	want := "   ACCOUNT  LEFT\n1  Pro · é    7%\n   A reason.\n-           100%\n"
	if plainOut.String() != want {
		t.Errorf("plain table:\n%q\n%q", plainOut.String(), want)
	}
	if strings.NewReplacer("\x1b[32m", "", "\x1b[0m", "").Replace(colourOut.String()) != want || !strings.Contains(colourOut.String(), "\x1b[32m") {
		t.Errorf("colour moved a column: %q", colourOut.String())
	}
}

func TestColourNeedsATerminal(t *testing.T) {
	f, err := os.Create(t.TempDir() + "/out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	t.Setenv("TERM", "xterm")
	if useColour(f) {
		t.Error("coloured a file")
	}
	// The null device is a character device, which stands in for a terminal.
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	for _, env := range [][2]string{{"TERM", "dumb"}, {"NO_COLOR", ""}, {"NO_COLOR", "1"}} {
		t.Run(env[0]+env[1], func(t *testing.T) {
			t.Setenv(env[0], env[1])
			if useColour(null) {
				t.Error("ignored the opt-out")
			}
		})
	}
}

func assertWidth(t *testing.T, name, text string) {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if n := utf8.RuneCountInString(line); n > lineWidth {
			t.Errorf("%s: %d columns: %s", name, n, line)
		}
	}
}

// Doctor once checked the standard ports whatever the environment said, and so could report
// on a different Conduit from the one every other command talks to.
func TestDoctorFollowsTheSameAddressesAsEveryCommand(t *testing.T) {
	t.Setenv("CONDUIT_URL", "")
	t.Setenv("CONDUIT_CONTROL_URL", "")
	fc := &config.FileConfig{}
	fc.Listeners.Local.Addr = "0.0.0.0:9001"
	fc.Listeners.Control.Addr = "127.0.0.1:9002"
	if gateway, control := doctorTargets(fc, false); gateway != "http://127.0.0.1:9001" || control != "http://127.0.0.1:9002" {
		t.Fatalf("from the file: %s, %s", gateway, control)
	}
	t.Setenv("CONDUIT_URL", "http://127.0.0.1:9101/")
	t.Setenv("CONDUIT_CONTROL_URL", "https://127.0.0.1:9102")
	for _, file := range []*config.FileConfig{nil, fc} {
		if gateway, control := doctorTargets(file, false); gateway != "http://127.0.0.1:9101" || control != "https://127.0.0.1:9102" {
			t.Fatalf("from the environment: %s, %s", gateway, control)
		}
	}
	// conduit doctor --config names the Conduit to check.
	if gateway, control := doctorTargets(fc, true); gateway != "http://127.0.0.1:9001" || control != "http://127.0.0.1:9002" {
		t.Fatalf("from a named file: %s, %s", gateway, control)
	}
}

func TestArchivingGivesACommandThatWorks(t *testing.T) {
	if got, want := membershipSaid("archive", "Work 100%"), "Archived Work 100%. Its sign-in is kept. Bring it back: conduit accounts restore 'Work 100%'"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestRunCommandIsAPathUnlessTheShellFindsThisProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got := runCommand(); got != self {
		t.Fatalf("not on PATH: %q", got)
	}
	// Another program of the same name is not this one.
	other := filepath.Join(dir, "conduit")
	if runtime.GOOS == "windows" {
		other += ".exe"
	}
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := runCommand(); got != self {
		t.Fatalf("someone else's conduit: %q", got)
	}
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, other); err != nil {
		t.Skip("no symbolic links here")
	}
	if got := runCommand(); got != "conduit" {
		t.Fatalf("on PATH: %q", got)
	}
}

func TestSuggestedCommandsRunAsThisPersonStartsConduit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "unpacked here", "conduit")
	for _, file := range []string{path, filepath.Join(dir, "conduit")} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(filepath.Dir(path))
	t.Setenv("PATH", t.TempDir())
	for _, tc := range []struct{ name, command, typed, want string }{
		{"on PATH", "conduit", "conduit", "conduit"},
		{"in this folder", path, "./conduit", "./conduit"},
		{"in another folder", path, "../unpacked here/conduit", "'../unpacked here/conduit'"},
		{"a name that leads nowhere", path, "conduit", "'" + path + "'"},
		{"a path to another program", path, "../conduit", "'" + path + "'"},
	} {
		if got := typedProgram(tc.command, tc.typed); got != tc.want && os.PathSeparator == '/' {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestOnlySuggestedCommandsChange(t *testing.T) {
	before := programName
	defer func() { programName = before }()
	typed := "'/Users/me/New $1 folder/conduit'"
	programName = func() string { return typed }
	for text, want := range map[string]string{
		"Start it with conduit serve, or run conduit doctor":           "Start it with " + typed + " serve, or run " + typed + " doctor",
		"Did you mean conduit burn?":                                   "Did you mean " + typed + " burn?",
		"connect one (conduit dashboard), or run conduit login claude": "connect one (" + typed + " dashboard), or run " + typed + " login claude",
		"Run `conduit init` first.":                                    "Run `" + typed + " init` first.",
		"conduit key --client personal":                                typed + " key --client personal",
		"Use one: conduit resets use <account>":                        "Use one: " + typed + " resets use <account>",
	} {
		if got := asTyped(text); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	for _, text := range []string{
		"usage: conduit explain <model> [--json]",
		"usage: conduit key <account> or conduit key --client NAME",
		"Conduit is not answering",
		"conduit 0.4.0",
		"the conduit gateway",
		"/opt/conduit run/config.yaml and ~/conduit serve.log",
		"conduit status/today",
		`no account offers a model called "conduit run"`,
		"Paused 'conduit run'.",
	} {
		if got := asTyped(text); got != text {
			t.Errorf("changed %q to %q", text, got)
		}
	}
	// Notes and undo commands are laid out in a table, and must run too.
	programName = func() string { return "./conduit" }
	var out strings.Builder
	tb := table{note: 1}
	tb.add([]string{"Sign in again: conduit login claude"}, cell{text: "-"}, cell{text: "conduit run"})
	tb.write(&out, false)
	if want := "-  conduit run\n   Sign in again: ./conduit login claude\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
	out.Reset()
	writeFirstSteps(&out, "t3-code", "/config.yaml", "/config.yaml")
	if strings.Count(out.String(), "./conduit ") != strings.Count(out.String(), "conduit ") {
		t.Errorf("first steps mix both forms:\n%s", out.String())
	}
}

func TestStartingSaysWhereToGo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("CONDUIT_CONFIG", path)
	start := func(fc *config.FileConfig) string {
		var out strings.Builder
		writeStarting(&out, fc)
		return out.String()
	}
	fc := &config.FileConfig{ConfigPath: path}
	fc.Listeners.Local.Addr = "0.0.0.0:9001"
	fc.Listeners.Control.Addr = "127.0.0.1:9002"
	contains(t, "with a config", start(fc), "Starting Conduit. It runs for as long as this window is open.",
		"Dashboard: http://127.0.0.1:9002", "Address for tools: http://127.0.0.1:9001/v1")
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		contains(t, "at login", start(fc), "press Ctrl+C later and run conduit service install.")
		fc.ConfigPath = filepath.Join(filepath.Dir(path), "other.yaml")
		contains(t, "at login with another file", start(fc), "run conduit service install --config "+shellWord(fc.ConfigPath)+".")
	}
	off := false
	fc.Listeners.Control.Dashboard = &off
	if text := start(fc); strings.Contains(text, "Dashboard:") {
		t.Errorf("named a dashboard that is off:\n%s", text)
	}

	simple := config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:9001", UpstreamURL: "http://127.0.0.1:11434/v1"})
	contains(t, "without a config", start(simple), "Address for tools: http://127.0.0.1:9001/v1 Requests go to Ollama at http://127.0.0.1:11434.",
		"Subscriptions and a dashboard start with conduit setup.")
	if text := start(simple); strings.Contains(text, "Dashboard:") || strings.Contains(text, "service install") {
		t.Errorf("promised what this mode does not have:\n%s", text)
	}
	simple = config.FromSimpleConfig(config.Config{ListenAddr: "127.0.0.1:9001", UpstreamURL: "https://me:private@example.org/private/v1"})
	if text := start(simple); !strings.Contains(text, "the server at https://example.org.") || strings.Contains(text, "private") {
		t.Errorf("wrong or private server address:\n%s", text)
	}
}

// The dashboard says the same (Failed in web/src/panel/ConnectPanel.tsx).
func TestEveryFailedSignInSaysWhatToDoNext(t *testing.T) {
	seen := map[string]bool{}
	for reason, want := range map[string]string{
		"timed-out":     "the sign-in took too long, so it was given up.",
		"other-account": "Codex returned a different account than the one that was asked for.",
		"not-eligible":  "this account has no Codex plan that can be used here.",
		"exchange":      "Codex did not complete the sign-in.",
		"not-saved":     "Conduit could not save the sign-in. Check that its folder can be written to, and that the disk is not full.",
		"denied":        "the sign-in was declined on Codex's page.",
		"lost":          "Conduit lost track of this sign-in, most likely because it was restarted.",
		"":              "the sign-in did not finish.",
		"newer":         "the sign-in did not finish.",
	} {
		got := loginFailure("codex", reason)
		if !strings.HasPrefix(got, want+" ") || !strings.HasSuffix(got, ": conduit login codex") {
			t.Errorf("%q: %s", reason, got)
		}
		seen[got] = true
	}
	if len(seen) != 8 {
		t.Errorf("%d different sentences", len(seen))
	}
	if got := loginFailure("antigravity", "denied"); !strings.Contains(got, "Google's page") || !strings.HasSuffix(got, "conduit login antigravity") {
		t.Error(got)
	}
}

func TestSigningInToAKnownAccountSaysSo(t *testing.T) {
	usage := usageReply{Accounts: []pool.AccountStatus{{Name: "codex-a b.json", DisplayName: "Work"}, {Name: "plain.json"}}}
	const second = "To add a second Codex account, sign out on Codex's page first, or use --no-open and open the link in a private window.\n"
	for _, tc := range []struct {
		name, wanted string
		res          loginResult
		want         string
	}{
		{"new", "Work", loginResult{Account: "new.json"}, "Connected codex account: new.json\n"},
		{"known", "", loginResult{Account: "codex-a b.json", Known: true}, "This Codex account was already here, as Work. It is signed in again.\n" + second},
		{"same name", "Work", loginResult{Account: "codex-a b.json", Known: true}, "This Codex account was already here, as Work. It is signed in again.\n" + second},
		{"another name", "My second", loginResult{Account: "codex-a b.json", Known: true}, "This Codex account was already here, as Work. It is signed in again.\n" +
			"It keeps that name. To change it: conduit accounts rename 'codex-a b.json' 'My second'\n" + second},
		{"no name", "", loginResult{Account: "plain.json", Known: true}, "This Codex account was already here, as plain. It is signed in again.\n" + second},
		{"archived", "", loginResult{Account: "codex-a b.json", Known: true, Restored: true}, "This Codex account was already here, as Work. It is signed in again, and no longer archived.\n" + second},
		{"not read back", "Other", loginResult{Account: "gone.json", Known: true}, "This Codex account was already here, as gone. It is signed in again.\n" + second},
	} {
		var out strings.Builder
		writeSignedIn(&out, "codex", tc.wanted, tc.res, usage)
		if out.String() != tc.want {
			t.Errorf("%s:\ngot  %s\nwant %s", tc.name, out.String(), tc.want)
		}
	}
}
