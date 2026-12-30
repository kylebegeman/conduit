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
	"slices"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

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
	raw, err := controlGET(origin, "/api/dashboard")
	if err != nil {
		return "", err
	}
	var dash struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(raw, &dash); err != nil || dash.CSRFToken == "" {
		return "", fmt.Errorf("%s did not allow changes. Use the dashboard address on this computer", bareOrigin(origin))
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
		return nil, 0, connectionError(req.URL, err, timeout)
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		message := fmt.Sprintf("HTTP %d", status)
		reading, resets := req.Method == http.MethodGet, strings.HasSuffix(req.URL.Path, resetsPath)
		if !reading && status == http.StatusPreconditionRequired {
			// It names accounts, and there can be dozens. The caller needs those names, and prints
			// none of the rest.
			const limit = 64 << 10
			raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
			if err == nil && len(raw) <= limit && serverMessage(bytes.NewReader(raw)) != "" {
				return raw, status, nil
			}
		} else if !reading && status >= 400 && (status < 500 || resets) || reading && (status == 401 || status == 403 || status == 502) {
			// One that uses a banked reset also says what became of it when the provider did not answer.
			if detail := serverMessage(resp.Body); detail != "" && reading {
				message += ": " + detail
			} else if detail != "" {
				message = detail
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

// serverMessage is the explanation Conduit gave with a refusal: a sentence from the control
// API, or an object with one from the gateway. Anything else is not Conduit's to repeat.
func serverMessage(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 64<<10+1))
	var reply struct {
		Error json.RawMessage `json:"error"`
	}
	if err != nil || len(raw) > 64<<10 || json.Unmarshal(raw, &reply) != nil {
		return ""
	}
	var text string
	if json.Unmarshal(reply.Error, &text) != nil {
		var detail struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(reply.Error, &detail)
		text = detail.Message
	}
	if text = strings.TrimSpace(text); len(text) > 4096 || printable(text) != text {
		return ""
	}
	return text
}

func doControlMutation(method, origin, path string, payload any) ([]byte, int, error) {
	csrf, err := fetchControlCSRF(origin)
	if err != nil {
		return nil, 0, err
	}
	return sendControlMutation(method, origin+path, csrf, payload, 15*time.Second)
}

// sendControlMutation makes the change itself. After an error here it may have been made.
func sendControlMutation(method, targetURL, csrf string, payload any, timeout time.Duration) ([]byte, int, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, targetURL, body)
	if err != nil {
		return nil, 0, errors.New("invalid control URL")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Conduit-CSRF", csrf)
	return doCLIRequest(req, timeout)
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
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	revision := fs.String("revision", "", "Expected policy revision hash for optimistic locking on apply")
	asJSON := jsonFlag(fs, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "revision": true})
	_ = fs.Parse(flags)

	origin := strings.TrimRight(*ctrl, "/")
	sub := "show"
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}

	switch sub {
	case "show", "list":
		raw := mustGET(origin, "/api/clients")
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
		writeClients(os.Stdout, resp.Clients, resp.Policies, resp.Ledger)
		fmt.Printf("Policy revision: %s\n", resp.Revision)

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

		liveRaw := mustGET(origin, "/api/clients")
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
			fatalf("%v", err)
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

func writeClients(w io.Writer, clients []policy.ClientSummary, limits policy.MutablePoliciesFile, ledger policy.LedgerSnapshot) {
	if len(clients) == 0 {
		fmt.Fprintln(w, "No clients in config.yaml, so tools need no key of their own.")
		return
	}
	of := func(n, limit string) string {
		if limit == "" || limit == "0" {
			return n
		}
		return n + " of " + limit
	}
	t := table{right: map[int]bool{3: true, 4: true, 5: true}, note: 1}
	t.head("CLIENT", "INTERACTIVE", "CREDITS", "RUNNING", "REQUESTS TODAY", "TOKENS TODAY")
	for _, c := range clients {
		used := ledger.Clients[c.Name]
		interactive := "no"
		if c.Interactive {
			interactive = "yes"
		}
		var notes []string
		if c.AllowedModels != nil && len(*c.AllowedModels) == 0 {
			notes = []string{"May use no models."}
		} else if c.AllowedModels != nil {
			notes = []string{"Only " + strings.Join(*c.AllowedModels, ", ")}
		}
		t.add(notes, cell{text: clip(c.Name, 32)}, cell{text: interactive}, cell{text: c.Credits},
			cell{text: of(fmt.Sprint(used.Active), fmt.Sprint(c.MaxConcurrent))},
			cell{text: of(fmt.Sprint(used.Requests), fmt.Sprint(c.RequestsPerDay))},
			cell{text: of(shortCount(int64(used.Tokens)), shortCount(int64(c.TokensPerDay)))})
	}
	t.write(w, false)
	fmt.Fprintf(w, "\nCounts are for %s and start again at midnight UTC.\n", firstNonEmpty(ledger.Day, "today"))
	if limits.MaxConcurrent > 0 {
		fmt.Fprintf(w, "Up to %s at once", countOf(limits.MaxConcurrent, "request"))
		if limits.InteractiveReserved > 0 {
			fmt.Fprintf(w, ", %d of them kept for interactive clients", limits.InteractiveReserved)
		}
		fmt.Fprintln(w, ".")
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
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	client := fs.String("client", "", "Filter by client name")
	status := fs.String("status", "", "Filter by status (success|failed|refused|aborted)")
	model := fs.String("model", "", "Filter by model ID substring")
	limit := fs.Int("limit", 50, "Maximum number of records to display")
	asJSON := jsonFlag(fs, "Output raw JSON")
	flags, _ := splitOverrideArgs(args, map[string]bool{"control": true, "client": true, "status": true, "model": true, "limit": true})
	_ = fs.Parse(flags)
	if s := strings.ToLower(strings.TrimSpace(*status)); s != "" && !slices.Contains(trafficStatuses, s) {
		fatalf("unknown status %q. Use %s or %s", *status, strings.Join(trafficStatuses[:3], ", "), trafficStatuses[3])
	}

	base := strings.TrimRight(*ctrl, "/")
	raw := mustGET(base, "/api/traffic")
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
	usage, _ := readUsage(base)
	writeTrafficSummary(os.Stdout, telemetry.ComputeInsights(filtered), len(filtered), len(payload.Records))
	writeTrafficTable(os.Stdout, filtered, usage, useColour(os.Stdout))
}

var trafficStatuses = []string{"success", "failed", "refused", "aborted"}

func writeTrafficSummary(w io.Writer, ins telemetry.TrafficInsights, shown, total int) {
	if total == 0 {
		fmt.Fprintln(w, "No requests yet.")
		return
	}
	var parts []string
	for _, p := range []struct {
		n    int
		word string
	}{{ins.Succeeded, "answered"}, {ins.Failed, "failed"}, {ins.Refused, "refused"}, {ins.Aborted, "aborted"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.word))
		}
	}
	fmt.Fprintf(w, "Showing %d of %s", shown, countOf(total, "request"))
	if len(parts) > 0 {
		fmt.Fprintf(w, ": %s", strings.Join(parts, ", "))
	}
	fmt.Fprint(w, ".")
	if shown > 1 && ins.LatencyP50Ms != nil && ins.LatencyP95Ms != nil {
		fmt.Fprintf(w, " Half took under %s, and 95%% under %s.", latencyText(int64(*ins.LatencyP50Ms)), latencyText(int64(*ins.LatencyP95Ms)))
	}
	fmt.Fprintln(w)
}

