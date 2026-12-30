package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

var resetsNow = time.Date(2030, 4, 1, 12, 0, 0, 0, time.UTC)

// resetCall talks to a demo as the CLI and the dashboard do.
func resetCall(t *testing.T, s *Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(string(raw)))
	req.Header.Set("X-Conduit-CSRF", s.csrfToken)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: %v in %s", method, path, err, rec.Body)
	}
	return rec.Code, out
}

func TestResetsEndpointInTheDemo(t *testing.T) {
	now := resetsNow
	s := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
	accounts := func(scenario string) map[string]pool.AccountStatus {
		t.Helper()
		code, out := resetCall(t, s, "GET", "/api/v1/resets?scenario="+scenario, nil)
		if code != 200 || out["automatic"] == nil || out["leadMinutes"] == nil {
			t.Fatalf("GET = %d %v", code, out)
		}
		raw, _ := json.Marshal(out["accounts"])
		var list []pool.AccountStatus
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		byName := map[string]pool.AccountStatus{}
		for _, a := range list {
			byName[a.Name] = a
		}
		return byName
	}
	before := accounts("")
	if a := before["codex-promax.json"]; a.ResetCredits.AvailableCount != 2 || len(a.ResetCredits.Resets) != 2 || a.ResetPlan != nil {
		t.Fatalf("Pro Max = %+v", a.ResetCredits)
	}
	if _, none := before["xai-main.json"]; none {
		t.Error("an account without resets is listed")
	}

	first := before["codex-promax.json"].ResetCredits.NextCreditID
	code, out := resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "use", "account": "Pro Max", "reset": first})
	if code != 200 || out["account"] != "codex-promax.json" || out["summary"] != "A banked reset refilled Codex · Pro Max" || !strings.HasPrefix(out["detail"].(string), "54% of the week came back, and a new week has begun.") {
		t.Fatalf("use = %d %v", code, out)
	}
	after := accounts("")["codex-promax.json"]
	if after.Usage.Weekly.UsedPercent != 0 || *after.Usage.Weekly.ResetsAt != now.Add(7*24*time.Hour).UnixMilli() || after.ResetCredits.AvailableCount != 1 || after.Usage.BankedResets != 1 || after.LastReset == nil || after.LastReset.Automatic {
		t.Fatalf("after = %+v, last %+v", after.Usage.Weekly, after.LastReset)
	}
	if other := accounts("attention")["codex-promax.json"]; other.LastReset != nil {
		t.Error("another scenario was changed too")
	}
	for name, tc := range map[string]struct {
		body map[string]any
		code int
		says string
	}{
		"again":              {map[string]any{"op": "use", "account": "Pro Max", "reset": first}, 409, "no such reset"},
		"another at once":    {map[string]any{"op": "use", "account": "Pro Max", "reset": after.ResetCredits.NextCreditID}, 409, "nothing to refill on Codex · Pro Max"},
		"without a name":     {map[string]any{"op": "use", "account": "Pro #2"}, 400, "name the reset"},
		"an unknown reset":   {map[string]any{"op": "use", "account": "Pro #2", "reset": "nope"}, 409, "no such reset"},
		"an unknown account": {map[string]any{"op": "use", "account": "nobody"}, 404, "no account matches"},
		"no account":         {map[string]any{"op": "use"}, 404, "account is required"},
		"no operation":       {map[string]any{}, 400, "op must be"},
		"no answer":          {map[string]any{"op": "automatic"}, 400, "on must be"},
		"too late":           {map[string]any{"op": "automatic", "on": true, "leadMinutes": 1}, 400, "between 5 minutes and 48 hours"},
		"too early":          {map[string]any{"op": "automatic", "on": true, "leadMinutes": 2881}, 400, "between 5 minutes and 48 hours"},
	} {
		if code, out := resetCall(t, s, "POST", "/api/v1/resets", tc.body); code != tc.code || !strings.Contains(out["error"].(string), tc.says) {
			t.Errorf("%s = %d %v", name, code, out)
		}
	}

	// Switched on, each account says when, and what speaks against it.
	if code, out := resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "automatic", "on": true, "leadMinutes": 60}); code != 200 || out["automatic"] != true || out["leadMinutes"] != 60.0 {
		t.Fatalf("automatic = %d %v", code, out)
	}
	// Whoever would be refilled by the switch itself has to be known to those who press it.
	fresh := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
	_, first2 := resetCall(t, fresh, "GET", "/api/dashboard?scenario=credits", nil)
	before2 := first2["pool"].(map[string]any)
	settings := before2["settings"].(map[string]any)
	settings["useBankedResets"] = true
	for name, tc := range map[string]struct {
		path string
		body map[string]any
	}{
		"the switch": {"/api/v1/resets?scenario=credits", map[string]any{"op": "automatic", "on": true}},
		"Settings":   {"/api/policy?scenario=credits", map[string]any{"revision": before2["settingsRevision"], "settings": settings}},
	} {
		for _, named := range [][]string{nil, {"codex-promax.json"}} {
			tc.body["named"] = named
			code, out := resetCall(t, fresh, "POST", tc.path, tc.body)
			if code != http.StatusPreconditionRequired || out["error"] != "This uses a banked reset on Codex · Pro #2 now, and that cannot be undone" || fmt.Sprint(out["atOnce"]) != "[map[account:codex-pro.json title:Codex · Pro #2]]" {
				t.Errorf("%s, having named %v: %d %v", name, named, code, out)
			}
		}
	}
	for path, body := range map[string]map[string]any{
		"/api/policy?scenario=credits":    {"revision": before2["settingsRevision"], "settings": settings, "named": []string{"codex-pro.json"}},
		"/api/v1/resets?scenario=credits": {"op": "automatic", "on": true, "named": []string{"*"}},
	} {
		again := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
		if code, out := resetCall(t, again, "POST", path, body); code != 200 {
			t.Errorf("%s, having named them: %d %v", path, code, out)
		}
	}
	planned := accounts("")["codex-pro.json"]
	// What Pro #2 has left would last, so its reset does not put it in front yet.
	if planned.ResetPlan == nil || planned.ResetPlan.At != now.Add(37*time.Hour).Format(time.RFC3339) || planned.ResetPlan.Doubt != pool.DoubtLasts || planned.Reason != "weekly resets in 4d" {
		t.Fatalf("Pro #2 = %+v, %s", planned.ResetPlan, planned.Reason)
	}
	// With the time left out it stays. A page that does not know the setting leaves it alone.
	if code, out := resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "automatic", "on": true}); code != 200 || out["leadMinutes"] != 60.0 {
		t.Fatalf("automatic again = %d %v", code, out)
	}
	_, dash := resetCall(t, s, "GET", "/api/dashboard", nil)
	revision := dash["pool"].(map[string]any)["settingsRevision"]
	if code, out := resetCall(t, s, "POST", "/api/policy", map[string]any{"revision": revision, "settings": map[string]any{"intervalSeconds": 60}}); code != 200 {
		t.Fatalf("policy = %d %v", code, out)
	}
	if _, out := resetCall(t, s, "GET", "/api/v1/resets", nil); out["automatic"] != true || out["leadMinutes"] != 60.0 {
		t.Errorf("an old page turned it off: %v %v", out["automatic"], out["leadMinutes"])
	}
	// An account that is used up is refilled without anybody asking.
	if a := accounts("credits")["codex-pro.json"]; a.LastReset == nil || !a.LastReset.Automatic || a.Usage.Weekly.UsedPercent != 0 {
		t.Errorf("used up = %+v, %+v", a.LastReset, a.Usage.Weekly)
	}
	_, dash = resetCall(t, s, "GET", "/api/dashboard?scenario=credits", nil)
	newest := dash["activity"].([]any)[0].(map[string]any)
	if newest["title"] != "A banked reset refilled Codex · Pro #2" || !strings.Contains(newest["detail"].(string), "because the account was used up") {
		t.Errorf("activity = %v", newest)
	}
	// In a dry run nothing is used, by hand or by itself, and nobody is told otherwise.
	s.demoSettings.DryRun = true
	if _, out := resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "automatic", "on": true}); !strings.Contains(out["summary"].(string), "once the dry run is off") {
		t.Errorf("switched on in a dry run: %v", out)
	}
	if code, out := resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "use", "account": "Pro #2", "reset": planned.ResetPlan.ID}); code != 409 || !strings.Contains(out["error"].(string), "dry run") {
		t.Errorf("used in a dry run: %d %v", code, out)
	}
	s.demoSettings.DryRun = false
	// An account that cannot be read is listed as such, and not left out like one with none.
	if a, listed := accounts("stale")["codex-credits.json"]; !listed || a.ResetCredits != nil && a.ResetCredits.Error == "" {
		t.Errorf("an unread account: listed %v, %+v", listed, a.ResetCredits)
	}
	resetCall(t, s, "POST", "/api/v1/resets", map[string]any{"op": "automatic", "on": false})
	if a := accounts("")["codex-pro.json"]; a.ResetPlan != nil {
		t.Errorf("switched off, it still plans %+v", a.ResetPlan)
	}
}

