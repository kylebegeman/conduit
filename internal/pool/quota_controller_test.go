package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// RunPass and Dispatch use the normal private management exchange. All HTTP
// traffic is terminated in memory, including optional provider reads.
type quotaTransport func(*http.Request) string

func (f quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

type quotaRequest struct {
	AuthIndex string `json:"auth_index"`
	Method    string
	URL       string
	Header    map[string]string
	Data      string
}

func quotaController(t *testing.T, now *time.Time, credential *string, models []string, call func(quotaRequest) string) *Controller {
	t.Helper()
	transport := quotaTransport(func(r *http.Request) string {
		switch r.Method + " " + r.URL.Path {
		case "GET /v8/management/credentials":
			return `{"files":[` + *credential + `]}`
		case "GET /v8/management/credentials/models":
			var rows []string
			for _, m := range models {
				rows = append(rows, fmt.Sprintf(`{"id":%q}`, m))
			}
			return `{"models":[` + strings.Join(rows, ",") + `]}`
		case "POST /v8/management/requests/api-call":
			var req quotaRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AuthIndex != "test-index" || req.Header["Authorization"] != "Bearer $TOKEN$" {
				t.Fatalf("invalid proxy call: %+v, %v", req, err)
			}
			return call(req)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			return ""
		}
	})
	mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: transport})
	c := NewController(mgmt, DefaultPolicySettings(), "", false, nil, func() time.Time { return *now })
	c.EnableEmbeddedDispatch()
	return c
}

func quotaPass(t *testing.T, c *Controller, force bool) AccountStatus {
	t.Helper()
	if err := c.RunPass(t.Context(), force); err != nil {
		t.Fatal(err)
	}
	accounts := c.Snapshot().Accounts
	if len(accounts) != 1 {
		t.Fatalf("got %d accounts", len(accounts))
	}
	return accounts[0]
}