// writeTrafficTable names the account behind each request. Records hold only
// the login's index, which the usage reading turns back into a name.
func writeTrafficTable(w io.Writer, records []telemetry.RequestRecord, usage usageReply, colour bool) {
	if len(records) == 0 {
		return
	}
	now := evaluatedAt(usage.EvaluatedAt)
	names, titles := map[string]string{}, titlesOf(usage.Accounts)
	for _, a := range usage.Accounts {
		if a.AuthIndex != "" {
			names[a.AuthIndex] = accountTitle(titles, a)
		}
	}
	account := func(index, upstream string) string {
		if index == "" {
			return firstNonEmpty(upstream, "-")
		}
		// An archived or removed account still has records, but no name here.
		return firstNonEmpty(names[index], "Unknown")
	}
	tones := map[string]tone{"success": good, "failed": bad, "refused": warn}
	t := table{right: map[int]bool{5: true, 6: true}, note: 1}
	t.head("TIME", "CLIENT", "MODEL", "ACCOUNT", "STATUS", "TOOK", "TOKENS")
	for _, r := range records {
		ts := r.CompletedAt
		if at, err := time.Parse(time.RFC3339, r.CompletedAt); err == nil {
			ts = clock(at, now)
		}
		toks := "Unknown"
		if r.InputTokens != nil || r.OutputTokens != nil {
			side := func(n *int64) string {
				if n == nil {
					return "?"
				}
				return shortCount(*n)
			}
			toks = side(r.InputTokens) + "/" + side(r.OutputTokens)
		}
		var notes []string
		if text := trafficNote(r, account); text != "" {
			notes = []string{text}
		}
		t.add(notes, cell{text: ts}, cell{text: clip(r.Client, 20)}, cell{text: clip(firstNonEmpty(r.Model, r.Route), 32)},
			cell{text: clip(account(r.Account, r.Upstream), 28)}, cell{text: r.Status, tone: tones[r.Status]},
			cell{text: latencyText(r.LatencyMs)}, cell{text: toks})
	}
	t.write(w, colour)
}

