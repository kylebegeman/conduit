package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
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
	ctrl := fs.String("control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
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

	origin := strings.TrimRight(*ctrl, "/")
	// The control API wants its own token on every change; the dashboard payload carries it.
	var dash struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(mustGET(origin+"/api/dashboard"), &dash); err != nil || dash.CSRFToken == "" {
		fatalf("could not read the control token from %s", origin)
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, origin+"/api/v1/overrides", bytes.NewReader(raw))
	if err != nil {
		fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conduit-CSRF", dash.CSRFToken)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		fatalf("request failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if *asJSON {
		fmt.Println(strings.TrimSpace(string(out)))
		if resp.StatusCode >= 300 {
			os.Exit(1)
		}
		return
	}
	var result struct {
		Error     string          `json:"error"`
		Changed   bool            `json:"changed"`
		Summary   string          `json:"summary"`
		Overrides []pool.Override `json:"overrides"`
	}
	_ = json.Unmarshal(out, &result)
	if resp.StatusCode >= 300 {
		fatalf("%s", firstNonEmpty(result.Error, strings.TrimSpace(string(out))))
	}
	switch {
	case result.Summary != "":
		fmt.Println(result.Summary + ".")
	case !result.Changed:
		fmt.Println("Routing is already automatic: no manual rules to remove.")
	}
	printOverrides(result.Overrides)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func printOverrides(rules []pool.Override) {
	if len(rules) == 0 {
		fmt.Println("No manual rules: every provider follows the automatic burn order.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "RULE\tPROVIDER\tACCOUNT\tCREDITS\tENDS")
	for _, o := range rules {
		credits := ""
		if o.AllowCredits {
			credits = "allowed"
		}
		ends := "when turned off"
		if until, err := time.Parse(time.RFC3339, o.Until); err == nil {
			ends = until.Local().Format("Mon Jan 2 15:04")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", o.Kind, o.Provider, o.Account, credits, ends)
	}
	_ = tw.Flush()
	fmt.Println("Go back with: conduit auto")
}
