package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/config"
)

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