const (
	brokeOff = "The provider's connection broke off. " + mayHaveRun
	// A request the provider may have finished must not be sent again blindly.
	mayHaveRun = "The request may have run, so check for finished work before trying again"
)

// requestCause says why a request got no answer, in the dashboard's words
// (requestCause in web/src/words.ts). They cover the fixed vocabulary telemetry
// records; anything newer is shown as it is.
func requestCause(r telemetry.RequestRecord) string {
	// What became of the provider's connection comes first. It says whether the
	// request may have run.
	switch r.ErrorCode {
	case "upstream_websocket_not_sent":
		return "The provider's connection closed before the request was sent, so it never ran"
	case "upstream_websocket_expired":
		return "The provider's connection reached its time limit. " + mayHaveRun
	case "upstream_websocket_lost", "upstream_interrupted":
		return brokeOff
	}
	if r.Status == "aborted" {
		if r.Reason == "timeout" {
			return "Nothing came through for too long, so Conduit closed the connection"
		}
		return "The tool stopped it before the answer was complete"
	}
	if r.ErrorCode == "model_not_found" {
		return "No connected account offers this model"
	}
	switch r.Reason {
	case "", "none":
		return ""
	case "policy":
		switch r.HTTPStatus {
		case http.StatusUnauthorized:
			return "The key was not accepted"
		case http.StatusTooManyRequests:
			return "Only credits could have run it, and the client may not spend them"
		case http.StatusBadRequest:
			return "Conduit could not make sense of the request"
		case http.StatusRequestTimeout:
			return "The request did not arrive in time"
		case http.StatusConflict:
			if r.ErrorCode == "previous_response_not_found" {
				return "The conversation's account could not go on, and another account can take over"
			}
			return "It came while another answer was running, or without the whole conversation it belongs to"
		case http.StatusRequestEntityTooLarge:
			return "The request was too large"
		case http.StatusForbidden, http.StatusNotFound:
			// Accounts that cannot run and a client tied to one of them leave the same record.
			if r.ErrorCode == "permission_denied" {
				return "No account could take it, or the client's rules do not allow it"
			}
			return "The client's rules do not allow it"
		}
		return "Conduit refused it, most likely because of the client's rules"
	case "concurrency":
		return "The client already had as many requests running as it may"
	case "requests":
		return "The client had used its requests for the day. They start again at midnight UTC"
	case "tokens":
		return "The client had used its tokens for the day. They start again at midnight UTC"
	case "cooldown":
		return "The model was cooling down"
	case "maintenance":
		switch r.ErrorCode {
		case "pool_starting":
			return "Conduit had just started, and had not read its accounts yet"
		case "usage_check_pending":
			return "Conduit was waiting for a usage check of the accounts that could take it"
		}
		return "Conduit was finishing its last requests before a restart"
	case "authentication":
		if r.Status == "refused" {
			return "Conduit does not know the client key, or the request had none"
		}
		return "The provider refused the sign-in"
	case "history":
		return "Conduit no longer had the start of this conversation"
	case "rate-limit":
		if r.Recovery == "requested" {
			return "The provider limited the rate before it answered, and another account can take over"
		}
		return "The provider limited the rate, and no other account could take over"
	case "upstream":
		if r.HTTPStatus == http.StatusBadGateway {
			return brokeOff
		}
		return "The provider returned an error"
	}
	return r.Reason
}

