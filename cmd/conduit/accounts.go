package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/kylebegeman/conduit/internal/pool"
)

// Keep the ID visible for use in login commands, routing rules and scripts.
func providerText(names pool.ProviderNames, p pool.Provider) string {
	if name := names[p]; name != "" {
		return fmt.Sprintf("%s (%s)", name, p)
	}
	return string(p)
}

func accountMutation(origin, path string, body map[string]string, asJSON bool, success string) {
	out, status, err := doControlMutation(http.MethodPost, origin, path, body)
	if err != nil {
		fatalf("request failed: %v", err)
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
	fmt.Println(success)
}

func runProviders(args []string) {
	const usage = "usage: conduit providers [list|rename <provider> <name>|reset <provider>] [--control URL] [--json]"
	fs := flag.NewFlagSet("providers", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintln(fs.Output(), usage); fs.PrintDefaults() }
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true})
	_ = fs.Parse(flags)
	origin := strings.TrimRight(*ctrl, "/")
	if len(rest) == 0 || len(rest) == 1 && rest[0] == "list" {
		raw := mustGET(origin + "/api/providers")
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
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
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
		success := fmt.Sprintf("Cleared friendly name for %s.", rest[1])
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
		success := map[string]string{
			"archive": "Archived account %s. Recover it with conduit accounts restore <account>.",
			"restore": "Restored account %s. Routing follows the pool's current rules.",
			"remove":  "Removed account %s.",
		}[sub]
		accountMutation(origin, "/api/accounts/connect", map[string]string{"action": sub, "account": rest[1]}, *asJSON, fmt.Sprintf(success, rest[1]))
	default:
		fatalf("%s", usage)
	}
}

func listAccounts(origin string, archived, asJSON bool) {
	path := "/api/v1/usage"
	if archived {
		path = "/api/accounts/archived"
	}
	raw := mustGET(origin + path)
	if asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
		return
	}
	var resp struct {
		ProviderNames pool.ProviderNames
		Accounts      []struct {
			pool.AccountStatus
			ArchivedAt string
		}
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		fatalf("decode accounts: %v", err)
	}
	if len(resp.Accounts) == 0 {
		if archived {
			fmt.Println("No archived accounts.")
		} else {
			fmt.Println("No accounts in the pool. See archived accounts with conduit accounts list --archived.")
		}
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprint(tw, "PROVIDER\tID\tNAME\tEMAIL\t")
	if archived {
		fmt.Fprintln(tw, "ARCHIVED AT")
	} else {
		fmt.Fprintln(tw, "STATE\tPRIO\tROUTING")
	}
	for _, a := range resp.Accounts {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t", providerText(resp.ProviderNames, a.Provider), a.ID,
			firstNonEmpty(a.DisplayName, strings.TrimSuffix(a.Name, ".json"), a.ID), firstNonEmpty(a.Email, "Unknown"))
		if archived {
			fmt.Fprintln(tw, a.ArchivedAt)
		} else {
			routing := "automatic"
			if a.Manual != nil {
				routing = a.Manual.Kind
			}
			fmt.Fprintf(tw, "%s\tP%d\t%s\n", a.State, a.Priority, routing)
		}
	}
	_ = tw.Flush()
}
