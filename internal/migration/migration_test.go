//go:build unix

package migration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, dir, name, raw string) {
	t.Helper()
	check(t, os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600))
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	check(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		check(t, err)
		if entry.IsDir() {
			if info.Mode().Perm() != 0700 {
				t.Fatal("directory is not owner only")
			}
			return nil
		}
		if info.Mode().Perm() != 0600 || !info.Mode().IsRegular() {
			t.Fatal("state must be private and regular")
		}
		raw, err := os.ReadFile(path)
		check(t, err)
		name, err := filepath.Rel(dir, path)
		check(t, err)
		out[name] = string(raw)
		return nil
	}))
	return out
}

var instant = time.Date(2025, 5, 8, 12, 0, 0, 0, time.UTC)

const (
	clients = `{"version":3,"maxConcurrent":4,"interactiveReserved":1,"clients":{
	"personal":{"allowedModels":null,"credits":"preserve","maxConcurrent":2,"requestsPerDay":9,"tokensPerDay":1000,"maxOutputTokens":128},
	"app":{"allowedModels":["gpt-test","gemini-test","grok-test"],"credits":"inherit","maxConcurrent":1,"requestsPerDay":3,"tokensPerDay":null,"maxOutputTokens":null},
	"tool":{"allowedModels":[],"credits":"preserve","maxConcurrent":null,"requestsPerDay":null,"tokensPerDay":null,"maxOutputTokens":null},
	"worker":{"allowedModels":["gpt-test"],"credits":"preserve","maxConcurrent":null,"requestsPerDay":null,"tokensPerDay":null,"maxOutputTokens":null},
	"ci":{"allowedModels":["claude-sonnet-5-5"],"credits":"preserve","maxConcurrent":null,"requestsPerDay":null,"tokensPerDay":null,"maxOutputTokens":null}
}}`
	ledger = `{"version":3,"day":"2025-05-08","updatedAt":"2025-05-08T11:59:59.123Z","recoveredReservations":2,"clients":{
	"personal":{"requests":4,"tokens":800,"active":1},"app":{"requests":3,"tokens":57,"active":0},
	"tool":{"requests":0,"tokens":0,"active":0},"worker":{"requests":0,"tokens":0,"active":0},"ci":{"requests":0,"tokens":0,"active":0}
}}`
	account = `{"type":"codex","access_token":"synthetic-private-marker","plan_type":"free","websockets":true}`
)

func fixture(t *testing.T) Options {
	t.Helper()
	root := t.TempDir()
	opts := Options{Source: filepath.Join(root, "snapshot"), Stage: filepath.Join(root, "stage"),
		Accounts: filepath.Join(root, "exports"), PersonalClient: "personal"}
	check(t, os.Mkdir(opts.Source, 0700))
	check(t, os.Mkdir(opts.Accounts, 0700))
	put(t, opts.Source, "controller.json", `{"intervalSeconds":90,"notify":false,"dryRun":false,"codexCreditModels":[],"resetWindowAlerts":false,"resetWindowMinutes":42,"resetMinRemainingPercent":12}`)
	put(t, opts.Source, "clients.json", clients)
	put(t, opts.Source, "native-resource-ledger.json", ledger)
	put(t, opts.Source, "account-metadata.json", `{"version":1,"accounts":{"sample.json":{"label":"Test plan","enrollment":{"kind":"added","at":"2025-05-07T11:30:00Z","websockets":"enabled"}}},"watches":[{"model":"gpt-test","createdAt":"2025-05-08T11:00:00Z"}]}`)
	put(t, opts.Source, "limits-history.json", fmt.Sprintf(`[
	{"account":"sample.json","provider":"codex","at":%d,"session":{"usedPercent":12.5,"resetsAt":%d},"weekly":{"usedPercent":0,"resetsAt":null},"credits":0,"scoped":[]},
	{"account":"second.json","provider":"antigravity","at":%d,"session":null,"weekly":null,"credits":null,"scoped":[{"model":"gemini-test","usedPercent":100,"resetsAt":null}]},
	{"account":"sample.json","provider":"codex","at":%d,"session":null,"weekly":null,"credits":20,"scoped":[]}
]`, instant.Add(-time.Minute).UnixMilli(), instant.Add(time.Hour).UnixMilli(), instant.Add(-time.Hour).UnixMilli(), instant.Add(-8*24*time.Hour).UnixMilli()))
	put(t, opts.Source, "status.json", `{"updatedAt":"2025-05-08T11:59:00Z","dryRun":false,"codexCreditModels":[],"nextCheckAt":"2025-05-08T12:00:30Z","lastError":null,"accounts":[
	{"name":"sample.json","provider":"codex","state":"signed-out","priority":-20,"excludedModels":["*"],"reason":"unavailable","usage":null,"usageAt":null,"error":"synthetic-private-marker","models":["gpt-test"],"applied":{"priority":1,"excludedModels":[]},"usageFailures":3,"usageAttemptAt":"2025-05-08T11:59:00Z","usagePausedUntil":"2025-05-08T12:10:00Z"}
]}`)
	put(t, opts.Source, "controller-applied.json", `{"sample.json":{"priority":-20,"excludedModels":["*"]}}`)
	put(t, opts.Source, "overrides.json", `[{"kind":"pause","account":"sample.json","provider":"codex","since":"2025-05-08T11:00:00Z","until":"2025-05-08T13:00:00Z"},{"kind":"pin","account":"second.json","provider":"antigravity","until":"2025-05-08T10:00:00Z"}]`)
	put(t, opts.Source, "native-requests.json", "unsupported synthetic-private-marker")
	put(t, opts.Accounts, "sample.json", account)
	return opts
}

