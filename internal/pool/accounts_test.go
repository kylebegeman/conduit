package pool

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type archiveFixture struct {
	disabled, failStatus, loseReply bool
	failConfirmation, runtimeOnly   bool
	google, delayCatalog, limited   bool
	index, project                  string
	reads, statusWrites             int
	onRead                          func()
	patches                         []CredentialPatch
}

func (f *archiveFixture) controller(t *testing.T, dir string, embedded bool) *Controller {
	t.Helper()
	transport := quotaTransport(func(r *http.Request) string {
		switch r.Method + " " + r.URL.Path {
		case "GET /v8/management/credentials":
			if f.failConfirmation && f.statusWrites > 0 {
				return ""
			}
			provider := ProviderCodex
			if f.google {
				provider = ProviderAntigravity
			}
			return fmt.Sprintf(`{"files":[{"name":"work.json","provider":%q,"email":"one@example.test","auth_index":%q,"disabled":%t,"project_id":%q,"runtime_only":%t},{"name":"hold.json","provider":"codex","auth_index":"other","disabled":true}]}`, provider, f.index, f.disabled, f.project, f.runtimeOnly)
		case "GET /v8/management/oauth/auth-url":
			return `{"status":"ok","url":"https://example.test/?state=again","state":"again"}`
		case "GET /v8/management/oauth/status":
			return `{"status":"ok","account":"work.json"}`
		case "GET /v8/management/credentials/models":
			if f.disabled || r.URL.Query().Get("name") != "work.json" {
				t.Fatal("fetched a disabled catalog")
			}
			if n := len(f.patches); f.delayCatalog || n > 0 && slices.Contains(*f.patches[n-1].ExcludedModels, "*") {
				return `{"models":[]}`
			}
			if f.google {
				return `{"models":[{"id":"gemini-argon-flash"},{"id":"gemini-flash-high"}]}`
			}
			return `{"models":[{"id":"gpt-test"}]}`
		case "POST /v8/management/requests/api-call":
			if f.disabled {
				t.Fatal("read usage while archived")
			}
			f.reads++
			if f.onRead != nil {
				f.onRead()
			}
			if f.limited {
				return `{"status_code":429}`
			}
			if f.google {
				return fmt.Sprintf(`{"status_code":200,"body":%s}`, quotaFixture(t, "google-models"))
			}
			return `{"status_code":200,"body":{"rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}}`
		case "PATCH /v8/management/credentials/fields":
			var patch CredentialPatch
			if embedded || json.NewDecoder(r.Body).Decode(&patch) != nil || patch.Name != "work.json" {
				t.Fatal("unexpected policy write")
			}
			f.patches = append(f.patches, patch)
			return `{"status":"ok"}`
		case "PATCH /v8/management/credentials/status":
			var change struct {
				Name      string
				AuthIndex string `json:"auth_index"`
				Disabled  *bool
			}
			if json.NewDecoder(r.Body).Decode(&change) != nil || change.Name != "work.json" || change.AuthIndex != f.index || change.Disabled == nil || *change.Disabled == f.disabled {
				t.Fatal("status change did not target the exact stored credential")
			}
			f.statusWrites++
			if f.failStatus {
				return `{"error":"sensitive failure"}`
			}
			f.disabled = *change.Disabled
			if f.loseReply {
				return ""
			}
			return fmt.Sprintf(`{"status":"ok","disabled":%t}`, f.disabled)
		default:
			t.Fatalf("unexpected management request %s %s", r.Method, r.URL.Path)
			return ""
		}
	})
	m := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: transport})
	c := NewController(m, DefaultPolicySettings(), dir, false, nil, func() time.Time { return quotaNow })
	if embedded {
		c.EnableEmbeddedDispatch()
	}
	return c
}

func TestArchivePreservesProviderBackoff(t *testing.T) {
	dir := t.TempDir()
	f := archiveFixture{index: "work-index", limited: true}
	c := f.controller(t, dir, true)
	before := quotaPass(t, c, true)
	if !before.RateLimited || before.PausedUntil == nil {
		t.Fatal("expected a provider backoff")
	}
	if _, err := c.SetArchived(t.Context(), "work", true); err != nil {
		t.Fatal(err)
	}
	c = f.controller(t, dir, true)
	if code, _, err := c.RecheckAccount("work"); code != 404 || err == nil {
		t.Fatal("an archived sign-in accepted a recheck")
	}
	if _, err := c.SetArchived(t.Context(), "work", false); err != nil {
		t.Fatal(err)
	}
	f.limited = false
	after := quotaPass(t, c, true)
	if !after.RateLimited || after.PausedUntil == nil || *before.PausedUntil != *after.PausedUntil || f.reads != 1 {
		t.Fatalf("restoring bypassed a provider backoff: %+v", after)
	}
}