func trafficNote(r telemetry.RequestRecord, account func(index, upstream string) string) string {
	var notes []string
	if r.Status != "success" {
		why := requestCause(r)
		var codes []string
		if r.HTTPStatus > 0 {
			codes = append(codes, fmt.Sprintf("HTTP %d", r.HTTPStatus))
		}
		if r.ErrorCode != "" {
			codes = append(codes, r.ErrorCode)
		}
		if len(codes) > 0 {
			why = strings.TrimSpace(why + " (" + strings.Join(codes, ", ") + ")")
		}
		if why != "" {
			notes = append(notes, why+".")
		}
		if r.Status == "refused" && r.Attempts == 0 {
			notes = append(notes, "Nothing was sent to a provider.")
		}
	}
	if len(r.RouteAttempts) > 1 {
		notes = append(notes, attemptsText(r.RouteAttempts, account))
	}
	if r.Continuation {
		notes = append(notes, "Continued an earlier response.")
	}
	switch r.Recovery {
	case "":
	case "requested":
		notes = append(notes, "Conduit asked the client to send the full conversation again.")
	default:
		notes = append(notes, "Sending the full conversation again "+r.Recovery+".")
	}
	return strings.Join(notes, " ")
}

func attemptWord(a telemetry.RouteAttempt) string {
	switch {
	case a.Reason == "rate-limit":
		return "was rate limited"
	case a.Reason == "authentication" && a.Account != "":
		return "had its sign-in refused"
	case a.Reason == "authentication":
		return "refused the sign-in"
	case a.Reason == "aborted":
		return "was stopped"
	}
	return "failed"
}