func TestResetsNeedPermissionToChange(t *testing.T) {
	s := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return resetsNow }})
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/resets", strings.NewReader(`{"op":"use","account":"Pro Max"}`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(s.demoResets) != 0 {
		t.Fatalf("without a token: %d", rec.Code)
	}
}

func TestResetWords(t *testing.T) {
	// Every refusal says what became of the reset or what to do. The page adds the full stop.
	for _, code := range []string{pool.ResetUnnamed, pool.ResetNone, pool.ResetUnread, pool.ResetNothingUsed, pool.ResetTooEarly, pool.ResetRefused, pool.ResetWaiting, pool.ResetSignedOut, pool.ResetUnconfirmed, pool.ResetSettling, pool.ResetUnsaved, pool.ResetDryRun} {
		if status, text := resetRefusal(&pool.ResetError{Code: code}, "Work"); status < 400 || text == "" || strings.HasSuffix(text, ".") || strings.Contains(text, "banked reset not used") {
			t.Errorf("%s: %d %q", code, status, text)
		}
	}
	// HTTP 502 says that it may have been used. Nothing was sent when anything else goes wrong.
	if status, text := resetRefusal(errors.New("boom"), "Work"); status != http.StatusServiceUnavailable || strings.Contains(text, "boom") {
		t.Errorf("an unknown error = %d %s", status, text)
	}
	if status, _ := resetRefusal(&pool.ResetError{Code: pool.ResetUnconfirmed}, "Work"); status != http.StatusBadGateway {
		t.Errorf("no answer = %d", status)
	}
	for _, tc := range []struct {
		automatic         bool
		why, window, ends string
		want              string
	}{
		{false, "", "weekly", "2030-04-03T12:00:00Z", "63% of the week came back, and a new week has begun."},
		{false, "", "monthly", "", "63% of the month came back, and a new month has begun."},
		{true, pool.ResetExpiring, "session", "2030-04-01T12:05:00Z", "63% of the 5-hour window came back. Conduit used it just before it expired."},
		{true, pool.ResetExpiring, "session", "2030-04-01T13:00:00Z", "63% of the 5-hour window came back. Conduit used it 60 minutes before it expired."},
		{true, pool.ResetExpiring, "session", "2030-04-01T18:00:00Z", "63% of the 5-hour window came back. Conduit used it 6 hours before it expired."},
		{true, pool.ResetExpiring, "session", "2030-04-03T12:00:00Z", "63% of the 5-hour window came back. Conduit used it 2 days before it expired."},
		{true, pool.ResetUsedUp, "weekly", "2030-04-03T12:00:00Z", "63% of the week came back, and a new week has begun. Conduit used it at once, because the account was used up and waiting would have given back less."},
	} {
		ev := resetEvent(pool.ResetEvent{Kind: pool.ResetWasUsed, Use: pool.ResetUse{At: "2030-04-01T12:00:00Z", ExpiresAt: tc.ends, Why: tc.why, Automatic: tc.automatic, Window: tc.window, Refilled: 62.6}}, "Work")
		if ev.Title != "A banked reset refilled Work" || ev.Detail != tc.want || ev.Severity != "info" {
			t.Errorf("%+v, want %q", ev, tc.want)
		}
	}
	for _, tc := range []struct {
		event    pool.ResetEvent
		severity string
		says     string
	}{
		{pool.ResetEvent{Count: 1}, "warn", "Turn it on under Settings, Routing and spending."},
		{pool.ResetEvent{Count: 1, Automatic: true, Doubt: pool.DoubtNothingUsed}, "info", "nothing to refill"},
		{pool.ResetEvent{Count: 1, Automatic: true, Doubt: pool.DoubtLasts}, "info", "moved that date back"},
		{pool.ResetEvent{Count: 1, Automatic: true, Doubt: pool.DoubtSettling}, "info", "Another one had been used shortly before"},
		{pool.ResetEvent{Count: 1, Automatic: true, DryRun: true}, "warn", "A dry run was on"},
		{pool.ResetEvent{Count: 1, Automatic: true}, "warn", "could not use it in time"},
	} {
		tc.event.Kind = pool.ResetExpired
		if ev := resetEvent(tc.event, "Work"); ev.Title != "A banked reset on Work expired" || ev.Severity != tc.severity || !strings.Contains(ev.Detail, tc.says) {
			t.Errorf("%+v = %+v", tc.event, ev)
		}
	}
	if ev := resetEvent(pool.ResetEvent{Kind: pool.ResetExpired, Count: 2}, "Work"); ev.Title != "2 banked resets on Work expired" {
		t.Errorf("two = %q", ev.Title)
	}
}