// The engine keeps an archived account switched off through a new sign-in. Whoever signs in
// again wants to use it.
func TestSigningInBringsAnArchivedAccountBack(t *testing.T) {
	f := archiveFixture{index: "work-index"}
	c := f.controller(t, t.TempDir(), true)
	quotaPass(t, c, true)
	if _, err := c.SetArchived(t.Context(), "work", true); err != nil || !f.disabled {
		t.Fatalf("archive: %v", err)
	}
	state := startOAuth(t, c.mgmt, ProviderCodex, "")
	status, account, connected, err := c.LoginStatus(t.Context(), state)
	if err != nil || status != "ok" || account != "work.json" || !connected {
		t.Fatalf("sign-in = %q %q %v %v", status, account, connected, err)
	}
	if snap := c.Snapshot(); f.disabled || len(snap.Accounts) != 1 || len(snap.ArchivedAccounts) != 0 {
		t.Fatalf("still switched off (%v): %+v", f.disabled, snap)
	}
	if quotaPass(t, c, true); f.reads != 2 {
		t.Fatalf("its allowance was read %d times", f.reads)
	}
}

func TestArchiveHonorsExternalDryRun(t *testing.T) {
	f := archiveFixture{index: "work-index"}
	c := f.controller(t, t.TempDir(), false)
	setDryRun := func(on bool) {
		t.Helper()
		settings := c.Snapshot().Settings
		settings.DryRun = on
		if _, err := c.UpdateSettings(settings, ""); err != nil {
			t.Fatal(err)
		}
	}
	setDryRun(true)
	quotaPass(t, c, true)
	if _, err := c.SetArchived(t.Context(), "work", true); err == nil || f.statusWrites != 0 || len(f.patches) != 0 {
		t.Fatal("external dry run allowed archive")
	}
	setDryRun(false)
	if _, err := c.SetArchived(t.Context(), "work", true); err != nil {
		t.Fatal(err)
	}
	setDryRun(true)
	if _, err := c.SetArchived(t.Context(), "work", false); err == nil || f.statusWrites != 1 || len(f.patches) != 0 || !f.disabled {
		t.Fatal("external dry run allowed restore")
	}
}

func TestArchiveExternalCatalogReturnsOnlyAfterQuotaReconciliation(t *testing.T) {
	for _, delay := range []bool{false, true} {
		f := archiveFixture{index: "google", google: true}
		c := f.controller(t, t.TempDir(), false)
		quotaPass(t, c, true)
		for _, archive := range []bool{true, false} {
			if _, err := c.SetArchived(t.Context(), "work", archive); err != nil {
				t.Fatal(err)
			}
		}
		f.delayCatalog = delay
		a := quotaPass(t, c, false)
		if got := *f.patches[len(f.patches)-1].ExcludedModels; !slices.Equal(got, []string{"gemini-flash-high"}) {
			t.Fatalf("expected only the exhausted Google model to remain blocked, got %v", got)
		}
		dispatch := func(model string) bool {
			_, _, ok := c.Dispatch("work.json", f.index, "antigravity", model, false, quotaNow)
			return ok
		}
		if delay {
			if a.ModelsError == "" || dispatch("gemini-argon-flash") {
				t.Fatal("unconfirmed route allowed before the catalog returned")
			}
			f.delayCatalog = false
			a = quotaPass(t, c, false)
		}
		if a.ModelsError != "" || !dispatch("gemini-argon-flash") || dispatch("gemini-flash-high") || f.reads != 2 {
			t.Fatalf("restored route did not follow fresh model quotas: %+v", a)
		}
	}
}

