package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/retryafter"
	"github.com/kylebegeman/conduit/internal/secrets"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// flag prints defaults on --help and parse failures. Only show bare origins.
func endpointFlag(fs *flag.FlagSet, name, value, usage string) *string {
	if _, ok := config.ParseHTTPOrigin(value); ok {
		return fs.String(name, value, usage)
	}
	target := fs.String(name, "", usage)
	*target = value
	return target
}

func defaultControlURL() string {
	if env := strings.TrimSpace(os.Getenv("CONDUIT_CONTROL_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	if fc, err := config.LoadFile(config.DefaultConfigPath()); err == nil && fc.Listeners.Control.Addr != "" {
		ctrl := fc.Listeners.Control
		scheme := "http"
		if ctrl.TLS != nil {
			scheme = "https"
		}
		return scheme + "://" + dialAddress(ctrl.Addr)
	}
	return "http://127.0.0.1:8318"
}

func defaultGatewayURL() string {
	if env := strings.TrimSpace(os.Getenv("CONDUIT_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	if fc, err := config.LoadFile(config.DefaultConfigPath()); err == nil {
		return "http://" + dialAddress(fc.Listeners.Local.Addr)
	}
	return "http://127.0.0.1:8317"
}

// A browser or routed CLI receives this URL in process arguments. Preserve
// paths and dashboard links, but never pass credentials or an OS file target.
func launchURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return nil, errors.New("invalid launch URL")
	}
	if _, ok := config.ParseHTTPOrigin(u.Scheme + "://" + u.Host); !ok {
		return nil, errors.New("invalid launch origin")
	}
	return u, nil
}

// Wildcard bind addresses are not destinations for CLI requests.
func dialAddress(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		return net.JoinHostPort("127.0.0.1", port)
	case "::":
		return net.JoinHostPort("::1", port)
	}
	return addr
}

// Never replay a gateway token, CSRF header or policy body to a redirect.
func cliHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func fetchControlCSRF(origin string) (string, error) {
	raw, status, err := httpGET(origin+"/api/dashboard", 10*time.Second)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("dashboard request failed: %s", extractAPIError(raw))
	}
	var dash struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(raw, &dash); err != nil || dash.CSRFToken == "" {
		return "", errors.New("could not read the dashboard CSRF token")
	}
	return dash.CSRFToken, nil
}

func httpGET(targetURL string, timeout time.Duration) ([]byte, int, error) {
	req, err := http.NewRequest(http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, 0, errors.New("invalid control URL")
	}
	return doCLIRequest(req, timeout)
}

// Never print a transport error containing the full URL, or relay an
// arbitrary proxy error page to the terminal (including in JSON mode).
func doCLIRequest(req *http.Request, timeout time.Duration) ([]byte, int, error) {
	resp, err := cliHTTPClient(timeout).Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, 0, errors.New("request timed out")
		}
		return nil, 0, errors.New("request failed. Check the configured address, service and TLS settings")
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		message := fmt.Sprintf("HTTP %d", status)
		// Only control mutations return human-readable validation errors.
		if req.Method != http.MethodGet && status >= 400 && status < 500 {
			var detail struct {
				Error string `json:"error"`
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
			if err == nil && len(raw) <= 4096 && json.Unmarshal(raw, &detail) == nil &&
				strings.TrimSpace(detail.Error) != "" && strings.IndexFunc(detail.Error, unicode.IsControl) < 0 {
				message = detail.Error
			}
		}
		if status == 429 || status >= 500 {
			if delay, ok := retryafter.Header(resp.Header, time.Now(), retryafter.MaxInferenceDelay); ok {
				seconds := (max(delay, time.Second) + time.Second - 1) / time.Second
				message = fmt.Sprintf("%s. Retry after %ds.", strings.TrimSuffix(message, "."), seconds)
			}
		}
		raw, _ := json.Marshal(map[string]string{"error": message})
		return raw, status, nil
	}

	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, status, errors.New("could not read the server response")
	}
	if len(raw) > limit {
		return nil, status, errors.New("server response exceeds 4 MiB")
	}
	return raw, status, nil
}

func doControlMutation(method, origin, path string, payload any) ([]byte, int, error) {
	csrf, err := fetchControlCSRF(origin)
	if err != nil {
		return nil, 0, err
	}
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, origin+path, body)
	if err != nil {
		return nil, 0, errors.New("invalid control URL")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Conduit-CSRF", csrf)
	return doCLIRequest(req, 15*time.Second)
}

func extractAPIError(raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &e); err == nil && strings.TrimSpace(e.Error) != "" {
		return e.Error
	}
	return "unexpected server response"
}

// --- conduit clients ---

type clientPolicyDiff struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

