package pool

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Keep the whole management exchange in memory, including callback submission.
type oauthTransport func(*http.Request) string

func (f oauthTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

func oauthClient(t *testing.T, f oauthTransport) *ManagementClient {
	t.Helper()
	return NewManagementClient("http://engine.invalid/v1", "fixture", &http.Client{Transport: oauthTransport(func(r *http.Request) string {
		if r.Header.Get("Authorization") != "Bearer fixture" || !strings.HasPrefix(r.URL.Path, "/v8/management/") {
			t.Error("missing private management authentication or wrong API version")
		}
		r = r.Clone(r.Context())
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/v8/management")
		if r.URL.Path == "/oauth/auth-url" {
			if r.Method != "GET" || len(r.URL.Query()) != 1 || r.URL.Query().Get("provider") == "" || r.Header.Get(loginIDHeader) == "" {
				t.Error("start must send only provider and a private correlation header")
			}
		} else if r.Header.Get(loginIDHeader) != "" {
			t.Error("login ID escaped the start request")
		}
		return f(r)
	})})
}

func startOAuth(t *testing.T, m *ManagementClient, p Provider, label string) string {
	t.Helper()
	_, state, _, err := m.StartLogin(t.Context(), p, label)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestOAuthConcurrentLoginsUseOnlyTheirOwnSavedRecord(t *testing.T) {
	var headers []http.Header
	m := oauthClient(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/oauth/auth-url":
			headers = append(headers, r.Header.Clone())
			return fmt.Sprintf(`{"status":"ok","url":"https://example.test/?state=s%d","state":"s%d"}`, len(headers), len(headers))
		case "/oauth/status":
			return `{"status":"ok"}` // v8 non-targeted Claude, Antigravity and xAI
		case "/credentials":
			return `{"files":[
				{"id":"id-2","name":"second.json","auth_index":"b","provider":"claude","source":"file","adopted":true},
				{"id":"id-1","name":"first.json","auth_index":"a","provider":"claude","source":"file","adopted":true},
				{"id":"other","name":"unrelated.json","auth_index":"c","provider":"claude","source":"file"}
			]}`
		}
		t.Errorf("unexpected management request %s", r.URL.Path)
		return ""
	})
	dir := t.TempDir()
	ctrl := NewController(m, DefaultPolicySettings(), dir, false, nil, nil)
	// A fuzzy label lookup would rename this other account.
	ctrl.snapshot.Accounts = []AccountStatus{{Name: "other.json", DisplayName: "first.json"}}
	first := startOAuth(t, m, ProviderClaude, " First ")
	second := startOAuth(t, m, ProviderClaude, "Second")
	third := startOAuth(t, m, ProviderClaude, "No evidence")
	m.RecordOAuthCredential(headers[1], "claude", "id-2")
	m.RecordOAuthCredential(headers[0], "claude", "id-1")

	var wg sync.WaitGroup
	var connected atomic.Int32
	for state, want := range map[string]string{first: "first.json", second: "second.json", third: ""} {
		for range 2 {
			wg.Go(func() {
				status, got, fresh, err := ctrl.LoginStatus(t.Context(), state)
				if err != nil || got != want || (want != "" && status != "ok") {
					t.Errorf("login result %q, %q, %v, want %q", status, got, err, want)
				}
				if fresh {
					connected.Add(1)
				}
			})
		}
	}
	wg.Wait()
	if connected.Load() != 2 || ctrl.Snapshot().Accounts[0].DisplayName != "first.json" {
		t.Fatal("a duplicate, unconfirmed or unrelated account was updated")
	}
	restored := NewController(m, DefaultPolicySettings(), dir, false, nil, nil)
	if labels := restored.metadata.DisplayNames; len(labels) != 2 || labels["first.json"] != "First" || labels["second.json"] != "Second" {
		t.Fatalf("wrong persisted labels: %v", labels)
	}
}