// Bringing a used up account back into line can refill it at once, so that is asked as well.
func TestEndingARuleAsksBeforeItUsesOne(t *testing.T) {
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ begin, end map[string]any }{
		"resume": {map[string]any{"op": "pause", "account": "Pro #2"}, map[string]any{"op": "resume", "account": "Pro #2"}},
		"unpin":  {map[string]any{"op": "pin", "account": "Pro Max"}, map[string]any{"op": "unpin", "provider": "codex"}},
		"clear":  {map[string]any{"op": "pin", "account": "Pro Max"}, map[string]any{"op": "clear"}},
	} {
		s := NewServer(ServerOptions{Demo: true, NowFn: func() time.Time { return now }})
		const path = "/api/v1/overrides?scenario=credits"
		if code, out := resetCall(t, s, "POST", path, tc.begin); code != 200 {
			t.Fatalf("%s: begin = %d %v", name, code, out)
		}
		if code, out := resetCall(t, s, "POST", "/api/v1/resets?scenario=credits", map[string]any{"op": "automatic", "on": true}); code != 200 {
			t.Fatalf("%s: out of line, and yet %d %v", name, code, out)
		}
		code, out := resetCall(t, s, "POST", path, tc.end)
		if code != http.StatusPreconditionRequired || out["error"] != "This uses a banked reset on Codex · Pro #2 now, and that cannot be undone" {
			t.Errorf("%s = %d %v", name, code, out)
		}
		if rules := s.currentOverrides(); len(rules) != 1 {
			t.Errorf("%s: asked, and changed the rules to %v", name, rules)
		}
		tc.end["named"] = []string{"codex-pro.json"}
		if code, out := resetCall(t, s, "POST", path, tc.end); code != 200 || len(s.currentOverrides()) != 0 {
			t.Errorf("%s, having named it = %d %v", name, code, out)
		}
	}
}