// attemptsText tells a failover in order: who was tried, what stopped each one,
// and who answered.
func attemptsText(attempts []telemetry.RouteAttempt, account func(index, upstream string) string) string {
	parts := make([]string, 0, len(attempts))
	for _, a := range attempts {
		did := "answered"
		if a.Status == "failed" {
			did = attemptWord(a)
			if a.ErrorCode != "" {
				did += " (" + a.ErrorCode + ")"
			} else if a.HTTPStatus > 0 && a.Reason != "rate-limit" {
				did += fmt.Sprintf(" (HTTP %d)", a.HTTPStatus)
			}
		}
		parts = append(parts, account(a.Account, a.Upstream)+" "+did)
	}
	return strings.Join(parts, ", then ") + "."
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

func writePreflight(w io.Writer, res preflightResult, now time.Time, colour bool) {
	target := firstNonEmpty(res.Model, res.Provider, res.Client, "Conduit")
	if name, ok := strings.CutSuffix(res.Explanation, " has eligible capacity."); ok && res.Model == "" {
		target = name // the server knows what the person calls this provider
	}
	state := paint("ready", good, colour)
	if !res.Ready {
		state = paint("not ready", warn, colour)
	}
	why := res.Explanation
	switch {
	case res.ReasonCode == "cooldown":
		why = "It is cooling down"
		if res.Explanation != "" {
			why += cooldownCause(res.Explanation)
		}
		why += "." + retryLine(res.RetryAfterSeconds, now)
	case res.Ready && res.CreditOnly:
		why = "It can run only by spending credits."
	case res.Ready && res.Detail != nil && res.Detail.EligibleCount > 0:
		why = countOf(res.Detail.EligibleCount, "account") + " can take it now."
	case res.Ready:
		why = ""
	case res.ReasonCode == "pool_unknown" && res.Detail != nil && res.Detail.ReasonCode == "provider-ambiguous":
		why = "More than one provider lists this model."
	case res.ReasonCode == "pool_unknown":
		why = "Conduit has no fresh usage reading for its accounts."
	case strings.HasPrefix(res.ReasonCode, "pool_"):
		why = "No account can take it now. See each one: conduit explain " + shellWord(res.Model)
	case res.ReasonCode == "credits_preserve" && !res.CreditOnly:
		why = "It could go on to spend credits, and this client may not."
	case res.ReasonCode == "credits_preserve":
		why = "It can run only by spending credits, and this client may not."
	case res.ReasonCode == "model_not_found":
		why = "No account offers it. See the names: conduit models"
	case res.ReasonCode == "provider_unavailable":
		why = "None of its accounts can take requests now. See each one: conduit burn"
	}
	fmt.Fprintln(w, strings.TrimSpace(fmt.Sprintf("%s is %s. %s", target, state, asTyped(why))))
	if len(res.Alternatives) > 0 {
		fmt.Fprintf(w, "Can run instead: %s\n", printable(strings.Join(res.Alternatives, ", ")))
	}
}

func runPreflight(args []string) {
	fs := flag.NewFlagSet("preflight", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	client := fs.String("client", "", "Client profile name to evaluate policy & budgets against")
	provider := fs.String("provider", "", "Optional provider scope (claude|codex|antigravity|xai)")
	snapshotFile := fs.String("snapshot", "", "Evaluate offline against a snapshot JSON file")
	asJSON := jsonFlag(fs, "Output raw JSON")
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
		rawOut = mustGET(strings.TrimRight(*ctrl, "/"), "/api/v1/readiness?"+q.Encode())
		if err := json.Unmarshal(rawOut, &res); err != nil {
			fatalf("decode readiness: %v", err)
		}
	}

	if *asJSON {
		fmt.Println(strings.TrimSpace(string(rawOut)))
	} else {
		writePreflight(os.Stdout, res, evaluatedAt(res.EvaluatedAt), useColour(os.Stdout))
	}
	if !res.Ready {
		os.Exit(2)
	}
}

// --- conduit watch ---

func runWatch(args []string) {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	credits := fs.Bool("credits", false, "Complete watch even if only credit-backed capacity returns")
	note := fs.String("note", "", "Optional note attached to the watch")
	asJSON := jsonFlag(fs, "Output raw JSON")
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "note": true})
	_ = fs.Parse(flags)

	origin := strings.TrimRight(*ctrl, "/")
	sub := "list"
	if len(rest) > 0 {
		sub = strings.ToLower(rest[0])
	}

	switch sub {
	case "list":
		raw := mustGET(origin, "/api/v1/watches")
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
			fatalf("%v", err)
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
			fatalf("%v", err)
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
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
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
		fmt.Println(asTyped("Submitted OAuth callback. Check it with conduit accounts."))
		return
	}

	out, status, err := doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
		"action":   "start",
		"provider": provider,
		"name":     strings.TrimSpace(*name),
	})
	if err != nil {
		fatalf("%v", err)
	}
	if status >= 300 {
		message := extractAPIError(out)
		if message == "account management is not configured" {
			fatalf("this Conduit has no subscription pool, so there is no account to sign in to. %s", poolAdvice())
		}
		fatalf("%s", message)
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
		srv, err := pool.ServeLogin(net.Listen, u.Port(), pool.LoginCallbackHandler(redirect, started.State, func(callbackURL string) bool {
			return submit(started.State, callbackURL)
		}))
		if err != nil {
			fmt.Fprintln(os.Stderr, "Local callback port unavailable. Paste the redirected URL here to finish sign-in.")
		} else {
			defer srv.Close()
		}
	}

	rule := providerRules[pool.Provider(provider)]
	fmt.Printf("%s\n%s: %s\n\n", rule.text, rule.from, rule.link)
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
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				fatalf("%s", loginFailure(provider, "timed-out"))
			}
			fatalf("the sign-in was cancelled")
		case <-ticker.C:
			stOut, stStatus, stErr := doControlMutation(http.MethodPost, origin, "/api/accounts/connect", map[string]any{
				"action": "status",
				"state":  started.State,
			})
			if stStatus == http.StatusBadRequest {
				fatalf("%s", loginFailure(provider, "lost"))
			}
			if stErr != nil || stStatus >= 300 {
				continue
			}
			var stResp loginResult
			if err := json.Unmarshal(stOut, &stResp); err != nil {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(stResp.Status)) {
			case "ok", "completed", "complete", "succeeded", "unconfirmed":
				if stResp.Account == "" || stResp.Status == "unconfirmed" {
					fatalf("sign-in finished but the saved account could not be confirmed. Check `conduit accounts`")
				}
				var usage usageReply
				if stResp.Known {
					usage, _ = readUsage(origin)
				}
				writeSignedIn(os.Stdout, provider, strings.TrimSpace(*name), stResp, usage)
				return
			case "failed", "error", "canceled", "cancelled", "expired":
				fatalf("%s", loginFailure(provider, stResp.Reason))
			}
		}
	}
}