func TestOAuthWaitForAdoptionAndFileThenRecover(t *testing.T) {
	poll, list := 0, 0
	m := oauthClient(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/oauth/auth-url":
			return `{"url":"https://example.test/","state":"login"}`
		case "/oauth/status":
			poll++
			switch poll {
			case 1:
				return `{"status":"wait"}`
			case 2:
				return `{"status":"ok","auth_id":"runtime","saved":true,"adopted":false,"adoption_error":"private"}`
			}
			return `{"status":"ok","auth_id":"runtime","saved":true,"adopted":true}`
		case "/credentials":
			list++
			if list == 1 {
				return `{"files":[]}`
			}
			return `{"files":[{"id":"runtime","name":"codex.json","provider":"codex","auth_index":"1","source":"file","adopted":true}]}`
		}
		t.Fatal("unexpected management request")
		return ""
	})
	ctrl := NewController(m, DefaultPolicySettings(), "", false, nil, nil)
	ctrl.snapshot.Accounts = []AccountStatus{{Name: "codex.json", Provider: ProviderCodex}}
	later := time.Now().Add(time.Hour)
	rt := ctrl.ensureRuntimeLocked("codex.json")
	rt.LoginRejected, rt.PausedUntil = true, &later
	state := startOAuth(t, m, ProviderCodex, "Work")
	for range 3 {
		status, account, fresh, err := ctrl.LoginStatus(t.Context(), state)
		if err != nil || status != "wait" || account != "" || fresh || len(ctrl.metadata.DisplayNames) != 0 || len(ctrl.wakeCh) != 0 {
			t.Fatalf("premature completion %q, %q, %v, %v", status, account, fresh, err)
		}
	}
	status, account, fresh, err := ctrl.LoginStatus(t.Context(), state)
	if err != nil || status != "ok" || account != "codex.json" || !fresh || rt.PausedUntil != nil || len(ctrl.wakeCh) != 1 {
		t.Fatalf("recovery %q, %q, %v, %v", status, account, fresh, err)
	}
	if ctrl.Snapshot().Accounts[0].DisplayName != "Work" {
		t.Fatal("an account without a name did not get the one that was asked for")
	}
	if _, err := ctrl.SetDisplayName("codex.json", "Updated"); err != nil {
		t.Fatal(err)
	}
	if _, _, fresh, err := ctrl.LoginStatus(t.Context(), state); err != nil || fresh || ctrl.Snapshot().Accounts[0].DisplayName != "Updated" {
		t.Fatal("repeated poll overwrote a later rename")
	}
}

func TestOAuthDoesNotTrustCandidateOrAmbiguousCredentials(t *testing.T) {
	const valid = `{"id":"target","name":"file.json","provider":"claude","source":"file","auth_index":"1"}`
	const ok = `{"status":"ok"}`
	for _, tc := range []struct{ name, status, files, candidate, want string }{
		{"legacy", `{"status":"completed","account":"file.json"}`, valid, "", "file.json"},
		{"save failed", `{"status":"error","error":"private","account":"file.json"}`, valid, "target", ""},
		{"not saved", `{"status":"ok","auth_id":"target","saved":false,"adopted":true}`, valid, "target", ""},
		{"incomplete", `{"status":"ok","auth_id":"target"}`, valid, "target", ""},
		{"contradictory", `{"status":"ok","auth_id":"other","saved":true,"adopted":true}`, valid, "target", ""},
		{"no evidence", ok, valid, "", ""},
		{"provider mismatch", ok, strings.Replace(valid, "claude", "xai", 1), "target", ""},
		{"runtime only", ok, strings.Replace(valid, `"source":"file"`, `"runtime_only":true`, 1), "target", ""},
		{"memory", ok, strings.Replace(valid, `"source":"file"`, `"source":"memory"`, 1), "target", ""},
		{"no persistence evidence", ok, strings.Replace(valid, `"source":"file",`, "", 1), "target", ""},
		{"duplicate id", ok, valid + "," + strings.Replace(valid, "file.json", "two.json", 1), "target", ""},
		{"duplicate name", ok, valid + "," + strings.Replace(valid, "target", "second", 1), "target", ""},
		{"blank index", ok, strings.Replace(valid, `"1"`, `" "`, 1), "target", ""},
		{"duplicate index", ok, valid + `,{"id":"second","name":"two.json","provider":"claude","auth_index":"1"}`, "target", ""},
		{"filename alias", ok, valid, "file.json", ""},
		{"untrusted filename", ok, strings.Replace(valid, "file.json", "../file.json", 1), "target", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m *ManagementClient
			m = oauthClient(t, func(r *http.Request) string {
				switch r.URL.Path {
				case "/oauth/auth-url":
					if tc.candidate != "" {
						m.RecordOAuthCredential(r.Header, "claude", tc.candidate)
					}
					return `{"url":"https://example.test/","state":"attempt"}`
				case "/oauth/status":
					return tc.status
				case "/credentials":
					return `{"files":[` + tc.files + `]}`
				}
				t.Fatal("unexpected management request")
				return ""
			})
			ctrl := NewController(m, DefaultPolicySettings(), "", false, nil, nil)
			state := startOAuth(t, m, ProviderClaude, "Personal")
			status, account, fresh, err := ctrl.LoginStatus(t.Context(), state)
			if err != nil || account != tc.want || fresh != (tc.want != "") || strings.Contains(status, "private") {
				t.Fatalf("result = %q, %q, %v, %v", status, account, fresh, err)
			}
			if tc.want == "" && len(ctrl.metadata.DisplayNames) != 0 {
				t.Fatal("applied a label without confirmed persistence")
			}
		})
	}
}