func TestQuotaGoogleProjectAndRouting(t *testing.T) {
	now := quotaNow
	credential := `{"name":"google","provider":"antigravity","auth_index":"test-index","project_id":"fixture-project"}`
	models := []string{"gemini-argon-flash", "gemini-carbon-pro", "gemini-flash-high", "gemini-preview", "other-model"}
	var summaries []string
	status := 200
	c := quotaController(t, &now, &credential, models, func(r quotaRequest) string {
		const base = "https://cloudcode-pa.googleapis.com/v1internal:"
		if r.Method != "POST" || r.Header["Content-Type"] != "application/json" {
			t.Fatalf("Google request = %+v", r)
		}
		switch r.URL {
		case "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels":
			return `{"status_code":403}`
		case base + "fetchAvailableModels":
			if r.Data != "{}" {
				t.Fatal("project leaked to account model request")
			}
			return fmt.Sprintf(`{"status_code":200,"body":%q}`, quotaFixture(t, "google-models"))
		case base + "retrieveUserQuotaSummary":
			summaries = append(summaries, r.Data)
			return fmt.Sprintf(`{"status_code":%d,"body":%s}`, status, quotaFixture(t, "google-summary"))
		default:
			t.Fatalf("unexpected Google URL %s", r.URL)
			return ""
		}
	})
	a := quotaPass(t, c, true)
	u := a.Usage
	if a.State != StateReady || u == nil || u.Session != nil || u.Weekly != nil || len(u.Windows) != 4 ||
		!slices.Equal(u.SupportedModels, models[:3]) || u.Scoped[1].UsedPercent != 66.6667 || u.Scoped[2].UsedPercent != 100 ||
		!slices.Equal(summaries, []string{`{"project":"fixture-project"}`}) || !strings.Contains(a.Reason, "5-hour window 100% used") {
		t.Fatalf("Google status = %+v, usage = %+v, projects = %v", a, u, summaries)
	}
	if u.Windows[0].Kind != "session" || u.Windows[0].UsedPercent != 100 || u.Windows[2].Kind != "weekly" || u.Windows[2].Label != "Gemini Argon · Weekly" {
		t.Fatalf("shared windows = %+v", u.Windows)
	}
	availability := c.Availability(now)
	if len(availability) != 4 || !slices.Contains(a.ExcludedModels, "other-model") {
		t.Fatalf("third-party catalog IDs must stay excluded: %+v", availability)
	}
	for _, m := range availability {
		_, _, ok := c.Dispatch("google", "test-index", "antigravity", m.ID, false, now)
		if ok != (m.ID == "gemini-carbon-pro") || ok != (m.EligibleCount == 1) {
			t.Fatalf("Google route mismatch: %+v, dispatch=%v", m, ok)
		}
		if minutes := map[string]int{"gemini-argon-flash": 20, "gemini-carbon-pro": 30, "gemini-flash-high": 45}[m.ID]; minutes > 0 && (m.NextResetAt == nil || *m.NextResetAt != now.Add(time.Duration(minutes)*time.Minute).UnixMilli()) {
			t.Fatalf("model reset = %+v", m)
		}
	}
	p := c.History("google", 1)[0]
	if p.SessionUsed == nil || *p.SessionUsed != 100 || *p.SessionRst != now.Add(20*time.Minute).UnixMilli() || p.WeeklyUsed == nil || *p.WeeklyUsed != 70 || len(p.Scoped) != 1 || len(p.Windows) != 4 {
		t.Fatalf("Google history = %+v", p)
	}
	notices := ComputeResetWindows([]AccountStatus{a}, DefaultPolicySettings(), now)
	if len(notices) != 1 || notices[0].Label != "Gemini Carbon · 5-hour" || notices[0].MinutesUntil != 30 {
		t.Fatalf("Google shared notices = %+v", notices)
	}
	// A project change invalidates the 60-second reuse cache. Summary errors
	// other than throttling degrade to per-model evidence on that same host.
	status = 500
	credential = strings.Replace(credential, "fixture-project", "other-project", 1)
	now = now.Add(time.Second)
	a = quotaPass(t, c, false)
	if len(summaries) != 2 || summaries[1] != `{"project":"other-project"}` || a.Reused || len(a.Usage.Windows) != 3 || a.Usage.Windows[0].Kind != "model" || slices.Contains(a.ExcludedModels, models[0]) {
		t.Fatalf("project change = %+v, summaries=%v", a, summaries)
	}
	p = c.History("google", 1)[1]
	if p.WeeklyUsed != nil || p.SessionUsed != nil || len(p.Scoped) != 3 {
		t.Fatalf("per-model history = %+v", p)
	}
	credential = strings.Replace(credential, "other-project", "", 1)
	quotaPass(t, c, false)
	if len(summaries) != 2 {
		t.Fatal("projectless summary request")
	}
	status = 429
	credential = strings.Replace(credential, `"project_id":""`, `"project_id":"new-project"`, 1)
	a = quotaPass(t, c, false)
	if !a.RateLimited || a.State != StateUnknown || !slices.Equal(a.ExcludedModels, []string{"*"}) || len(summaries) != 3 {
		t.Fatalf("summary throttling = %+v", a)
	}
}

