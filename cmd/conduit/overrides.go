package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// The manual routing commands: pin, unpin, pause, resume and auto. Each is one call to
// the running server's control API, the same one the dashboard uses.

// splitOverrideArgs separates flags from positional arguments, wherever each sits.
func splitOverrideArgs(args []string, valued map[string]bool) (flags, rest []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			rest = append(rest, arg)
			continue
		}
		flags = append(flags, arg)
		name := strings.TrimLeft(arg, "-")
		if valued[name] && !strings.Contains(arg, "=") && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, rest
}

// runOverride handles every manual routing command. `op` is the control API operation.
func runOverride(op string, args []string) {
	fs := flag.NewFlagSet(op, flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Output raw JSON")
	yes := fs.Bool("yes", false, "Do not ask, even if this uses a banked reset at once")
	credits := new(bool)
	lasts := new(time.Duration)
	untilReset := new(bool)
	if op == "pin" {
		credits = fs.Bool("credits", false, "Let the pinned account spend credits on every model")
	}
	if op == "pin" || op == "pause" {
		lasts = fs.Duration("for", 0, "End the rule after this long, for example 2h or 90m (default: until turned off)")
		untilReset = fs.Bool("until-reset", false, "End the rule at the account's weekly reset")
	}
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "for": true})
	_ = fs.Parse(flags)

	body := map[string]any{"op": op}
	switch op {
	case "pin", "pause", "resume":
		if len(rest) != 1 {
			fatalf("usage: conduit %s <account>   (its id, email or name)", op)
		}
		body["account"] = rest[0]
	case "unpin", "clear":
		if len(rest) > 1 {
			fatalf("usage: conduit %s [provider]", map[string]string{"unpin": "unpin", "clear": "auto"}[op])
		}
		if len(rest) == 1 {
			// A provider name, or an account whose provider is meant.
			switch pool.Provider(strings.ToLower(rest[0])) {
			case pool.ProviderClaude, pool.ProviderCodex, pool.ProviderAntigravity, pool.ProviderXAI:
				body["provider"] = strings.ToLower(rest[0])
			default:
				body["account"] = rest[0]
			}
		}
	}
	if *credits {
		body["allowCredits"] = true
	}
	if *untilReset {
		body["untilReset"] = true
	} else if *lasts > 0 {
		body["minutes"] = int((*lasts + time.Minute - 1) / time.Minute)
	}
	if *yes {
		body["named"] = []string{"*"}
	}
	exact := "conduit " + map[bool]string{true: "auto", false: op}[op == "clear"]
	for _, arg := range args {
		exact += " " + shellWord(printable(arg))
	}

	origin := strings.TrimRight(*ctrl, "/")
	// A pin or a pause can leave models with nobody to run them. Only the difference says so.
	limits := (op == "pin" || op == "pause") && !*asJSON
	var before []pool.ModelAvailability
	if limits {
		before = modelsNow(origin)
	}
	// Whoever comes back into line used up can be refilled at once by a banked reset.
	out, status, err := mutateAsking(origin, "/api/v1/overrides", body, *asJSON, "Do it? [y/N] ", exact+" --yes")
	if err != nil {
		fatalf("%v", err)
	}
	if *asJSON {
		fmt.Println(strings.TrimSpace(string(out)))
		if status >= 300 {
			os.Exit(1)
		}
		return
	}
	usage, _ := readUsage(origin)
	titles := titlesOf(usage.Accounts)
	target := ""
	if len(rest) == 1 {
		target = rest[0]
	}
	if status >= 300 {
		// The server names a pinned account by its ID. Say it the way the tables do.
		if a, ok := findAccount(usage.Accounts, target); ok && op == "resume" && a.Manual != nil && a.Manual.Kind == "sidelined" {
			by := firstNonEmpty(titles[a.Manual.By], strings.TrimSuffix(a.Manual.By, ".json"))
			fatalf("%s is set aside while %s is pinned. Bring it back: conduit unpin %s", accountTitle(titles, a), by, a.Provider)
		}
		fatalf("%s", extractAPIError(out))
	}
	var result overrideResult
	_ = json.Unmarshal(out, &result)
	stops := ""
	if a, ok := findAccount(usage.Accounts, target); ok && limits {
		stops = whatStops(a.Provider, usage.ProviderNames.Label(a.Provider), before, modelsNow(origin))
	}
	writeOverrides(os.Stdout, op, target, result, usage, stops)
}

// modelsNow is every model Conduit knows, with whether it can run, or nil when that cannot be read.
func modelsNow(origin string) []pool.ModelAvailability {
	var reply struct {
		Models []pool.ModelAvailability `json:"models"`
	}
	if raw, err := controlGET(origin, "/api/v1/availability"); err != nil || json.Unmarshal(raw, &reply) != nil {
		return nil
	}
	return reply.Models
}