func TestOAuthValidationCancellationAndRedaction(t *testing.T) {
	resp := `{"url":"https://example.test/","state":"one"}`
	var calls int
	m := oauthClient(t, func(r *http.Request) string {
		calls++
		return resp
	})
	if _, _, _, err := m.StartLogin(t.Context(), "unsupported", ""); err == nil {
		t.Fatal("accepted unsupported provider")
	}
	if _, _, _, err := m.StartLogin(t.Context(), ProviderCodex, strings.Repeat("a", 61)); err == nil {
		t.Fatal("accepted invalid label")
	}
	for _, state := range []string{"", " ", "a/b", "a..b", "abc!", "abc&all=true", strings.Repeat("a", 129), "unknown"} {
		if _, _, err := m.LoginStatus(t.Context(), state); err == nil {
			t.Fatal("accepted bad status state")
		}
		if err := m.CancelLogin(t.Context(), state); err == nil {
			t.Fatal("accepted bad cancel state")
		}
	}
	if calls != 0 {
		t.Fatal("sent invalid requests upstream")
	}
	state := startOAuth(t, m, ProviderCodex, "")
	resp = `{"status":"ok","cancelled":false}`
	if err := m.CancelLogin(t.Context(), state); err == nil {
		t.Fatal("reported cancellation during commit")
	}
	resp = `{"status":"private-provider-detail"}`
	if status, _, err := m.LoginStatus(t.Context(), state); err == nil || status != "" || strings.Contains(err.Error(), "private") {
		t.Fatal("leaked malformed upstream status")
	}
	resp = `{"status":"ok","cancelled":true}`
	if err := m.CancelLogin(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if st, acct, err := m.LoginStatus(t.Context(), state); err != nil || st != "cancelled" || acct != "" {
		t.Fatal("cancelled session still active")
	}
}

// A phone that slept asks late, and must hear how the sign-in went. A device code is good for
// as long as its provider says.
func TestOAuthOutcomeOutlivesItsAttempt(t *testing.T) {
	expiry := ""
	m := oauthClient(t, func(r *http.Request) string {
		if r.URL.Path == "/oauth/auth-url" {
			return `{"status":"ok","url":"https://example.test/device","state":"s","user_code":"ABCD"` + expiry + `}`
		}
		return `{"status":"error","error":"Bad Request"}`
	})
	for _, tc := range []struct {
		expiry string
		lasts  time.Duration
	}{{"", 5 * time.Minute}, {`,"expires_in":1800`, 30 * time.Minute}, {`,"expires_in":999999`, time.Hour}} {
		expiry, m.logins.byRequest = tc.expiry, nil
		state := startOAuth(t, m, ProviderXAI, "")
		if got := m.LoginLasts(state); got != tc.lasts {
			t.Errorf("%s: lasts %s, want %s", tc.expiry, got, tc.lasts)
		}
		if status, _, err := m.LoginStatus(t.Context(), state); err != nil || status != "error" {
			t.Fatalf("status = %q %v", status, err)
		}
		if login, err := m.logins.lookup(state); err != nil || time.Until(login.expires) < tc.lasts+loginKept-time.Minute {
			t.Errorf("%s: the outcome is forgotten after %s", tc.expiry, time.Until(login.expires))
		}
	}
}

func TestOAuthLoopbackCallback(t *testing.T) {
	for provider, redirect := range map[Provider]string{
		ProviderClaude: "http://localhost:54545/callback", ProviderCodex: "http://localhost:1455/auth/callback",
		ProviderAntigravity: "http://localhost:51121/oauth-callback",
	} {
		t.Run(string(provider), func(t *testing.T) {
			authURL := "https://example.test/?state=s1&redirect_uri=" + url.QueryEscape(redirect)
			calls := 0
			m := oauthClient(t, func(r *http.Request) string {
				switch r.URL.Path {
				case "/oauth/auth-url":
					return fmt.Sprintf(`{"status":"ok","url":%q,"state":"s1"}`, authURL)
				case "/oauth/callback":
					calls++
					var payload map[string]string
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || r.Method != "POST" || len(payload) != 4 || payload["error"] != "" ||
						payload["code"] != "fixture-code" || payload["state"] != "s1" || payload["provider"] != string(provider) {
						t.Fatal("invalid callback payload")
					}
					return `{"status":"ok"}`
				}
				t.Fatal("unexpected management request")
				return ""
			})
			state := startOAuth(t, m, provider, "")
			handler := LoginCallbackHandler(redirect, state, func(cb string) bool { return m.SubmitLogin(t.Context(), provider, state, cb) == nil })
			valid := redirect + "?code=fixture-code&state=s1&other=discard"
			for _, bad := range []string{valid + "&state=s1", valid + "&code=second", valid + "&error=private", strings.Replace(valid, "s1", "s2", 1), strings.Replace(valid, "localhost", "evil.test", 1), strings.Replace(valid, "callback", "other", 1)} {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest("GET", bad, nil))
				if rec.Code != http.StatusBadRequest || m.SubmitLogin(t.Context(), provider, state, bad) == nil {
					t.Fatal("accepted invalid callback")
				}
			}
			if m.SubmitLogin(t.Context(), "unsupported", state, valid) == nil || m.SubmitLogin(t.Context(), ProviderXAI, state, valid) == nil {
				t.Fatal("accepted callback for different provider")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest("GET", valid, nil))
			if rec.Code != 200 || calls != 1 || strings.Contains(rec.Body.String(), "fixture-code") || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("callback was not handled privately")
			}
		})
	}
}