func TestQuotaCodexBankedResetMetadata(t *testing.T) {
	now := quotaNow
	credential := `{"name":"codex","provider":"codex","auth_index":"test-index","id_token":{"chatgpt_account_id":"workspace-a"}}`
	usage := string(quotaFixture(t, "codex-usage"))
	details := string(quotaFixture(t, "codex-resets"))
	var reads []string
	c := quotaController(t, &now, &credential, []string{"gpt-6-luna", "other"}, func(r quotaRequest) string {
		workspace := r.Header["Chatgpt-Account-Id"]
		if r.Method != "GET" || r.Header["OpenAI-Beta"] != "codex-1" || r.Header["Originator"] != "Codex Desktop" || !strings.Contains(credential, workspace) || workspace == "" || r.Data != "" {
			t.Fatalf("invalid Codex request: %+v", r)
		}
		switch r.URL {
		case codexUsageURL:
			return `{"status_code":200,"body":` + usage + `}`
		case codexCreditsURL:
			reads = append(reads, workspace)
			return fmt.Sprintf(`{"status_code":200,"body":%q}`, details)
		default:
			t.Fatalf("unexpected Codex request: %s", r.URL)
			return ""
		}
	})
	a := quotaPass(t, c, true)
	info := a.ResetCredits
	if a.State != StateCredits || info == nil || info.AvailableCount != 2 || info.NextCreditID != "earlier" || info.NextExpiresAt != "2030-04-01T12:05:00Z" || info.Error != "" || len(reads) != 1 {
		t.Fatalf("reset info = %+v, account = %+v", info, a)
	}
	now = now.Add(10 * time.Second)
	if a = quotaPass(t, c, false); !a.Reused || a.ResetCredits == nil || len(reads) != 1 || len(c.History("", 1)) != 1 {
		t.Fatalf("reuse = %+v", a)
	}
	now = now.Add(2 * time.Minute)
	if a = quotaPass(t, c, true); len(reads) != 1 || a.ResetCredits.CheckedAt != info.CheckedAt {
		t.Fatalf("details fetched too often: %+v", a.ResetCredits)
	}
	now = quotaNow.Add(5 * time.Minute)
	if stale := c.Snapshot().Accounts[0].ResetCredits; stale == nil || stale.Error == "" || stale.NextExpiresAt != "" || stale.NextCreditID != "" {
		t.Fatalf("stale deadline still advertised = %+v", stale)
	}
	a = quotaPass(t, c, true)
	if len(reads) != 2 || a.ResetCredits.AvailableCount != 1 || a.ResetCredits.NextCreditID != "later" {
		t.Fatalf("deadline refresh = %+v", a.ResetCredits)
	}
	credential = strings.Replace(credential, "workspace-a", "workspace-b", 1)
	details = `{"private-marker":`
	a = quotaPass(t, c, false)
	if len(reads) != 3 || reads[2] != "workspace-b" || a.State != StateCredits || a.Error != "" || a.ResetCredits == nil || a.ResetCredits.Error == "" ||
		strings.Contains(a.ResetCredits.Error, "private-marker") || a.ResetCredits.NextExpiresAt != "" || a.ResetCredits.NextCreditID != "" {
		t.Fatalf("workspace change with failed metadata = %+v, %+v", a, a.ResetCredits)
	}
	usage = strings.Replace(usage, `"applicable_available_count": 2`, `"applicable_available_count": 0`, 1)
	a = quotaPass(t, c, true)
	if a.Usage.BankedResets != 0 || a.ResetCredits == nil || a.ResetCredits.AvailableCount != 0 || a.ResetCredits.Error != "" || len(reads) != 3 {
		t.Fatalf("zero applicable count = %+v", a.ResetCredits)
	}
	if _, err := c.mgmt.ResetCredits(t.Context(), Credential{Provider: ProviderClaude, AuthIndex: "test-index"}, now); err == nil {
		t.Fatal("non-Codex credit request permitted")
	}
}

// Usage is read every three minutes and banked resets at most every ten. The page knows about
// them the whole time, also when the provider misses an answer.
func TestQuotaBankedResetsStayKnownBetweenReads(t *testing.T) {
	now := quotaNow
	credential := `{"name":"codex","provider":"codex","auth_index":"test-index"}`
	usage := string(quotaFixture(t, "codex-usage"))
	const details = `{"credits":[
		{"status":"available","reset_type":"codex_rate_limits","id":"first","expires_at":"2030-04-05T10:00:00Z"},
		{"status":"available","reset_type":"codex_rate_limits","id":"second","expires_at":"2030-04-09T10:00:00Z"}]}`
	down := false
	var asked []time.Duration
	c := quotaController(t, &now, &credential, []string{"gpt-6-luna"}, func(r quotaRequest) string {
		if r.URL == codexUsageURL {
			return `{"status_code":200,"body":` + usage + `}`
		}
		asked = append(asked, now.Sub(quotaNow))
		if down {
			return `{"status_code":503}`
		}
		return fmt.Sprintf(`{"status_code":200,"body":%q}`, details)
	})
	known := func() bool {
		info := c.Snapshot().Accounts[0].ResetCredits
		return info != nil && info.Error == "" && info.NextExpiresAt != ""
	}
	// Each check comes a little late, and somebody looks just before the next.
	run := func(checks int) (lost []time.Duration) {
		for range checks {
			quotaPass(t, c, true)
			for _, wait := range []time.Duration{0, 182 * time.Second} {
				now = now.Add(wait)
				if !known() {
					lost = append(lost, now.Sub(quotaNow))
				}
			}
		}
		return lost
	}
	if lost := run(12); lost != nil {
		t.Errorf("not confirmed after %v", lost)
	}
	for i := 1; i < len(asked); i++ {
		if asked[i]-asked[i-1] < resetCreditInterval {
			t.Errorf("asked after %s and again after %s", asked[i-1], asked[i])
		}
	}
	down = true
	last, before := asked[len(asked)-1], len(asked)
	lost := run(14)
	if len(lost) == 0 || lost[0]-last <= StaleUsageMaxAge {
		t.Errorf("last read after %s, lost after %v", last, lost)
	}
	if n := len(asked) - before; n < 3 || n > 5 {
		t.Errorf("asked %d times in 42 minutes without an answer", n)
	}
	// Another count is another set of resets.
	down = false
	now = now.Add(resetCreditInterval)
	quotaPass(t, c, true)
	if !known() {
		t.Fatal("did not recover")
	}
	down = true
	now = now.Add(3 * time.Minute)
	usage = strings.Replace(usage, `"applicable_available_count": 2`, `"applicable_available_count": 1`, 1)
	if quotaPass(t, c, true); known() {
		t.Error("kept the old expiry for a changed count")
	}
}