func diffClientPolicies(current, candidate policy.MutablePoliciesFile) []clientPolicyDiff {
	var diffs []clientPolicyDiff
	if current.MaxConcurrent != candidate.MaxConcurrent {
		diffs = append(diffs, clientPolicyDiff{Field: "maxConcurrent", Before: current.MaxConcurrent, After: candidate.MaxConcurrent})
	}
	if current.InteractiveReserved != candidate.InteractiveReserved {
		diffs = append(diffs, clientPolicyDiff{Field: "interactiveReserved", Before: current.InteractiveReserved, After: candidate.InteractiveReserved})
	}
	names := make([]string, 0, len(candidate.Clients))
	for name := range candidate.Clients {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		after := candidate.Clients[name]
		before, ok := current.Clients[name]
		if !ok {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name, Before: nil, After: after})
			continue
		}
		if !reflect.DeepEqual(before.AllowedModels, after.AllowedModels) {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".allowedModels", Before: before.AllowedModels, After: after.AllowedModels})
		}
		if after.Credits != "" && before.Credits != after.Credits {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".credits", Before: before.Credits, After: after.Credits})
		}
		if before.MaxConcurrent != after.MaxConcurrent {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".maxConcurrent", Before: before.MaxConcurrent, After: after.MaxConcurrent})
		}
		if before.RequestsPerDay != after.RequestsPerDay {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".requestsPerDay", Before: before.RequestsPerDay, After: after.RequestsPerDay})
		}
		if before.TokensPerDay != after.TokensPerDay {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".tokensPerDay", Before: before.TokensPerDay, After: after.TokensPerDay})
		}
		if before.MaxOutputTokens != after.MaxOutputTokens {
			diffs = append(diffs, clientPolicyDiff{Field: "clients." + name + ".maxOutputTokens", Before: before.MaxOutputTokens, After: after.MaxOutputTokens})
		}
	}
	return diffs
}

