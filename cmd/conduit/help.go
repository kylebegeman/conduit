package main

import (
	"fmt"
	"io"
)

type helpEntry struct{ usage, does string }

// helpGroups follows the order a person meets the commands in: set up once,
// look every day, change routing sometimes, maintain rarely.
var helpGroups = []struct {
	title   string
	entries []helpEntry
}{
	{"Set up", []helpEntry{
		{"setup", "Configure, start and open the dashboard in one go"},
		{"init [--preset t3-code|local]", "Create config.yaml"},
		{"serve", "Start Conduit"},
		{"dashboard", "Open the dashboard, where you can connect accounts"},
		{"login claude|codex|antigravity|xai", "Connect an account without the dashboard"},
		{"run claude|codex [args]", "Start Claude Code or Codex through Conduit"},
		{"t3-code [--copy]", "Print the launch arguments for T3 Code"},
		{"service install|uninstall", "Turn start at login on or off"},
		{"serve --demo", "Try the dashboard with made-up accounts"},
	}},
	{"Every day", []helpEntry{
		{"status", "What is left, who is first in line, what needs you"},
		{"burn [--used]", "Every account in the order Conduit uses them"},
		{"traffic [--client c] [--status s]", "Recent requests, and which account answered"},
		{"models", "The models your tools can ask for"},
		{"explain <model>", "Which accounts can run a model, and why not"},
		{"preflight <model> [--client c]", "Check that a request would go through"},
		{"watch [add|remove <model>]", "Get told when a model can run again"},
	}},
	{"Routing", []helpEntry{
		{"pin <account> [--for 2h]", "Use only this account at its provider"},
		{"unpin [provider]", "Remove a pin"},
		{"pause <account> [--for 2h]", "Take one account out"},
		{"resume <account>", "Bring a paused account back"},
		{"auto [provider]", "Remove every pin and pause"},
		{"resets [use <account>]", "List banked resets, or use one now"},
		{"resets auto on|off [--before 1h]", "Let Conduit use them before they expire"},
		{"accounts [list|rename|archive|...]", "List, rename, archive, restore or remove accounts"},
		{"providers [list|rename|reset]", "Change how providers are named"},
	}},
	{"Clients and keys", []helpEntry{
		{"clients [show|preview|apply <file>]", "What each client may use, and what it used today"},
		{"key --client NAME [--copy]", "Print or copy a client's key"},
		{"rotate-key <client> [--apply]", "Replace a client's key, or create a missing one"},
		{"reload", "Apply changes to clients, limits and routes"},
	}},
	{"Maintenance", []helpEntry{
		{"doctor", "Check the setup and say what to fix"},
		{"service status|stop|restart|logs", "Look after a Conduit that starts at login"},
		{"snapshot --output <file>", "Save a private copy of the account readings"},
		{"replay <snapshot> [--settings <file>]", "Try routing settings on a snapshot, offline"},
		{"upgrade|rollback", "Replace the program, or go back"},
		{"migrate --source DIR", "Bring in a Switchboard setup"},
		{"version", "Print the version"},
	}},
}

// commandNames are the words main dispatches on, for suggesting the closest one.
var commandNames = []string{
	"setup", "serve", "init", "doctor", "status", "burn", "explain", "preflight", "pin", "unpin", "pause", "resume", "auto", "resets",
	"clients", "traffic", "watch", "accounts", "providers", "archive", "restore", "login", "migrate", "upgrade", "rollback",
	"reload", "rotate-key", "key", "t3-code", "snapshot", "replay", "models", "dashboard", "run", "service", "version", "help",
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Conduit puts your AI subscriptions behind one local address and picks the account for each request.")
	for _, group := range helpGroups {
		fmt.Fprintf(w, "\n%s\n", group.title)
		for _, e := range group.entries {
			fmt.Fprintf(w, "  conduit %-38s %s\n", e.usage, e.does)
		}
	}
	fmt.Fprint(w, `
Add --help to a command for its options, and --json to most of them for scripts.
With --json, errors are JSON too.
Without a command, Conduit starts: from config.yaml, or in front of Ollama when there is none.
New here? conduit setup.
`)
	if name := programName(); name != "conduit" {
		fmt.Fprintf(w, "\nYour shell does not find it by the name conduit. Type %s instead, as in %s setup.\n", name, name)
	}
}

func unknownCommand(word string) string {
	if match := closest(word, commandNames); match != "" {
		return fmt.Sprintf("unknown command %q. Did you mean conduit %s?", word, match)
	}
	return fmt.Sprintf("unknown command %q. See them all with conduit help", word)
}