func TestQuotaFailureCannotBeReusedAsSuccess(t *testing.T) {
	for _, p := range []Provider{ProviderClaude, ProviderCodex, ProviderXAI} {
		t.Run(string(p), func(t *testing.T) {
			now := quotaNow
			credential := fmt.Sprintf(`{"name":"test","auth_index":"test-index","provider":%q}`, p)
			model := "fixture"
			reads := 0
			c := quotaController(t, &now, &credential, []string{model}, func(r quotaRequest) string {
				reads++
				if reads > 1 {
					return `{"status_code":200,"body":{}}`
				}
				switch r.URL {
				case claudeUsageURL:
					return `{"status_code":200,"body":` + string(quotaFixture(t, "claude-usage")) + `}`
				case codexUsageURL:
					return `{"status_code":200,"body":{"rate_limit":{"allowed":true}}}`
				case xaiBillingURL:
					return `{"status_code":200,"body":` + string(quotaFixture(t, "xai-monthly")) + `}`
				default:
					t.Fatalf("unexpected endpoint %s", r.URL)
					return ""
				}
			})
			a := quotaPass(t, c, true)
			if _, _, ok := c.Dispatch("test", "test-index", string(p), model, false, now); !ok {
				t.Fatalf("fresh account not eligible: %+v", a)
			}
			if _, _, ok := c.Dispatch("test", "test-index", string(p), model, false, now.Add(StaleUsageMaxAge+time.Second)); ok {
				t.Fatal("stale dispatch")
			}
			for _, force := range []bool{true, false} {
				now = now.Add(time.Second)
				a = quotaPass(t, c, force)
				_, _, ok := c.Dispatch("test", "test-index", string(p), model, false, now)
				if blocked, _ := c.CreditPreserveBlocked(model, now); blocked != (p == ProviderCodex) {
					t.Fatalf("unconfirmed %s credit protection = %t", p, blocked)
				}
				if a.Error == "" || a.State != StateUnknown || ok || !a.Reused || a.Usage == nil || a.ResetCredits != nil || reads != 2 ||
					len(c.History("", 1)) != 1 || c.Availability(now)[0].State != "unknown" || len(ComputeResetWindows([]AccountStatus{a}, DefaultPolicySettings(), now)) != 0 {
					t.Fatalf("failed poll or pause granted a route: %+v", a)
				}
			}
		})
	}
}

func TestQuotaUnknownPolicyAndFreshness(t *testing.T) {
	now := quotaNow
	u, err := ParseCodexUsage(quotaFixture(t, "codex-usage"))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{now.Add(-StaleUsageMaxAge - time.Second), now.Add(time.Second)} {
		in := AccountInput{Name: "test", Provider: ProviderCodex, Models: []string{"gpt-6-luna", "other"}, Usage: u, UsageAt: &at, Applied: &AppliedPolicy{ExcludedModels: []string{"gpt-6-luna"}}}
		d := Decide([]AccountInput{in}, DefaultPolicySettings(), now)
		pin := Override{Kind: OverridePin, Account: "test", Provider: ProviderCodex, AllowCredits: true}
		got := ApplyOverrides(d, []Override{pin}, now)[0]
		if got.State != StateUnknown || !slices.Equal(got.ExcludedModels, in.Models) {
			t.Fatalf("unknown allowance relaxed policy: %+v", got)
		}
		in.ModelsError = "catalog unavailable"
		if got := Decide([]AccountInput{in}, DefaultPolicySettings(), now)[0]; !slices.Equal(got.ExcludedModels, []string{"*"}) {
			t.Fatalf("unconfirmed catalog = %+v", got)
		}
	}
}