func TestArchiveRoundTripAndProviderNames(t *testing.T) {
	for _, embedded := range []bool{true, false} {
		t.Run(fmt.Sprintf("embedded=%t", embedded), func(t *testing.T) {
			dir := t.TempDir()
			f := archiveFixture{index: "work-index"}
			c := f.controller(t, dir, embedded)
			dispatch := func() bool {
				_, _, ok := c.Dispatch("work.json", f.index, "codex", "gpt-test", false, quotaNow)
				return ok
			}
			quotaPass(t, c, true)
			if err := c.SetProviderName(ProviderCodex, "  Team models  "); err != nil {
				t.Fatal(err)
			}
			if _, err := c.SetDisplayName("one@example.test", "Work"); err != nil {
				t.Fatal(err)
			}
			rule := Override{Kind: OverridePin, Provider: ProviderCodex, Account: "work.json", AllowCredits: true}
			if err := c.SetOverrides([]Override{rule}); err != nil || !dispatch() {
				t.Fatalf("cannot route before archive: %v", err)
			}
			if name, err := c.SetArchived(t.Context(), "WORK", true); err != nil || name != "work.json" || !f.disabled || dispatch() {
				t.Fatalf("archive: %s %v", name, err)
			}
			if len(c.Overrides()) != 0 || len(c.Availability(quotaNow)) != 0 || len(c.PreviewPolicy(c.Snapshot().Settings).Decisions) != 0 {
				t.Fatal("archive still has a routing decision")
			}
			if err := c.CompareAndSetOverrides(nil, []Override{rule}); !errors.Is(err, ErrOverridesChanged) {
				t.Fatal("a stale pin could revive the archived account")
			}
			if err := c.SetOverrides(nil); err != nil {
				t.Fatal(err)
			}
			if _, err := c.SetDisplayName("work.json", "Reserve"); err != nil {
				t.Fatal(err)
			}
			c = f.controller(t, dir, embedded)
			check := func() {
				t.Helper()
				snap := c.Snapshot()
				if snap.Accounts == nil || len(snap.Accounts) != 0 || len(snap.ArchivedAccounts) != 1 || snap.ArchivedAccounts[0].DisplayName != "Reserve" || snap.ArchivedAccounts[0].ArchivedAt != quotaNow.UTC().Format(time.RFC3339) || snap.ProviderNames.Label(ProviderCodex) != "Team models" || len(c.Overrides()) != 0 {
					t.Fatalf("lost archive, name or pin cleanup: %+v", snap)
				}
				snap.ArchivedAccounts[0].DisplayName = "bad"
				snap.ProviderNames[ProviderCodex] = "bad"
			}
			check()
			check()
			if err := c.RunPass(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			check()
			if f.reads != 1 || len(c.History("work.json", 24)) != 1 {
				t.Fatal("archived polling changed history")
			}
			if _, err := c.SetArchived(t.Context(), "hold.json", false); err == nil {
				t.Fatal("unrelated disabled credential was adopted")
			}
			if _, err := c.SetArchived(t.Context(), "Reserve", false); err != nil || f.disabled || dispatch() || len(c.Snapshot().ArchivedAccounts) > 0 {
				t.Fatalf("restore did not wait for a fresh pass: %v", err)
			}
			if !embedded && !slices.Equal(*f.patches[len(f.patches)-1].ExcludedModels, []string{"*"}) {
				t.Fatal("external credential was enabled with stale policy")
			}
			a := quotaPass(t, c, false)
			if !dispatch() || f.reads != 2 || a.Manual != nil || a.DisplayName != "Reserve" || a.Provider != ProviderCodex || len(a.ExcludedModels) != 0 {
				t.Fatalf("did not restore automatic routing: %+v", a)
			}
			if err := c.SetProviderName(ProviderCodex, ""); err != nil || f.controller(t, dir, embedded).ProviderNames().Label(ProviderCodex) != "Codex" {
				t.Fatal("provider reset did not persist")
			}
		})
	}
}

func TestArchiveDuringCollection(t *testing.T) {
	f := archiveFixture{index: "work-index"}
	c := f.controller(t, t.TempDir(), true)
	quotaPass(t, c, true)
	if err := c.SetOverrides([]Override{{Account: "work.json", Provider: ProviderCodex, Kind: OverridePause}}); err != nil {
		t.Fatal(err)
	}
	f.onRead = func() {
		if _, err := c.SetArchived(t.Context(), "work.json", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	snap := c.Snapshot()
	if len(snap.Accounts) != 0 || len(snap.ArchivedAccounts) != 1 || len(c.Overrides()) > 0 || len(c.History("work.json", 1)) != 1 {
		t.Fatal("late usage response resurrected a paused account or published its reading")
	}
}

func TestArchiveRejectsFailuresAndReconcilesLostReply(t *testing.T) {
	f := archiveFixture{index: "work-index", failStatus: true}
	dir := t.TempDir()
	c := f.controller(t, dir, true)
	quotaPass(t, c, true)
	if _, err := c.SetArchived(t.Context(), "work.json", true); !errors.Is(err, ErrAccountManagement) || len(c.Snapshot().Accounts) != 1 || len(c.metadata.Archives) != 0 {
		t.Fatalf("unconfirmed archive changed the pool: %v", err)
	}
	f.failStatus, f.loseReply = false, true
	if _, err := c.SetArchived(t.Context(), "work.json", true); err != nil || f.statusWrites != 2 || len(c.Snapshot().ArchivedAccounts) != 1 {
		t.Fatalf("lost reply was treated as a rejection or replayed: %v", err)
	}
	f.index = "replacement"
	if _, err := c.SetArchived(t.Context(), "work.json", false); !errors.Is(err, ErrAccountChanged) || f.statusWrites != 2 {
		t.Fatal("replacement credential was re-enabled")
	}
	if err := c.RunPass(t.Context(), true); err != nil || len(c.Snapshot().ArchivedAccounts) != 0 {
		t.Fatal("stale archive after credential replacement")
	}
}

func TestAccountMetadataValidationAndSaveFailure(t *testing.T) {
	f := archiveFixture{index: "work-index"}
	dir := t.TempDir()
	c := f.controller(t, dir, true)
	quotaPass(t, c, true)
	for _, bad := range []string{"\nunsafe", "unsafe\u202e", strings.Repeat("a", 61)} {
		if err := c.SetProviderName(ProviderCodex, bad); err == nil {
			t.Fatal("invalid display name accepted")
		}
	}
	if err := c.SetProviderName("made-up", "Other"); err == nil {
		t.Fatal("unknown provider accepted")
	}
	if err := os.Mkdir(filepath.Join(dir, "state", "account-metadata.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := c.SetProviderName(ProviderCodex, "Test"); !errors.Is(err, ErrSaveMetadata) || len(c.ProviderNames()) != 0 {
		t.Fatal("unsaved provider name was published")
	}
	if _, err := c.SetArchived(t.Context(), "work", true); !errors.Is(err, ErrSaveMetadata) || f.statusWrites != 0 || len(c.Snapshot().Accounts) != 1 {
		t.Fatal("disabled a credential without a durable archive record")
	}
}

// The dashboard names the same accounts in web/test/accounts.test.mjs.
func TestTitles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "titles.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap PoolSnapshot
	var want struct {
		Accounts, ArchivedAccounts []struct{ Name, Title string }
	}
	if err := errors.Join(json.Unmarshal(raw, &snap), json.Unmarshal(raw, &want)); err != nil {
		t.Fatal(err)
	}
	titles := snap.Titles()
	for _, a := range slices.Concat(want.Accounts, want.ArchivedAccounts) {
		if titles[a.Name] != a.Title {
			t.Errorf("%s is called %q, want %q", a.Name, titles[a.Name], a.Title)
		}
		// Whatever a person is shown, they can type.
		if found, err := snap.FindAccount(a.Title); err != nil || found.Name != a.Name {
			t.Errorf("%q found %q: %v", a.Title, found.Name, err)
		}
	}
	for typed, name := range map[string]string{
		"Morgan.Reyes": "codex-3f9a1c2b-morgan.reyes@example.test-pro.json",
		"studio":       "claude-ada@example.test.json",
		"pat":          "antigravity-5f70bf18a086007016e948b04aed3b82103a36bea41755b6cddfaf10ace3c6ef.json",
	} {
		if found, err := snap.FindAccount(typed); err != nil || found.Name != name {
			t.Errorf("%q found %q: %v", typed, found.Name, err)
		}
	}
	snap.Accounts = append(snap.Accounts, AccountStatus{Name: "codex-studio.json", Provider: ProviderCodex, DisplayName: "Codex · Studio"})
	if found, err := snap.FindAccount("Studio"); err == nil {
		t.Errorf("a name two accounts share found %q", found.Name)
	}
	// A full name goes before the short form of another, as it always did.
	snap.Accounts = append(snap.Accounts, AccountStatus{Name: "xai-main.json", Provider: ProviderXAI, DisplayName: "Studio"})
	if found, err := snap.FindAccount("studio"); err != nil || found.Name != "xai-main.json" {
		t.Errorf("a full name found %q: %v", found.Name, err)
	}
}

func TestAccountIDWinsOverLabel(t *testing.T) {
	snap := PoolSnapshot{Accounts: []AccountStatus{{Name: "first.json", DisplayName: "second.json", Email: "shared@example.test"}}, ArchivedAccounts: []ArchivedAccount{{Name: "second.json", Email: "shared@example.test"}}}
	if a, err := snap.FindAccount("second.json"); err != nil || a.Name != "second.json" {
		t.Fatal("exact ID lost to label")
	}
	if _, err := snap.FindAccount("SHARED@example.test"); err == nil {
		t.Fatal("ambiguous alias resolved")
	}
	if _, err := snap.FindActiveAccount("second.json"); err == nil {
		t.Fatal("an archived ID selected an active account by label")
	}
}

func TestArchiveDoesNotAdoptReusedFileOrRuntimeAccount(t *testing.T) {
	f := archiveFixture{index: "same-file", project: "old"}
	c := f.controller(t, t.TempDir(), true)
	quotaPass(t, c, true)
	f.runtimeOnly = true
	if _, err := c.SetArchived(t.Context(), "work", true); !errors.Is(err, ErrAccountChanged) || f.statusWrites != 0 {
		t.Fatal("attempted to archive a runtime-only account")
	}
	if !quotaPass(t, c, false).RuntimeOnly {
		t.Fatal("the dashboard cannot identify runtime-only accounts")
	}
	if _, err := c.SetArchived(t.Context(), "work", true); err == nil || !strings.Contains(err.Error(), "saved sign-in") || f.statusWrites != 0 {
		t.Fatal("missing saved sign-in explanation")
	}
	f.runtimeOnly = false
	quotaPass(t, c, false)
	f.project = "new"
	if _, err := c.SetArchived(t.Context(), "work", true); !errors.Is(err, ErrAccountChanged) || f.statusWrites != 0 {
		t.Fatal("archived a replacement workspace")
	}
	f.project = "old"
	if _, err := c.SetArchived(t.Context(), "work", true); err != nil {
		t.Fatal(err)
	}
	f.project = "new"
	if _, err := c.SetArchived(t.Context(), "work", false); !errors.Is(err, ErrAccountChanged) || f.statusWrites != 1 {
		t.Fatal("re-enabled a different workspace")
	}
	if _, err := c.DeleteAccount(t.Context(), "work"); !errors.Is(err, ErrAccountChanged) {
		t.Fatal("attempted to remove a different workspace")
	}
	if err := c.RunPass(t.Context(), true); err != nil || len(c.Snapshot().ArchivedAccounts) != 0 {
		t.Fatal("replacement workspace offered for restore")
	}
}

func TestArchiveReconcilesUncertainWriteWithoutRevivingPin(t *testing.T) {
	f := archiveFixture{index: "work", loseReply: true, failConfirmation: true}
	dir := t.TempDir()
	c := f.controller(t, dir, true)
	quotaPass(t, c, true)
	if err := c.SetOverrides([]Override{{Kind: OverridePin, Account: "work.json", Provider: ProviderCodex, AllowCredits: true}}); err != nil {
		t.Fatal(err)
	}
	f.onRead = func() {
		if _, err := c.SetArchived(t.Context(), "work", true); !errors.Is(err, ErrAccountManagement) {
			t.Errorf("uncertain write: %v", err)
		}
	}
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	f.loseReply, f.failConfirmation, f.onRead = false, false, nil
	if err := c.RunPass(t.Context(), true); err != nil || len(c.Snapshot().ArchivedAccounts) != 1 || len(c.Overrides()) != 0 || f.statusWrites != 1 {
		t.Fatalf("missed archive after lost response: %v", err)
	}
	if _, err := c.SetArchived(t.Context(), "work", false); err != nil {
		t.Fatal(err)
	}
	if a := quotaPass(t, c, false); a.Manual != nil || len(f.controller(t, dir, true).Overrides()) != 0 {
		t.Fatal("an old credit exception returned with the account")
	}
}