func runClients(args []string) {
	fs := flag.NewFlagSet("clients", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	revision := fs.String("revision", "", "Expected policy revision hash for optimistic locking on apply")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "revision": true})
	_ = fs.Parse(flags)

	origin := strings.TrimRight(*ctrl, "/")
	sub := "show"
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}

	switch sub {
	case "show", "list":
		raw := mustGET(origin + "/api/clients")
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(raw)))
			return
		}
		var resp struct {
			Clients  []policy.ClientSummary     `json:"clients"`
			Policies policy.MutablePoliciesFile `json:"policies"`
			Revision string                     `json:"revision"`
			Ledger   policy.LedgerSnapshot      `json:"ledger"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			fatalf("decode clients: %v", err)
		}
		fmt.Printf("Revision: %s  (maxConcurrent=%d, interactiveReserved=%d, day=%s)\n",
			resp.Revision, resp.Policies.MaxConcurrent, resp.Policies.InteractiveReserved, resp.Ledger.Day)
		if len(resp.Clients) == 0 {
			fmt.Println("No named clients configured.")
			return
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "CLIENT\tINTERACTIVE\tCREDITS\tCONC\tREQ/DAY\tTOK/DAY\tMODELS")
		for _, c := range resp.Clients {
			ctr := resp.Ledger.Clients[c.Name]
			reqCol := fmt.Sprintf("%d", ctr.Requests)
			if c.RequestsPerDay > 0 {
				reqCol = fmt.Sprintf("%d/%d", ctr.Requests, c.RequestsPerDay)
			}
			tokCol := fmt.Sprintf("%d", ctr.Tokens)
			if c.TokensPerDay > 0 {
				tokCol = fmt.Sprintf("%d/%d", ctr.Tokens, c.TokensPerDay)
			}
			concCol := fmt.Sprintf("%d", ctr.Active)
			if c.MaxConcurrent > 0 {
				concCol = fmt.Sprintf("%d/%d", ctr.Active, c.MaxConcurrent)
			}
			modelsCol := "all"
			if c.AllowedModels != nil {
				if len(*c.AllowedModels) == 0 {
					modelsCol = "none (disabled)"
				} else {
					modelsCol = strings.Join(*c.AllowedModels, ",")
				}
			}
			_, _ = fmt.Fprintf(tw, "%s\t%v\t%s\t%s\t%s\t%s\t%s\n",
				c.Name, c.Interactive, c.Credits, concCol, reqCol, tokCol, modelsCol)
		}
		_ = tw.Flush()

	case "preview", "apply":
		if len(rest) < 2 {
			fatalf("usage: conduit clients %s <policy.json> [--revision <hash>] [--control URL] [--json]", sub)
		}
		fileBytes, err := os.ReadFile(rest[1])
		if err != nil {
			fatalf("read policy file: %v", err)
		}
		var candidate policy.MutablePoliciesFile
		if err := policy.DecodePolicies(fileBytes, &candidate); err != nil {
			fatalf("parse policy JSON: %v", err)
		}

		liveRaw := mustGET(origin + "/api/clients")
		var live struct {
			Policies policy.MutablePoliciesFile `json:"policies"`
			Revision string                     `json:"revision"`
		}
		if err := json.Unmarshal(liveRaw, &live); err != nil {
			fatalf("decode live clients: %v", err)
		}
		diffs := diffClientPolicies(live.Policies, candidate)

		if sub == "preview" {
			if *asJSON {
				b, _ := json.MarshalIndent(map[string]any{
					"currentRevision": live.Revision,
					"changes":         diffs,
				}, "", "  ")
				fmt.Println(string(b))
				return
			}
			fmt.Printf("Current revision: %s\n", live.Revision)
			if len(diffs) == 0 {
				fmt.Println("No policy changes.")
				return
			}
			for _, d := range diffs {
				fmt.Printf("  %s: %v -> %v\n", d.Field, d.Before, d.After)
			}
			return
		}

		expectedRev := strings.TrimSpace(*revision)
		if expectedRev == "" {
			expectedRev = live.Revision
		}
		out, status, err := doControlMutation(http.MethodPost, origin, "/api/clients", map[string]any{
			"policies": candidate,
			"revision": expectedRev,
		})
		if err != nil {
			fatalf("apply client policies: %v", err)
		}
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(out)))
			if status >= 300 {
				os.Exit(1)
			}
			return
		}
		if status >= 300 {
			fatalf("apply client policies failed: %s", extractAPIError(out))
		}
		var saved struct {
			Revision string `json:"revision"`
		}
		_ = json.Unmarshal(out, &saved)
		fmt.Printf("Applied client policies (new revision: %s, %d change(s)).\n", saved.Revision, len(diffs))

	default:
		fatalf("usage: conduit clients [show|preview <file>|apply <file> [--revision <hash>]] [--control URL] [--json]")
	}
}

// --- conduit traffic ---

func filterTrafficRecords(records []telemetry.RequestRecord, client, status, model string, limit int) []telemetry.RequestRecord {
	cFilter := strings.ToLower(strings.TrimSpace(client))
	sFilter := strings.ToLower(strings.TrimSpace(status))
	mFilter := strings.ToLower(strings.TrimSpace(model))
	if limit <= 0 {
		limit = 50
	}
	out := make([]telemetry.RequestRecord, 0, min(limit, len(records)))
	for _, r := range records {
		if cFilter != "" && strings.ToLower(r.Client) != cFilter {
			continue
		}
		if sFilter != "" && strings.ToLower(r.Status) != sFilter {
			continue
		}
		if mFilter != "" && !strings.Contains(strings.ToLower(r.Model), mFilter) {
			continue
		}
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func runTraffic(args []string) {
	fs := flag.NewFlagSet("traffic", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	client := fs.String("client", "", "Filter by client name")
	status := fs.String("status", "", "Filter by status (success|failed|refused|aborted)")
	model := fs.String("model", "", "Filter by model ID substring")
	limit := fs.Int("limit", 50, "Maximum number of records to display")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, _ := splitOverrideArgs(args, map[string]bool{"control": true, "client": true, "status": true, "model": true, "limit": true})
	_ = fs.Parse(flags)

	raw := mustGET(strings.TrimRight(*ctrl, "/") + "/api/traffic")
	var payload struct {
		Records  []telemetry.RequestRecord `json:"records"`
		Insights telemetry.TrafficInsights `json:"insights"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		fatalf("decode traffic: %v", err)
	}
	filtered := filterTrafficRecords(payload.Records, *client, *status, *model, *limit)
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]any{
			"records":  filtered,
			"insights": telemetry.ComputeInsights(filtered),
		}, "", "  ")
		fmt.Println(string(b))
		return
	}
	ins := telemetry.ComputeInsights(filtered)
	p50, p95 := "Unknown", "Unknown"
	if ins.LatencyP50Ms != nil {
		p50 = fmt.Sprintf("%dms", *ins.LatencyP50Ms)
	}
	if ins.LatencyP95Ms != nil {
		p95 = fmt.Sprintf("%dms", *ins.LatencyP95Ms)
	}
	fmt.Printf("Showing %d of %d requests · success=%d failed=%d refused=%d aborted=%d · p50=%s p95=%s\n",
		len(filtered), len(payload.Records), ins.Succeeded, ins.Failed, ins.Refused, ins.Aborted, p50, p95)
	writeTrafficTable(os.Stdout, filtered)
}