// A synthetic in-memory transport exercises a real controller pass. There is
// no listener, OAuth request, API call or dependency on a running daemon.
type onlyCatalog struct{}

func (onlyCatalog) RoundTrip(r *http.Request) (*http.Response, error) {
	var data string
	switch r.URL.Path {
	case "/v8/management/credentials":
		data = `{"files":[{"name":"sample.json","provider":"codex","auth_index":"test"}]}`
	case "/v8/management/credentials/models":
		data = `{"models":[{"id":"gpt-test"}]}`
	default:
		panic("backoff lost or unexpected write")
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
}

func TestStageRestartAndRollback(t *testing.T) {
	opts := fixture(t)
	source, exports := readTree(t, opts.Source), readTree(t, opts.Accounts)
	dry := opts
	dry.Stage = ""
	r, err := run(dry, instant)
	check(t, err)
	if r.Staged || r.SourceFiles != 8 || r.Ignored != 1 || r.History != 2 || r.Expired != 1 || r.Labels != 1 ||
		r.Accounts != 1 || r.Active != 1 || r.Clients != 5 || r.Counters != 5 || r.Backoffs != 1 || r.Applied != 1 || r.Overrides != 1 {
		t.Fatal("unexpected plan", r)
	}
	if _, err := os.Stat(opts.Stage); !os.IsNotExist(err) {
		t.Fatal("dry run wrote output")
	}
	r.Staged = true
	result, err := run(opts, instant)
	check(t, err)
	if !reflect.DeepEqual(r, result) {
		t.Fatal("dry run diverges from stage")
	}
	report, err := json.Marshal(result)
	check(t, err)
	for _, secret := range []string{"synthetic-private-marker", "sample.json", "Test plan", opts.Source, "gpt-test"} {
		if bytes.Contains(report, []byte(secret)) {
			t.Fatal("report includes an input value")
		}
	}
	files := readTree(t, opts.Stage)
	for name, raw := range files {
		if name != "accounts/sample.json" && strings.Contains(raw, "synthetic-private-marker") {
			t.Fatal("private data leaked outside the account export")
		}
	}
	if files["accounts/sample.json"] != account || files["state/status.json"] != "" {
		t.Fatal("unexpected account copy or restored stale authorization")
	}
	fc, err := config.LoadFile(filepath.Join(opts.Stage, "config.yaml"))
	check(t, err)
	up := fc.Upstreams["pool"]
	if fc.Listeners.Local.MaxBodyBytes != 32<<20 {
		t.Fatal("staged gateway must accept large Responses histories like the subscription starter")
	}
	if !up.Embedded || up.AuthDir != filepath.Join(fc.StateDir, "accounts") || !fc.Listeners.Local.RequireAuth ||
		fc.Listeners.Local.DefaultClient != "" || up.PoolController.CreditModels == nil || len(*up.PoolController.CreditModels) != 0 ||
		!up.PoolController.RequireClaudeExtraUsageDisabled() || up.PoolController.ResetWindowAlerts() {
		t.Fatal("gateway or credit safeguards lost")
	}
	store := sdkauth.NewFileTokenStore()
	store.SetBaseDir(up.AuthDir)
	accounts, err := store.List(t.Context())
	check(t, err)
	if len(accounts) != 1 || accounts[0].Provider != "codex" || accounts[0].FileName != "sample.json" {
		t.Fatal("the SDK cannot load the account")
	}
	now := func() time.Time { return instant }
	mgmt := pool.NewManagementClient("http://unused.invalid", "", &http.Client{Transport: onlyCatalog{}})
	ctrl := pool.NewController(mgmt, pool.DefaultPolicySettings(), fc.StateDir, false, nil, now)
	ctrl.EnableEmbeddedDispatch()
	check(t, ctrl.RunPass(t.Context(), false))
	s := ctrl.Snapshot()
	if len(s.Accounts) != 1 || s.Accounts[0].DisplayName != "Test plan" || !s.Accounts[0].LoginRejected ||
		s.Accounts[0].PausedUntil == nil || *s.Accounts[0].PausedUntil != "2025-05-08T12:10:00Z" ||
		s.Accounts[0].Applied == nil || s.Accounts[0].Applied.Priority != -20 {
		t.Fatal("controller dropped saved metadata, backoff or applied state")
	}
	if s.Settings.IntervalSeconds != 90 || s.Settings.ResetWindowMinutes != 42 || s.Settings.ResetMinRemainingPercent != 12 ||
		s.Settings.ResetWindowAlerts || !s.Settings.ClaudeRequireExtraUsageDisabled || len(s.Settings.CodexCreditModels) != 0 {
		t.Fatal("controller settings lost")
	}
	// After the first pass a status file also exists. Reopening the embedded
	// engine must still honor the migrated pause without a usage request.
	ctrl = pool.NewController(mgmt, pool.DefaultPolicySettings(), fc.StateDir, false, nil, now)
	ctrl.EnableEmbeddedDispatch()
	check(t, ctrl.RunPass(t.Context(), true))
	if got := ctrl.Snapshot().Accounts[0]; !got.LoginRejected || got.PausedUntil == nil {
		t.Fatal("second startup lost the migrated pause")
	}
	if w, o := ctrl.Watches(), ctrl.Overrides(); len(w) != 1 || w[0].Model != "gpt-test" || len(o) != 1 || o[0].Kind != pool.OverridePause {
		t.Fatal("manual rules or watches lost")
	}
	h := ctrl.History("", 168)
	if len(h) != 2 || len(h[0].Scoped) != 1 || h[0].Scoped[0].UsedPercent != 100 || h[0].CreditBal != nil ||
		*h[1].SessionUsed != 12.5 || *h[1].SessionRst != instant.Add(time.Hour).UnixMilli() || *h[1].WeeklyUsed != 0 ||
		h[1].WeeklyRst != nil || *h[1].CreditBal != 0 {
		t.Fatal("history changed")
	}
	load := func() *policy.Manager {
		m, err := policy.NewManager(t.Context(), fc, now)
		check(t, err)
		return m
	}
	m := load()
	saved, _, recovered := m.Snapshot()
	if m.HasAuthClients() || m.DefaultClient() != nil || saved.InteractiveReserved != 1 || saved.MaxConcurrent != 4 ||
		recovered.RecoveredReservations != 3 || recovered.Clients["personal"] != (policy.ClientCounter{Requests: 4, Tokens: 800}) {
		t.Fatal("initial recovery failed")
	}
	person, _ := m.CurrentClient("personal")
	app, _ := m.CurrentClient("app")
	ci, _ := m.CurrentClient("ci")
	disabled, _ := m.CurrentClient("tool")
	if !person.Interactive || person.Credits != "preserve" || person.AllowedModels != nil || person.MaxOutputTokens != 128 ||
		disabled.AllowedModels == nil || len(*disabled.AllowedModels) != 0 || app.AllowsRoute("messages") || ci.AllowsRoute("responses") ||
		!ci.AllowsRoute("messages") || app.AllowWebSockets || app.Interactive {
		t.Fatal("client controls changed")
	}
	if model, refusal := app.ValidateModel("gemini-test"); refusal != nil || model != "antigravity/gemini-test" {
		t.Fatal("provider constraint lost")
	}
	if _, refusal := m.Admit(app, 1); refusal == nil || refusal.Reason != "requests" {
		t.Fatal("spent request budget reset")
	}
	if _, refusal := m.Admit(person, 201); refusal == nil || refusal.Reason != "tokens" {
		t.Fatal("spent token budget reset")
	}
	// Simulate interruption after a Conduit reservation and before settlement.
	if _, refusal := m.Admit(person, 200); refusal != nil {
		t.Fatal(refusal)
	}
	for range 2 {
		m = load()
		_, _, counters := m.Snapshot()
		if counters.RecoveredReservations != 4 || counters.Clients["personal"] != (policy.ClientCounter{Requests: 5, Tokens: 1000}) {
			t.Fatal("lost or double-counted an interrupted hold")
		}
	}
	// Roll back a rehearsal before any real traffic. Discard the isolated
	// candidate and re-open the unchanged source for a second conversion.
	check(t, os.RemoveAll(opts.Stage))
	if !reflect.DeepEqual(source, readTree(t, opts.Source)) || !reflect.DeepEqual(exports, readTree(t, opts.Accounts)) {
		t.Fatal("source or export changed during rehearsal")
	}
	again, err := run(opts, instant)
	check(t, err)
	if !reflect.DeepEqual(again, result) || !reflect.DeepEqual(files, readTree(t, opts.Stage)) {
		t.Fatal("rollback did not reproduce original staged state")
	}
}