func TestQuotaStaleCredentialListAndBillingPeriod(t *testing.T) {
	now := quotaNow
	credential := `{"name":"xai","provider":"xai","auth_index":"test-index"}`
	c := quotaController(t, &now, &credential, []string{"grok"}, func(r quotaRequest) string {
		return `{"status_code":200,"body":` + string(quotaFixture(t, "xai-monthly")) + `}`
	})
	ready := quotaPass(t, c, true)
	if ready.State != StateReady {
		t.Fatalf("monthly account = %+v", ready)
	}
	validCredential := credential
	credential += "," + credential
	if err := c.RunPass(t.Context(), true); err == nil {
		t.Fatal("accepted duplicate credential")
	}
	if _, _, ok := c.Dispatch("xai", "test-index", "xai", "grok", false, now); ok || !c.Snapshot().Accounts[0].Stale {
		t.Fatal("failed catalog refresh left a live route")
	}
	credential = validCredential
	for _, at := range []time.Time{quotaNow.Add(-32 * 24 * time.Hour), quotaNow.Add(time.Hour)} {
		now = at
		if a := quotaPass(t, c, true); a.State != StateUnknown || a.Error == "" || !slices.Equal(a.ExcludedModels, []string{"*"}) {
			t.Fatalf("inactive billing period was eligible: %+v", a)
		}
	}
}

func TestQuotaGoogleRanksSharedHeadroomAndNeverGrantsFromSummary(t *testing.T) {
	now := quotaNow
	var inputs []AccountInput
	for _, name := range []string{"busy", "roomy", "spent"} {
		u, err := ParseAntigravityUsage(quotaFixture(t, "google-models"))
		if err != nil {
			t.Fatal(err)
		}
		u.Windows = parseAntigravityAllowances([]byte(`{"buckets":[{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.05,"resetTime":"2030-04-01T13:00:00Z"}]}`))
		if name != "busy" {
			u.Windows[0].UsedPercent = 25
		}
		if name == "spent" {
			u.Scoped = u.Scoped[2:]
		}
		inputs = append(inputs, AccountInput{Name: name, Provider: ProviderAntigravity, Models: u.SupportedModels, Usage: u, UsageAt: &now})
	}
	d := Decide(inputs, DefaultPolicySettings(), now)
	if d[0].Name != "roomy" || d[1].Name != "busy" || !strings.Contains(d[1].Reason, "95% used") || d[2].State != StateExhausted || len(d[2].ExcludedModels) != 3 {
		t.Fatalf("shared window overrode per-model evidence: %+v", d)
	}
}