func writeTrafficTable(w io.Writer, records []telemetry.RequestRecord) {
	if len(records) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TIME\tCLIENT\tMODEL\tSTATUS\tHTTP\tLATENCY\tTOKENS\tDETAILS")
	for _, r := range records {
		ts := r.CompletedAt
		if t, err := time.Parse(time.RFC3339, r.CompletedAt); err == nil {
			ts = t.Local().Format("15:04:05")
		}
		toks := "Unknown"
		if r.InputTokens != nil || r.OutputTokens != nil {
			in, out := "?", "?"
			if r.InputTokens != nil {
				in = fmt.Sprint(*r.InputTokens)
			}
			if r.OutputTokens != nil {
				out = fmt.Sprint(*r.OutputTokens)
			}
			toks = in + "/" + out
		}
		m := r.Model
		if m == "" {
			m = r.Route
		}
		httpStatus := "Unknown"
		if r.HTTPStatus > 0 {
			httpStatus = fmt.Sprint(r.HTTPStatus)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%dms\t%s\t%s\n",
			ts, r.Client, m, r.Status, httpStatus, r.LatencyMs, toks, trafficDetails(r))
	}
	_ = tw.Flush()
}

func trafficDetails(r telemetry.RequestRecord) string {
	var details []string
	if r.Reason != "" && r.Reason != "none" {
		details = append(details, r.Reason)
	}
	if r.ErrorCode != "" {
		details = append(details, r.ErrorCode)
	}
	if r.Status == "refused" && r.Attempts == 0 {
		details = append(details, "no upstream attempt")
	}
	for i, attempt := range r.RouteAttempts {
		if attempt.ErrorCode != "" && attempt.ErrorCode != r.ErrorCode {
			details = append(details, fmt.Sprintf("attempt %d (%s)", i+1, attempt.ErrorCode))
		}
	}
	if r.Continuation {
		details = append(details, "continuation")
	}
	if r.Recovery != "" {
		details = append(details, "full-context retry "+r.Recovery)
	}
	if len(details) == 0 {
		return r.Reason
	}
	return strings.Join(details, " · ")
}

// --- conduit preflight ---

type preflightResult struct {
	Version           int                     `json:"version"`
	Service           string                  `json:"service,omitempty"`
	EvaluatedAt       string                  `json:"evaluatedAt"`
	Client            string                  `json:"client,omitempty"`
	Provider          string                  `json:"provider,omitempty"`
	Model             string                  `json:"model,omitempty"`
	Ready             bool                    `json:"ready"`
	ReasonCode        string                  `json:"reasonCode"`
	Explanation       string                  `json:"explanation"`
	CreditOnly        bool                    `json:"creditOnly"`
	Alternatives      []string                `json:"alternatives,omitempty"`
	Detail            *pool.ModelAvailability `json:"detail,omitempty"`
	RetryAfterSeconds int                     `json:"retryAfterSeconds,omitempty"`
	CooldownUntil     string                  `json:"cooldownUntil,omitempty"`
}

func evaluateOfflinePreflight(snapBytes []byte, model, provider string) (preflightResult, error) {
	snap, err := pool.ParseReplaySnapshot(snapBytes)
	if err != nil {
		return preflightResult{}, err
	}
	at, _ := time.Parse(time.RFC3339, snap.At)
	avail := pool.ComputeAvailability(snap.Accounts, at)
	res := preflightResult{
		Version:     1,
		Service:     "conduit",
		EvaluatedAt: at.UTC().Format(time.RFC3339),
		Provider:    strings.ToLower(strings.TrimSpace(provider)),
		Model:       strings.TrimSpace(model),
	}
	if res.Model != "" {
		for i := range avail {
			if avail[i].ID == res.Model && (res.Provider == "" || string(avail[i].Provider) == res.Provider) {
				m := avail[i]
				res.Detail = &m
				res.Alternatives = m.Alternatives
				switch m.State {
				case "available":
					res.Ready = true
					res.ReasonCode = "ready"
					res.Explanation = m.Reason
				case "restricted":
					res.Ready = true
					res.CreditOnly = true
					res.ReasonCode = "ready_credits"
					res.Explanation = m.Reason
				default:
					res.Ready = false
					res.ReasonCode = "pool_" + m.State
					res.Explanation = m.Reason
				}
				return res, nil
			}
		}
		res.Ready = false
		res.ReasonCode = "model_not_found"
		res.Explanation = fmt.Sprintf("Model %q was not found in snapshot.", res.Model)
		return res, nil
	}
	if res.Provider != "" {
		creditOnly := false
		for _, m := range avail {
			if string(m.Provider) != res.Provider {
				continue
			}
			if m.State == "available" {
				res.Ready = true
				res.ReasonCode = "ready"
				res.Explanation = fmt.Sprintf("%s has eligible capacity in snapshot.", res.Provider)
				return res, nil
			}
			if m.State == "restricted" {
				creditOnly = true
			}
		}
		if creditOnly {
			res.Ready, res.CreditOnly = true, true
			res.ReasonCode = "ready_credits"
			res.Explanation = fmt.Sprintf("%s has credit-backed capacity in snapshot.", res.Provider)
		} else {
			res.ReasonCode = "provider_unavailable"
			res.Explanation = fmt.Sprintf("No %s models are eligible in snapshot.", res.Provider)
		}
		return res, nil
	}
	res.Ready = true
	res.ReasonCode = "ready"
	res.Explanation = "Ready."
	return res, nil
}

