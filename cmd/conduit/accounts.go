package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

func accountMutation(origin, path string, body map[string]string, asJSON bool, success string) {
	out, status, err := doControlMutation(http.MethodPost, origin, path, body)
	if err != nil {
		fatalf("%v", err)
	}
	if asJSON {
		fmt.Println(strings.TrimSpace(string(out)))
		if status >= 300 {
			os.Exit(1)
		}
		return
	}
	if status >= 300 {
		fatalf("%s", extractAPIError(out))
	}
	fmt.Println(asTyped(success))
}

func runProviders(args []string) {
	const usage = "usage: conduit providers [list|rename <provider> <name>|reset <provider>] [--control URL] [--json]"
	fs := flag.NewFlagSet("providers", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintln(fs.Output(), usage); fs.PrintDefaults() }
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true})
	_ = fs.Parse(flags)
	origin := strings.TrimRight(*ctrl, "/")
	if len(rest) == 0 || len(rest) == 1 && rest[0] == "list" {
		raw := mustGET(origin, "/api/providers")
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(raw)))
			return
		}
		var resp struct {
			Providers []struct{ ID, Name string }
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			fatalf("decode providers: %v", err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME")
		for _, p := range resp.Providers {
			fmt.Fprintf(tw, "%s\t%s\n", p.ID, p.Name)
		}
		_ = tw.Flush()
		return
	}
	if !(len(rest) >= 3 && rest[0] == "rename" || len(rest) == 2 && rest[0] == "reset") {
		fatalf("%s", usage)
	}
	id := strings.ToLower(rest[1])
	name := strings.Join(rest[2:], " ")
	success := fmt.Sprintf("Reset the display name for %s.", id)
	if strings.TrimSpace(name) != "" {
		success = fmt.Sprintf("Renamed provider %s to %q.", id, strings.TrimSpace(name))
	}
	accountMutation(origin, "/api/providers/name", map[string]string{"provider": id, "displayName": name}, *asJSON, success)
}

func runAccounts(args []string) {
	const usage = "usage: conduit accounts [list [--archived]|rename <account> <name>|archive <account>|restore <account>|remove <account>] [--control URL] [--json]"
	fs := flag.NewFlagSet("accounts", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintln(fs.Output(), usage); fs.PrintDefaults() }
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Output raw JSON")
	archived := fs.Bool("archived", false, "List archived accounts instead of the active pool")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true})
	_ = fs.Parse(flags)
	origin := strings.TrimRight(*ctrl, "/")
	sub := "list"
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}
	if *archived && sub != "list" {
		fatalf("%s", usage)
	}
	switch sub {
	case "list", "archived":
		if len(rest) > 1 {
			fatalf("%s", usage)
		}
		listAccounts(origin, *archived || sub == "archived", *asJSON)
	case "rename":
		if len(rest) < 3 {
			fatalf("%s", usage)
		}
		name := strings.Join(rest[2:], " ")
		success := fmt.Sprintf("Cleared the name of %s.", rest[1])
		if strings.TrimSpace(name) != "" {
			success = fmt.Sprintf("Renamed %s to %q.", rest[1], strings.TrimSpace(name))
		}
		accountMutation(origin, "/api/accounts/name", map[string]string{"account": rest[1], "displayName": name}, *asJSON, success)
	case "archive", "restore", "remove", "rm":
		if len(rest) != 2 {
			fatalf("%s", usage)
		}
		if sub == "rm" {
			sub = "remove"
		}
		accountMutation(origin, "/api/accounts/connect", map[string]string{"action": sub, "account": rest[1]}, *asJSON, membershipSaid(sub, rest[1]))
	default:
		fatalf("%s", usage)
	}
}

// membershipSaid confirms a change, and gives the command that takes an archive back.
func membershipSaid(action, name string) string {
	switch action {
	case "archive":
		return "Archived " + name + ". Its sign-in is kept. Bring it back: conduit accounts restore " + shellWord(name)
	case "restore":
		return "Restored " + name + ". See its place: conduit burn"
	}
	return "Removed " + name + " and its saved sign-in."
}

func listAccounts(origin string, archived, asJSON bool) {
	path := "/api/v1/usage"
	if archived {
		path = "/api/accounts/archived"
	}
	raw := mustGET(origin, path)
	if asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
		return
	}
	var resp struct {
		EvaluatedAt   string
		ProviderNames pool.ProviderNames
		Accounts      []struct {
			pool.AccountStatus
			ArchivedAt string
		}
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		fatalf("could not read the reply from %s", bareOrigin(origin))
	}
	now := evaluatedAt(resp.EvaluatedAt)
	if len(resp.Accounts) == 0 {
		if archived {
			fmt.Println("No archived accounts.")
		} else {
			fmt.Println(asTyped("No accounts. Connect one with conduit dashboard, or see archived ones with conduit accounts list --archived."))
		}
		return
	}
	accounts := make([]pool.AccountStatus, len(resp.Accounts))
	archivedAt := map[string]string{}
	for i, a := range resp.Accounts {
		accounts[i] = a.AccountStatus
		if at, err := time.Parse(time.RFC3339, a.ArchivedAt); err == nil {
			archivedAt[a.Name] = clock(at, now)
		}
	}
	if !archived {
		usage, err := readAccounts(origin, raw)
		if err != nil {
			fatalf("%v", err)
		}
		accounts, resp.ProviderNames = usage.Accounts, usage.ProviderNames
	}
	t := table{note: 1, inset: 2}
	if archived {
		t.head("ACCOUNT", "ID", "EMAIL", "ARCHIVED")
	} else {
		t.right = map[int]bool{0: true}
		t.head("", "ACCOUNT", "STATE", "ID", "EMAIL")
	}
	for _, p := range poolViews(accounts, resp.ProviderNames, now) {
		t.group(providerHeading(resp.ProviderNames, p.id))
		for _, v := range p.accounts {
			email := firstNonEmpty(v.Email, "Unknown")
			if archived {
				t.add(nil, cell{text: clip(v.short, 32)}, cell{text: v.ID}, cell{text: email}, cell{text: firstNonEmpty(archivedAt[v.Name], "Unknown")})
			} else {
				t.add(nil, cell{text: placeText(v.place)}, cell{text: clip(v.short, 32)}, cell{text: v.state, tone: v.tone}, cell{text: v.ID}, cell{text: email})
			}
		}
	}
	t.write(os.Stdout, useColour(os.Stdout))
	if archived {
		fmt.Println(asTyped("Bring one back: conduit accounts restore <id>"))
	}
}