func TestOAuthRejectsInvalidOrReusedStartState(t *testing.T) {
	for _, authURL := range []string{
		"http://example.test/",
		"https:relative",
		"https://user@example.test/",
		"https://example.test/?state=other",
		"https://example.test/?state=valid&state=other",
		"https://example.test/?state=valid&redirect_uri=http://localhost:9000/callback",
		"https://example.test/?state=valid&redirect_uri=http://localhost:1455/auth/callback",
	} {
		if _, ok := LoginRedirect(ProviderClaude, authURL, "valid"); ok {
			t.Errorf("accepted invalid authorization URL %s", authURL)
		}
	}
	resp := `{"url":"https://example.test/","state":"bad..state"}`
	m := oauthClient(t, func(r *http.Request) string {
		if r.URL.Path != "/oauth/auth-url" {
			t.Fatal("reused state was sent upstream")
		}
		return resp
	})
	if _, _, _, err := m.StartLogin(t.Context(), ProviderClaude, ""); err == nil {
		t.Fatal("accepted malformed state from engine")
	}
	resp = `{"url":"https://example.test/","state":"same"}`
	state := startOAuth(t, m, ProviderClaude, "First")
	if _, _, _, err := m.StartLogin(t.Context(), ProviderClaude, "Second"); err == nil {
		t.Fatal("accepted duplicate state")
	}
	if status, account, err := m.LoginStatus(t.Context(), state); err != nil || status != "failed" || account != "" {
		t.Fatal("reused state can still claim the first account")
	}
}