func printRetryTime(seconds int, until string) {
	if seconds > 0 {
		fmt.Printf("  Retry after %ds", seconds)
		if until != "" {
			fmt.Printf(" (%s)", until)
		}
		fmt.Println()
	}
}

func runPreflight(args []string) {
	fs := flag.NewFlagSet("preflight", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	client := fs.String("client", "", "Client profile name to evaluate policy & budgets against")
	provider := fs.String("provider", "", "Optional provider scope (claude|codex|antigravity|xai)")
	snapshotFile := fs.String("snapshot", "", "Evaluate offline against a snapshot JSON file")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{
		"control": true, "client": true, "provider": true, "snapshot": true,
	})
	_ = fs.Parse(flags)

	model := ""
	if len(rest) > 0 {
		model = strings.TrimSpace(rest[0])
	}
	if len(rest) > 1 || (model == "" && strings.TrimSpace(*provider) == "" && strings.TrimSpace(*client) == "") {
		fatalf("usage: conduit preflight <model> [--client <name>] [--provider <p>] [--snapshot <file>] [--control URL] [--json]")
	}

	var res preflightResult
	var rawOut []byte
	if strings.TrimSpace(*snapshotFile) != "" {
		if strings.TrimSpace(*client) != "" {
			fatalf("--client requires live preflight because snapshots omit client policies and budgets")
		}
		b, err := os.ReadFile(strings.TrimSpace(*snapshotFile))
		if err != nil {
			fatalf("read snapshot: %v", err)
		}
		var evalErr error
		res, evalErr = evaluateOfflinePreflight(b, model, *provider)
		if evalErr != nil {
			fatalf("evaluate snapshot: %v", evalErr)
		}
		rawOut, _ = json.MarshalIndent(res, "", "  ")
	} else {
		q := url.Values{}
		if model != "" {
			q.Set("model", model)
		}
		if strings.TrimSpace(*client) != "" {
			q.Set("client", strings.TrimSpace(*client))
		}
		if strings.TrimSpace(*provider) != "" {
			q.Set("provider", strings.TrimSpace(*provider))
		}
		rawOut = mustGET(strings.TrimRight(*ctrl, "/") + "/api/v1/readiness?" + q.Encode())
		if err := json.Unmarshal(rawOut, &res); err != nil {
			fatalf("decode readiness: %v", err)
		}
	}

	if *asJSON {
		fmt.Println(strings.TrimSpace(string(rawOut)))
	} else {
		verdict := "NOT READY"
		if res.Ready {
			verdict = "READY"
		}
		target := firstNonEmpty(res.Model, res.Provider, res.Client, "gateway")
		fmt.Printf("%s: %s (%s). %s\n", target, verdict, res.ReasonCode, res.Explanation)
		printRetryTime(res.RetryAfterSeconds, res.CooldownUntil)
		if res.CreditOnly {
			fmt.Println("  Note: credit-backed capacity only.")
		}
		if len(res.Alternatives) > 0 {
			fmt.Printf("  Alternatives: %s\n", strings.Join(res.Alternatives, ", "))
		}
	}
	if !res.Ready {
		os.Exit(2)
	}
}

// --- conduit watch ---