func TestCancelledPassDoesNotBackOffAccounts(t *testing.T) {
	now := quotaNow
	cred := `{"name":"test","provider":"codex","auth_index":"test-index"}`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	ctrl := quotaController(t, &now, &cred, []string{"gpt-test"}, func(quotaRequest) string {
		reads++
		if reads == 1 {
			cancel()
			return `{"status_code":503}`
		}
		return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}}`
	})
	if err := ctrl.RunPass(ctx, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled pass: %v", err)
	}
	if got := quotaPass(t, ctrl, true); reads != 2 || got.PausedUntil != nil || got.Usage == nil {
		t.Fatalf("artificial pause after cancellation: %+v", got)
	}
}

func TestQuotaSharedBucketKeepsEachWindow(t *testing.T) {
	const session = `{"bucketId":"gemini-argon-shared","window":"5h","remainingFraction":0,"resetTime":"2030-04-01T12:20:00Z"}`
	const weekly = `{"bucketId":"gemini-argon-shared","window":"weekly","remainingFraction":0.8,"resetTime":"2030-04-06T13:00:00Z"}`
	for _, buckets := range []string{session + "," + weekly, weekly + "," + session} {
		windows := parseAntigravityAllowances([]byte(`{"buckets":[` + buckets + `]}`))
		u := &Usage{Scoped: []ScopedLimit{{Model: "gemini-argon-flash"}}, Windows: windows}
		ok, _ := geminiAllowance(u, "gemini-argon-flash", quotaNow.UnixMilli())
		if ok || len(windows) != 2 || windows[0].Kind != "session" || windows[1].Kind != "weekly" {
			t.Errorf("shared allowance: eligible=%v windows=%+v", ok, windows)
		}
	}
}

func TestQuotaRepeatedWindowRetainsConservativeEvidence(t *testing.T) {
	const full = `{"bucketId":"gemini-argon-5h","window":"5h","remainingFraction":0,"resetTime":"2030-04-01T12:40:00Z"}`
	const earlier = `{"bucketId":"gemini-argon-5h","window":"5h","remainingFraction":0.9,"resetTime":"2030-04-01T12:20:00Z"}`
	for _, pair := range [][2]string{{full, earlier}, {earlier, full}} {
		raw := fmt.Sprintf(`{"groups":[{"buckets":[%s]},{"buckets":[%s]}]}`, pair[0], pair[1])
		windows := parseAntigravityAllowances([]byte(raw))
		if len(windows) != 1 || windows[0].UsedPercent != 100 || windows[0].ResetsAt == nil || *windows[0].ResetsAt != quotaNow.Add(20*time.Minute).UnixMilli() {
			t.Errorf("expected the strictest shared limit and earliest recheck: %+v", windows)
		}
	}
}

func TestGoogleUsageRetryAfterStartsAtReceipt(t *testing.T) {
	for _, status := range []int{429, 502, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			now := quotaNow
			credential := `{"name":"google","provider":"antigravity","auth_index":"test-index"}`
			reads := 0
			fixture := quotaController(t, &now, &credential, []string{"gemini-flash"}, func(quotaRequest) string {
				reads++
				now = now.Add(12345 * time.Millisecond)
				return fmt.Sprintf(`{"status_code":%d,"header":{"retry-after":["720"]}}`, status)
			})
			dir := t.TempDir()
			restart := func() *Controller {
				c := NewController(fixture.mgmt, DefaultPolicySettings(), dir, false, nil, fixture.nowFn)
				c.EnableEmbeddedDispatch()
				return c
			}
			got := quotaPass(t, restart(), true)
			until := now.Add(12 * time.Minute)
			if reads != 1 || got.RateLimited != (status == 429) || got.PausedUntil == nil || *got.PausedUntil != until.Format(time.RFC3339Nano) {
				t.Fatalf("wrong backoff or second host contacted: reads=%d %+v", reads, got)
			}
			now = until.Add(-time.Millisecond)
			c := restart()
			quotaPass(t, c, true)
			if reads != 1 {
				t.Fatal("early retry after restart")
			}
			now = until
			quotaPass(t, c, true)
			if reads != 2 {
				t.Fatal("missed retry at deadline")
			}
		})
	}
}

func TestRunPassSerializesPerProvider(t *testing.T) {
	now := quotaNow
	creds := strings.Join([]string{
		`{"name":"ag-1.json","provider":"antigravity","auth_index":"ag-1"}`,
		`{"name":"codex-1.json","provider":"codex","auth_index":"cx-1"}`,
		`{"name":"ag-2.json","provider":"antigravity","auth_index":"ag-2"}`,
		`{"name":"codex-2.json","provider":"codex","auth_index":"cx-2"}`,
		`{"name":"ag-3.json","provider":"antigravity","auth_index":"ag-3"}`,
	}, ",")

	var mu sync.Mutex
	inFlightByProv := map[string]int{}
	maxByProv := map[string]int{}
	totalInFlight, maxTotal := 0, 0
	var provEntered sync.WaitGroup
	provEntered.Add(2)
	var agOnce, cxOnce sync.Once
	barrierReady := make(chan struct{})
	go func() {
		provEntered.Wait()
		close(barrierReady)
	}()

	newMultiCtrl := func(credList string, onCall func(quotaRequest) string) *Controller {
		tr := quotaTransport(func(r *http.Request) string {
			switch r.Method + " " + r.URL.Path {
			case "GET /v8/management/credentials":
				return `{"files":[` + credList + `]}`
			case "GET /v8/management/credentials/models":
				return `{"models":[{"id":"gpt-test"},{"id":"gemini-flash"}]}`
			case "POST /v8/management/requests/api-call":
				var req quotaRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return `{"status_code":500}`
				}
				return onCall(req)
			default:
				return `{}`
			}
		})
		mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: tr})
		c := NewController(mgmt, DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
		c.EnableEmbeddedDispatch()
		return c
	}

	ctrl := newMultiCtrl(creds, func(req quotaRequest) string {
		prov := "codex"
		if strings.HasPrefix(req.AuthIndex, "ag-") {
			prov = "antigravity"
		}
		mu.Lock()
		inFlightByProv[prov]++
		if inFlightByProv[prov] > maxByProv[prov] {
			maxByProv[prov] = inFlightByProv[prov]
		}
		totalInFlight++
		if totalInFlight > maxTotal {
			maxTotal = totalInFlight
		}
		mu.Unlock()

		if prov == "antigravity" {
			agOnce.Do(func() { provEntered.Done() })
		} else {
			cxOnce.Do(func() { provEntered.Done() })
		}
		select {
		case <-barrierReady:
		case <-time.After(2 * time.Second):
		}
		time.Sleep(5 * time.Millisecond)

		mu.Lock()
		inFlightByProv[prov]--
		totalInFlight--
		mu.Unlock()

		if req.AuthIndex == "ag-2" {
			return `{"status_code":429,"header":{"retry-after":["600"]}}`
		}
		if prov == "antigravity" {
			return `{"status_code":200,"body":{"models":{"gemini-flash":{"quotaInfo":{"remainingFraction":0.7,"resetTime":"2030-04-06T12:00:00Z"}}}}}`
		}
		return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":20,"reset_at":1901534400,"limit_window_seconds":18000}}}}`
	})

	if err := ctrl.RunPass(t.Context(), true); err != nil {
		t.Fatalf("RunPass: %v", err)
	}
	if maxByProv["antigravity"] != 1 || maxByProv["codex"] != 1 {
		t.Fatalf("expected strict per-provider serialization, got max in-flight %v", maxByProv)
	}
	if maxTotal < 2 {
		t.Fatalf("expected distinct providers to fetch concurrently, got maxTotal=%d", maxTotal)
	}
	snap := ctrl.Snapshot()
	if len(snap.Accounts) != 5 {
		t.Fatalf("got %d accounts, want 5", len(snap.Accounts))
	}
	var ag2 *AccountStatus
	for i := range snap.Accounts {
		if snap.Accounts[i].Name == "ag-2.json" {
			ag2 = &snap.Accounts[i]
		}
	}
	if ag2 == nil || !ag2.RateLimited || ag2.PausedUntil == nil {
		t.Fatalf("expected ag-2 429 backoff, got %+v", ag2)
	}

	// Verify mid-pass membership changes abort remaining fetches without overwriting snapshot.
	midCreds := strings.Join([]string{
		`{"name":"ag-1.json","provider":"antigravity","auth_index":"ag-1"}`,
		`{"name":"ag-2.json","provider":"antigravity","auth_index":"ag-2"}`,
		`{"name":"codex-1.json","provider":"codex","auth_index":"cx-1"}`,
	}, ",")
	var calls int
	var callMu sync.Mutex
	var midCtrl *Controller
	midCtrl = newMultiCtrl(midCreds, func(req quotaRequest) string {
		callMu.Lock()
		calls++
		if calls == 1 {
			midCtrl.mu.Lock()
			midCtrl.membershipRev++
			midCtrl.mu.Unlock()
		}
		callMu.Unlock()
		return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"reset_at":1901534400,"limit_window_seconds":18000}}}}`
	})
	if err := midCtrl.RunPass(t.Context(), true); err != nil {
		t.Fatalf("membership-aborted RunPass returned error: %v", err)
	}
	if len(midCtrl.Snapshot().Accounts) != 0 {
		t.Fatalf("expected aborted pass to leave snapshot untouched, got %d accounts", len(midCtrl.Snapshot().Accounts))
	}
}

func TestNewManagementClientTransportDefaultsAndPreservation(t *testing.T) {
	defOrig := 0
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		defOrig = base.MaxIdleConnsPerHost
	}

	mDefault := NewManagementClient("http://127.0.0.1:18317", "k", nil)
	tr, ok := mDefault.client.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected cloned *http.Transport for nil httpClient, got %T", mDefault.client.Transport)
	}
	if tr.MaxIdleConnsPerHost < 8 {
		t.Fatalf("expected MaxIdleConnsPerHost >= 8 on default transport, got %d", tr.MaxIdleConnsPerHost)
	}
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil && base.MaxIdleConnsPerHost != defOrig {
		t.Fatalf("http.DefaultTransport mutated: got %d, want %d", base.MaxIdleConnsPerHost, defOrig)
	}

	explicitTr := &http.Transport{MaxIdleConnsPerHost: 1}
	explicitClient := &http.Client{Transport: explicitTr}
	mExplicit := NewManagementClient("http://127.0.0.1:18317", "k", explicitClient)
	if mExplicit.client.Transport != explicitTr {
		t.Fatalf("expected explicit transport to be preserved")
	}
	if explicitTr.MaxIdleConnsPerHost != 1 {
		t.Fatalf("explicit transport MaxIdleConnsPerHost mutated: got %d, want 1", explicitTr.MaxIdleConnsPerHost)
	}
}

func TestMembershipChangeDuringModelReadKeepsOtherBackoff(t *testing.T) {
	// A finishes with a 429 before B is archived during its model lookup.
	// The follow-up pass must honor A's retry time without publishing the
	// interrupted pass or making another provider request for B.
	now := quotaNow
	var c *Controller
	var calls []string
	archived := false
	tr := quotaTransport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/v8/management/credentials":
			return fmt.Sprintf(`{"files":[{"name":"a.json","provider":"codex","auth_index":"a"},{"name":"b.json","provider":"codex","auth_index":"b","disabled":%t}]}`, archived)
		case "/v8/management/credentials/models":
			if r.URL.Query().Get("name") == "b.json" {
				c.mu.Lock()
				archived = true
				c.membershipRev++
				c.mu.Unlock()
			}
			return `{"models":[{"id":"gpt-test"}]}`
		case "/v8/management/requests/api-call":
			var req quotaRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			calls = append(calls, req.AuthIndex)
			return `{"status_code":429,"header":{"Retry-After":["901"]}}`
		default:
			t.Fatalf("unexpected fixture path %s", r.URL.Path)
			return ""
		}
	})
	mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: tr})
	c = NewController(mgmt, DefaultPolicySettings(), "", false, nil, func() time.Time { return now })
	c.EnableEmbeddedDispatch()
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if !archived || len(c.Snapshot().Accounts) != 0 {
		t.Fatal("interrupted pass published stale membership")
	}
	if !slices.Equal(calls, []string{"a"}) {
		t.Errorf("usage dispatched after membership change: %v", calls)
	}
	now = now.Add(15 * time.Minute)
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"a"}) {
		t.Errorf("received backoff lost before deadline: %v", calls)
	}
	now = now.Add(time.Second)
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{"a", "a"}) {
		t.Errorf("unexpected calls after deadline: %v", calls)
	}
}

func TestMembershipChangeDuringUsageSkipsResetRead(t *testing.T) {
	now := quotaNow
	credential := `{"name":"codex","provider":"codex","auth_index":"test-index"}`
	usage := string(quotaFixture(t, "codex-usage"))
	var c *Controller
	calls := 0
	c = quotaController(t, &now, &credential, []string{"gpt-test"}, func(req quotaRequest) string {
		calls++
		if req.URL != codexUsageURL {
			t.Error("started a reset credit read after membership changed")
			return `{"status_code":500}`
		}
		c.mu.Lock()
		c.membershipRev++
		c.mu.Unlock()
		return `{"status_code":200,"body":` + usage + `}`
	})
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(c.Snapshot().Accounts) != 0 {
		t.Fatalf("unexpected work after membership changed: %d calls", calls)
	}
}