func TestOAuthBrowserDenialIsGeneric(t *testing.T) {
	const redirect = "http://localhost:1455/auth/callback"
	var submitted string
	handler := LoginCallbackHandler(redirect, "attempt", func(cb string) bool {
		submitted = cb
		return true
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", redirect+"?state=attempt&error=private&error_description=private", nil))
	if rec.Code != http.StatusOK || submitted != redirect+"?error=access_denied&state=attempt" || strings.Contains(rec.Body.String(), "private") {
		t.Fatal("did not safely forward a provider denial")
	}
}

func TestOAuthAuthIDCannotChangeDuringAdoption(t *testing.T) {
	resp := `{"url":"https://example.test/","state":"pending"}`
	m := oauthClient(t, func(r *http.Request) string {
		if r.URL.Path == "/credentials" {
			t.Fatal("attempted to resolve another sign-in's credential")
		}
		return resp
	})
	state := startOAuth(t, m, ProviderCodex, "Work")
	resp = `{"status":"ok","auth_id":"first","saved":true,"adopted":false}`
	if status, _, err := m.LoginStatus(t.Context(), state); status != "wait" || err != nil {
		t.Fatal("did not wait for adoption")
	}
	resp = `{"status":"ok","auth_id":"second","saved":true,"adopted":true}`
	if status, account, err := m.LoginStatus(t.Context(), state); status != "failed" || account != "" || err != nil {
		t.Fatal("switched identities during a sign-in")
	}
}

func TestManagementRequiresConsistentCredentialNames(t *testing.T) {
	for _, name := range []string{" group.json", "subdir/profile.json", "profile\u0085.json"} {
		m := oauthClient(t, func(r *http.Request) string {
			if r.URL.Path != "/credentials" {
				t.Error("sent invalid account identity to management")
			}
			return fmt.Sprintf(`{"files":[{"name":%q,"auth_index":"1","provider":"claude"}]}`, name)
		})
		if _, err := m.Credentials(t.Context()); err == nil {
			t.Error("accepted unusable credential name")
		}
		if _, err := m.Models(t.Context(), name); err == nil {
			t.Error("accepted invalid catalog identity")
		}
		if err := m.Patch(t.Context(), CredentialPatch{Name: name}); err == nil {
			t.Error("accepted invalid patch identity")
		}
	}
}

// Every provider gives back the account its page is signed in to, so a person who asks for a
// second one often gets the first. Its name is theirs, and stays.
func TestSigningInAgainKeepsTheSavedName(t *testing.T) {
	m := oauthClient(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/oauth/auth-url":
			return `{"url":"https://example.test/","state":"again"}`
		case "/oauth/status":
			return `{"status":"ok","auth_id":"runtime","saved":true,"adopted":true}`
		}
		return `{"files":[{"id":"runtime","name":"codex.json","provider":"codex","auth_index":"1","source":"file","adopted":true}]}`
	})
	dir := t.TempDir()
	ctrl := NewController(m, DefaultPolicySettings(), dir, false, nil, nil)
	ctrl.snapshot.Accounts = []AccountStatus{{Name: "codex.json", Provider: ProviderCodex}}
	if _, err := ctrl.SetDisplayName("codex.json", "Work"); err != nil {
		t.Fatal(err)
	}
	state := startOAuth(t, m, ProviderCodex, "Second")
	if status, account, fresh, err := ctrl.LoginStatus(t.Context(), state); err != nil || status != "ok" || account != "codex.json" || !fresh {
		t.Fatalf("sign-in = %q %q %v %v", status, account, fresh, err)
	}
	restored := NewController(m, DefaultPolicySettings(), dir, false, nil, nil)
	if now, saved := ctrl.Snapshot().Accounts[0].DisplayName, restored.metadata.DisplayNames["codex.json"]; now != "Work" || saved != "Work" {
		t.Fatalf("renamed to %q, saved as %q", now, saved)
	}
}