func runWatch(args []string) {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	credits := fs.Bool("credits", false, "Complete watch even if only credit-backed capacity returns")
	note := fs.String("note", "", "Optional note attached to the watch")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "note": true})
	_ = fs.Parse(flags)

	origin := strings.TrimRight(*ctrl, "/")
	sub := "list"
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}

	switch sub {
	case "list":
		raw := mustGET(origin + "/api/v1/watches")
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(raw)))
			return
		}
		var resp struct {
			Watches []pool.ModelWatch `json:"watches"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			fatalf("decode watches: %v", err)
		}
		if len(resp.Watches) == 0 {
			fmt.Println("No active model recovery watches.")
			return
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "MODEL\tCREDITS\tCREATED\tNOTE")
		for _, w := range resp.Watches {
			_, _ = fmt.Fprintf(tw, "%s\t%v\t%s\t%s\n", w.Model, w.AllowCredits, w.CreatedAt, w.Note)
		}
		_ = tw.Flush()

	case "add":
		if len(rest) < 2 {
			fatalf("usage: conduit watch add <model> [--credits] [--note \"...\"] [--control URL] [--json]")
		}
		out, status, err := doControlMutation(http.MethodPost, origin, "/api/v1/watches", map[string]any{
			"model":        rest[1],
			"allowCredits": *credits,
			"note":         *note,
		})
		if err != nil {
			fatalf("add watch: %v", err)
		}
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(out)))
			if status >= 300 {
				os.Exit(1)
			}
			return
		}
		if status >= 300 {
			fatalf("%s", extractAPIError(out))
		}
		fmt.Printf("Watching %s for recovery.\n", rest[1])

	case "remove", "rm", "delete":
		if len(rest) < 2 {
			fatalf("usage: conduit watch remove <model> [--control URL] [--json]")
		}
		out, status, err := doControlMutation(http.MethodDelete, origin, "/api/v1/watches?model="+url.QueryEscape(rest[1]), nil)
		if err != nil {
			fatalf("remove watch: %v", err)
		}
		if *asJSON {
			fmt.Println(strings.TrimSpace(string(out)))
			if status >= 300 {
				os.Exit(1)
			}
			return
		}
		if status >= 300 {
			fatalf("%s", extractAPIError(out))
		}
		var res struct {
			Removed bool `json:"removed"`
		}
		_ = json.Unmarshal(out, &res)
		if res.Removed {
			fmt.Printf("Removed watch for %s.\n", rest[1])
		} else {
			fmt.Printf("No active watch found for %s.\n", rest[1])
		}

	default:
		fatalf("usage: conduit watch [list|add <model> [--credits] [--note ...]|remove <model>] [--control URL] [--json]")
	}
}

// --- conduit login ---

func runLogin(args []string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	name := fs.String("name", "", "Optional account label")
	noOpen := fs.Bool("no-open", false, "Print the sign-in URL instead of opening the browser")
	callback := fs.String("callback", "", "Submit a localhost OAuth callback URL for an active state")
	stateFlag := fs.String("state", "", "OAuth state token (when submitting --callback)")
	timeout := fs.Duration("timeout", 5*time.Minute, "Maximum time to wait for sign-in completion")
	flags, rest := splitOverrideArgs(args, map[string]bool{
		"control": true, "name": true, "callback": true, "state": true, "timeout": true,
	})
	_ = fs.Parse(flags)

	if len(rest) < 1 {
		fatalf("usage: conduit login <claude|codex|antigravity|xai> [--name <label>] [--no-open] [--control URL]")
	}
	provider := strings.ToLower(strings.TrimSpace(rest[0]))
	if !pool.IsValidProvider(provider) {
		fatalf("unsupported provider %q (expected claude, codex, antigravity, or xai)", provider)
	}
	origin := strings.TrimRight(*ctrl, "/")

	submit := func(state, callbackURL string) bool {
		_, status, err := doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
			"action": "callback", "provider": provider, "state": state, "callbackUrl": callbackURL,
		})
		return err == nil && status >= 200 && status < 300
	}

	// Direct callback submission mode (useful over SSH)
	if strings.TrimSpace(*callback) != "" {
		st := strings.TrimSpace(*stateFlag)
		if st == "" {
			if u, err := url.Parse(strings.TrimSpace(*callback)); err == nil {
				st = u.Query().Get("state")
			}
		}
		if st == "" {
			fatalf("--state is required when callback URL does not contain a state parameter")
		}
		if !submit(st, strings.TrimSpace(*callback)) {
			fatalf("sign-in callback was rejected")
		}
		fmt.Println("Submitted OAuth callback. Run `conduit accounts` to confirm connection.")
		return
	}

	out, status, err := doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
		"action":   "start",
		"provider": provider,
		"name":     strings.TrimSpace(*name),
	})
	if err != nil {
		fatalf("start login: %v", err)
	}
	if status >= 300 {
		fatalf("%s", extractAPIError(out))
	}
	var started struct {
		AuthURL  string `json:"authUrl"`
		State    string `json:"state"`
		UserCode string `json:"userCode"`
	}
	if err := json.Unmarshal(out, &started); err != nil || started.AuthURL == "" || started.State == "" {
		fatalf("invalid login start response from control server")
	}

	redirect, ok := pool.LoginRedirect(pool.Provider(provider), started.AuthURL, started.State)
	if !ok {
		fatalf("invalid sign-in address or state")
	}
	if redirect != "" {
		// The SDK's web UI forwarder binds every interface. Receive the
		// browser redirect on this machine's loopback interface instead.
		u, _ := url.Parse(redirect)
		ln, err := net.Listen("tcp4", "127.0.0.1:"+u.Port())
		if err != nil {
			fmt.Fprintln(os.Stderr, "Local callback port unavailable. Paste the redirected URL here to finish sign-in.")
		} else {
			srv := &http.Server{
				Handler: pool.LoginCallbackHandler(redirect, started.State, func(callbackURL string) bool {
					return submit(started.State, callbackURL)
				}),
				ReadHeaderTimeout: 5 * time.Second,
				IdleTimeout:       5 * time.Second,
				MaxHeaderBytes:    16 << 10,
			}
			defer srv.Close()
			go func() { _ = srv.Serve(ln) }()
		}
	}

	fmt.Printf("Open this URL to sign in with %s:\n  %s\n", provider, started.AuthURL)
	if started.UserCode != "" {
		fmt.Printf("Device code: %s\n", started.UserCode)
	}
	if !*noOpen {
		openBrowser(started.AuthURL)
	}
	if provider == string(pool.ProviderXAI) {
		fmt.Println("Waiting for device sign-in. Press Ctrl+C to cancel.")
	} else {
		fmt.Println("Waiting for sign-in. You can paste the localhost callback URL here or press Ctrl+C to cancel.")
		go func() {
			scanner := bufio.NewScanner(os.Stdin)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				if submit(started.State, line) {
					fmt.Println("Callback accepted. Finalizing sign-in...")
					return
				}
				fmt.Fprintln(os.Stderr, "conduit: callback rejected")
			}
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_, _, _ = doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
				"action": "cancel",
				"state":  started.State,
			})
			fatalf("login canceled or timed out")
		case <-ticker.C:
			stOut, stStatus, stErr := doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
				"action": "status",
				"state":  started.State,
			})
			if stStatus == http.StatusBadRequest {
				fatalf("invalid or expired sign-in state")
			}
			if stErr != nil || stStatus >= 300 {
				continue
			}
			var stResp struct {
				Status  string `json:"status"`
				Account string `json:"account"`
			}
			if err := json.Unmarshal(stOut, &stResp); err != nil {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(stResp.Status)) {
			case "ok", "completed", "complete", "succeeded", "unconfirmed":
				if stResp.Account == "" || stResp.Status == "unconfirmed" {
					fatalf("sign-in finished but the saved account could not be confirmed. Check `conduit accounts`")
				}
				fmt.Printf("Connected %s account: %s\n", provider, stResp.Account)
				return
			case "failed", "error", "canceled", "cancelled", "expired":
				fatalf("sign-in ended with status %q", stResp.Status)
			}
		}
	}
}

func openBrowser(target string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "linux":
		cmd = exec.Command("xdg-open", target)
	default:
		return
	}
	_ = cmd.Start()
}

// --- conduit key ---

func runKey(args []string) {
	fs := flag.NewFlagSet("key", flag.ExitOnError)
	svc := fs.String("service", "conduit", "Secret store service namespace (e.g. conduit or switchboard)")
	copyClip := fs.Bool("copy", false, "Copy secret to OS clipboard via stdin instead of printing")
	client := fs.String("client", "", "Gateway client name in config.yaml")
	device := fs.String("device", "", "Device bound to the client")
	path := fs.String("config", config.DefaultConfigPath(), "Configuration file path")
	flags, rest := splitOverrideArgs(args, map[string]bool{"service": true, "client": true, "device": true, "config": true})
	_ = fs.Parse(flags)
	var spec string
	switch {
	case *client != "" && len(rest) == 0 && !flagVisited(fs, "service"):
		fc, err := config.LoadFile(*path)
		if err != nil {
			fatalf("could not load gateway configuration")
		}
		c, ok := fc.Clients[*client]
		if !ok {
			fatalf("unknown client")
		}
		spec = c.Key
		if *device != "" {
			spec = c.DeviceKeys[*device]
		}
		if spec == "" {
			fatalf("no key configured for this client or device")
		}
	case *client == "" && *device == "" && len(rest) == 1 && strings.TrimSpace(rest[0]) != "" && !flagVisited(fs, "config"):
		spec = "store:" + strings.TrimSpace(*svc) + "/" + strings.TrimSpace(rest[0])
	default:
		fatalf("usage: conduit key <account> [--service conduit] [--copy] or conduit key --client NAME [--device NAME] [--config PATH] [--copy]")
	}
	val, err := secrets.Resolve(context.Background(), spec)
	if err != nil || val == "" {
		fatalf("could not resolve key")
	}
	if *copyClip {
		if err := copyToClipboard(val); err != nil {
			fatalf("copy to clipboard: %v", err)
		}
		fmt.Println("Copied key to clipboard.")
		return
	}
	_, _ = fmt.Fprintln(os.Stdout, val)
}

func copyToClipboard(secret string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "linux":
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command("wl-copy")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command("xclip", "-selection", "clipboard")
		} else if _, err := exec.LookPath("xsel"); err == nil {
			cmd = exec.Command("xsel", "--clipboard", "--input")
		} else {
			return errors.New("no clipboard tool found (install wl-copy, xclip, or xsel)")
		}
	default:
		return fmt.Errorf("clipboard copy not supported on %s", runtime.GOOS)
	}
	// Pass secret strictly on stdin, never on argv.
	cmd.Stdin = strings.NewReader(secret)
	return cmd.Run()
}

// --- conduit snapshot ---

func writeExclusiveSnapshot(path string, data []byte) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("refusing to overwrite existing file %s", abs)
		}
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(abs)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(abs)
		return err
	}
	return nil
}

func runSnapshot(args []string) {
	fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	output := fs.String("output", "", "New destination file path (mode 0600; refuses overwrite)")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "output": true})
	_ = fs.Parse(flags)

	outPath := strings.TrimSpace(*output)
	if outPath == "" && len(rest) == 1 {
		outPath = strings.TrimSpace(rest[0])
	}
	if outPath == "" {
		fatalf("usage: conduit snapshot --output <new-file.json> [--control URL]")
	}

	raw := mustGET(strings.TrimRight(*ctrl, "/") + "/api/snapshot")
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		pretty.Write(raw)
	}
	pretty.WriteByte('\n')

	if err := writeExclusiveSnapshot(outPath, pretty.Bytes()); err != nil {
		fatalf("%v", err)
	}
	fmt.Printf("Wrote private snapshot (0600): %s\n", outPath)
	fmt.Println("Keep this file private. It includes usage, models and routing settings.")
}

// --- conduit replay ---

func runReplay(args []string) {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	settingsPath := fs.String("settings", "", "Optional candidate PolicySettings JSON file")
	atFlag := fs.String("at", "", "Optional RFC3339 evaluation timestamp (defaults to snapshot timestamp)")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"settings": true, "at": true})
	_ = fs.Parse(flags)

	if len(rest) != 1 {
		fatalf("usage: conduit replay <snapshot.json> [--settings <settings.json>] [--at <RFC3339>] [--json]")
	}
	raw, err := os.ReadFile(rest[0])
	if err != nil {
		fatalf("read snapshot: %v", err)
	}
	snap, err := pool.ParseReplaySnapshot(raw)
	if err != nil {
		fatalf("%v", err)
	}

	var cand *pool.PolicySettings
	if strings.TrimSpace(*settingsPath) != "" {
		sb, err := os.ReadFile(strings.TrimSpace(*settingsPath))
		if err != nil {
			fatalf("read settings file: %v", err)
		}
		ps := snap.Settings
		if ps.IntervalSeconds == 0 {
			ps = pool.DefaultPolicySettings()
		}
		if err := json.Unmarshal(sb, &ps); err != nil {
			fatalf("parse settings JSON: %v", err)
		}
		cand = &ps
	}

	var evalTime *time.Time
	if strings.TrimSpace(*atFlag) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*atFlag))
		if err != nil {
			fatalf("invalid --at timestamp (expected RFC3339): %v", err)
		}
		evalTime = &t
	}

	comp, err := pool.Replay(snap, cand, evalTime)
	if err != nil {
		fatalf("replay failed: %v", err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(comp, "", "  ")
		fmt.Println(string(b))
		return
	}

	fmt.Printf("Offline replay evaluated at %s (snapshot recorded %s)\n", comp.EvaluatedAt, comp.RecordedAt)
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROVIDER\tACCOUNT\tSTATE\tPRIO\tEXCLUDED\tREASON")
	for _, d := range comp.Decisions {
		excl := "none"
		if len(d.ExcludedModels) > 0 {
			excl = strings.Join(d.ExcludedModels, ",")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\tP%d\t%s\t%s\n", d.Provider, d.Name, d.State, d.Priority, excl, d.Reason)
	}
	_ = tw.Flush()

	if len(comp.VsRecorded) > 0 {
		fmt.Printf("\nChanges vs recorded settings (%d):\n", len(comp.VsRecorded))
		for _, ch := range comp.VsRecorded {
			fmt.Printf("  %s: P%d (%s) -> P%d (%s)\n", ch.Account, ch.Before.Priority, ch.Before.State, ch.After.Priority, ch.After.State)
		}
	}
	if len(comp.VsApplied) > 0 {
		fmt.Printf("\nChanges vs applied policy (%d):\n", len(comp.VsApplied))
		for _, ch := range comp.VsApplied {
			fmt.Printf("  %s: P%d -> P%d\n", ch.Account, ch.Before.Priority, ch.After.Priority)
		}
	}
	if len(comp.VsRecorded) == 0 && len(comp.VsApplied) == 0 {
		fmt.Println("\nNo routing changes relative to recorded or applied state.")
	}
}