// loginResult is what the control API says about a sign-in under way.
type loginResult struct {
	Status   string `json:"status"`
	Account  string `json:"account"`
	Known    bool   `json:"known"`    // the account was here before this sign-in
	Restored bool   `json:"restored"` // and was archived
	Reason   string `json:"reason"`
}

// writeSignedIn says which account a sign-in led to. A provider gives back the account its
// page is signed in to, so a person can believe they added a second one.
func writeSignedIn(w io.Writer, provider, wanted string, res loginResult, usage usageReply) {
	if !res.Known {
		fmt.Fprintf(w, "Connected %s account: %s\n", provider, res.Account)
		return
	}
	account := pool.AccountStatus{Name: res.Account}
	for _, a := range usage.Accounts {
		if a.Name == res.Account {
			account = a
		}
	}
	title := firstNonEmpty(titlesOf(usage.Accounts)[res.Account], strings.TrimSuffix(res.Account, ".json"))
	label, again := pool.ProviderNames(nil).Label(pool.Provider(provider)), "."
	if res.Restored {
		again = ", and no longer archived."
	}
	fmt.Fprintf(w, "This %s account was already here, as %s. It is signed in again%s\n", label, title, again)
	if account.DisplayName != "" && wanted != "" && wanted != account.DisplayName {
		fmt.Fprintf(w, "It keeps that name. To change it: %s %s %s\n", asTyped("conduit accounts rename"), shellWord(res.Account), shellWord(wanted))
	}
	fmt.Fprintf(w, "To add a second %s account, sign out on %s's page first, or use --no-open and open the link in a private window.\n", label, label)
}

// loginFailure says why a sign-in ended without an account, in the dashboard's words (Failed in
// web/src/panel/ConnectPanel.tsx), and what to do next in a terminal.
func loginFailure(provider, reason string) string {
	name, again := pool.ProviderNames(nil).Label(pool.Provider(provider)), "conduit login "+provider
	switch reason {
	case "timed-out":
		return "the sign-in took too long, so it was given up. Try again: " + again
	case "other-account":
		return name + " returned a different account than the one that was asked for. Sign out on " + name + "'s page, then try again: " + again
	case "not-eligible":
		return "this account has no " + name + " plan that can be used here. Sign in with one that has: " + again
	case "exchange":
		return name + " did not complete the sign-in. Try again: " + again
	case "not-saved":
		return "Conduit could not save the sign-in. Check that its folder can be written to, and that the disk is not full. Then try again: " + again
	case "denied":
		return "the sign-in was declined on " + name + "'s page. To approve it, try again: " + again
	case "lost":
		return "Conduit lost track of this sign-in, most likely because it was restarted. If conduit accounts shows the account, it worked. If not, try again: " + again
	}
	return "the sign-in did not finish. Try again: " + again
}

// openBrowser reports false where Conduit has no way to open one.
func openBrowser(target string) bool {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "linux":
		cmd = exec.Command("xdg-open", target)
	default:
		return false
	}
	return cmd.Start() == nil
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
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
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

	raw := mustGET(strings.TrimRight(*ctrl, "/"), "/api/snapshot")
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
	asJSON := jsonFlag(fs, "Output raw JSON")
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
			excl = printable(strings.Join(d.ExcludedModels, ","))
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