// whatStops says what no account of a provider can run any more, in the dashboard's words
// (routeResult in web/src/notices.ts). It is empty while everything that ran before still does.
func whatStops(p pool.Provider, label string, before, after []pool.ModelAvailability) string {
	if after == nil {
		return ""
	}
	runs := func(models []pool.ModelAvailability) []string {
		var ids []string
		for _, m := range models {
			if m.Provider == p && (m.State == "available" || m.State == "restricted") {
				ids = append(ids, m.ID)
			}
		}
		return ids
	}
	able := runs(after)
	lost := slices.DeleteFunc(runs(before), func(id string) bool { return slices.Contains(able, id) })
	switch {
	case len(lost) == 0:
		return ""
	case len(able) == 0:
		return label + " can take no requests while this lasts."
	case len(lost) > 3:
		return countOf(len(lost), "model") + " cannot run while this lasts."
	}
	return listWords(lost) + " cannot run while this lasts."
}

type overrideResult struct {
	Changed   bool            `json:"changed"`
	Overrides []pool.Override `json:"overrides"`
}

func findAccount(accounts []pool.AccountStatus, query string) (pool.AccountStatus, bool) {
	a, err := pool.PoolSnapshot{Accounts: accounts}.FindAccount(query)
	return a, err == nil
}

// writeOverrides says what the command did, then what is still in force, so an
// answer of "nothing to remove" never hides a rule that remains. stops is what the
// command left with nobody to run it, from whatStops.
func writeOverrides(w io.Writer, op, target string, result overrideResult, usage usageReply, stops string) {
	now, titles := evaluatedAt(usage.EvaluatedAt), titlesOf(usage.Accounts)
	title := func(id string) string {
		if a, ok := findAccount(usage.Accounts, id); ok {
			return accountTitle(titles, a)
		}
		return strings.TrimSuffix(id, ".json")
	}
	// unpin and auto take a provider, an account whose provider is meant, or nothing.
	scope := ""
	if op == "unpin" || op == "clear" {
		if pool.IsValidProvider(strings.ToLower(target)) {
			scope = usage.ProviderNames.Label(pool.Provider(strings.ToLower(target)))
		} else if a, ok := findAccount(usage.Accounts, target); ok {
			scope = usage.ProviderNames.Label(a.Provider)
		}
	}
	switch op {
	case "pin":
		a, ok := findAccount(usage.Accounts, target)
		if !ok {
			fmt.Fprintf(w, "Pinned %s.\n", target)
			break
		}
		fmt.Fprintf(w, "%s now uses only %s.\n", usage.ProviderNames.Label(a.Provider), accountTitle(titles, a))
		for _, p := range poolViews(usage.Accounts, usage.ProviderNames, now) {
			for _, v := range p.accounts {
				if v.Name == a.Name && !v.onPlan && !v.onCredits {
					fmt.Fprintf(w, "It cannot take requests yet: %s.\n", strings.ToLower(v.state))
					stops = "" // nor can anything else at this provider
				}
			}
		}
	case "pause":
		fmt.Fprintf(w, "Paused %s.\n", title(target))
	case "resume":
		fmt.Fprintf(w, "%s is back in the burn order.\n", title(target))
	case "unpin":
		switch {
		case result.Changed && scope != "":
			fmt.Fprintf(w, "Removed the %s pin.\n", scope)
		case result.Changed:
			fmt.Fprintln(w, "Removed every pin.")
		case scope != "":
			fmt.Fprintf(w, "%s has no pin to remove.\n", scope)
		default:
			fmt.Fprintln(w, "No pins to remove.")
		}
	case "clear":
		who := firstNonEmpty(scope, "Every provider")
		if result.Changed {
			fmt.Fprintf(w, "%s is back to automatic.\n", who)
		} else {
			fmt.Fprintf(w, "%s was already automatic.\n", who)
		}
	}
	if stops != "" {
		fmt.Fprintln(w, printable(stops))
	}
	if len(result.Overrides) == 0 {
		return
	}
	fmt.Fprintln(w, "\nIn force now:")
	t := table{note: 1}
	t.head("RULE", "ACCOUNT", "ENDS", "UNDO")
	for _, o := range result.Overrides {
		rule, undo := "Paused", "conduit resume "+shellWord(o.Account)
		var notes []string
		if o.Kind == pool.OverridePin {
			rule, undo = "Pinned", "conduit unpin "+string(o.Provider)
			if o.AllowCredits {
				notes = []string{"Every model may spend its credits."}
			}
		}
		ends := "when you undo it"
		if until, err := time.Parse(time.RFC3339, o.Until); err == nil {
			ends = moment(until, now)
		}
		t.add(notes, cell{text: rule}, cell{text: clip(title(o.Account), 40)}, cell{text: ends}, cell{text: asTyped(undo)})
	}
	t.write(w, false)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
