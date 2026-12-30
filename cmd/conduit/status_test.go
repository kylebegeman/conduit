package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/ops"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
)

// With compat.switchboard_api on, /api/v1/usage leaves out states, models, names and rules.
func TestTheSwitchboardReplyChangesNoAnswer(t *testing.T) {
	said := map[bool]string{}
	for _, on := range []bool{false, true} {
		srv := httptest.NewServer(ops.NewServer(ops.ServerOptions{
			Demo: true, NowFn: func() time.Time { return fixtureNow },
			Config: &config.FileConfig{Compat: config.CompatConfig{SwitchboardAPI: on}},
		}))
		usage, ok := readUsage(srv.URL)
		srv.Close()
		if !ok {
			t.Fatal("no reading")
		}
		said[on] = burnText(usage, false)
	}
	contains(t, "burn", said[false], "Studio")
	if said[true] != said[false] {
		t.Errorf("with the option:\n%s\nwithout it:\n%s", said[true], said[false])
	}
}

// Whoever sends a request chooses the model name, and must not get to write lines of its own.
func TestAModelNameCannotWriteToTheTerminal(t *testing.T) {
	health, usage := scenario(t, "healthy")
	health.Gateway.ActiveCooldowns = 1
	text := statusText(health, usage, proxy.CooldownInfo{Model: "gpt-x\nPLANTED\x1b]0;title\a\u202e", RetryAfterSec: 60, Reason: "Upstream returned HTTP 429"})
	contains(t, "status", text, "gpt-xPLANTED]0;title is cooling down")
	if strings.ContainsAny(text, "\x1b\a\u202e") || strings.Contains(text, "\nPLANTED") {
		t.Errorf("a model name reached the terminal as it is: %q", text)
	}
}

var fixtureNow = time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)

// scenario reads one of the demo's pools the way the commands do.
func scenario(t *testing.T, name string) (healthReply, usageReply) {
	t.Helper()
	srv := ops.NewServer(ops.ServerOptions{Demo: true, NowFn: func() time.Time { return fixtureNow }})
	var health healthReply
	var usage usageReply
	for path, into := range map[string]any{"/api/v1/health": &health, "/api/v1/usage": &usage} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1"+path+"?scenario="+name, nil))
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), into) != nil {
			t.Fatalf("%s %s: %d", name, path, w.Code)
		}
	}
	return health, usage
}

func statusText(health healthReply, usage usageReply, holds ...proxy.CooldownInfo) string {
	var out strings.Builder
	writeStatus(&out, health, usage, holds, "http://127.0.0.1:8318")
	return out.String()
}

func burnText(usage usageReply, used bool) string {
	var out strings.Builder
	writeBurn(&out, usage, used, false)
	return out.String()
}

// contains checks a rendering line by line, ignoring how columns are padded.
func contains(t *testing.T, name, text string, wants ...string) {
	t.Helper()
	squeezed := strings.Join(strings.Fields(text), " ")
	for _, want := range wants {
		if !strings.Contains(squeezed, want) {
			t.Errorf("%s: missing %q in\n%s", name, want, text)
		}
	}
}

func TestStatusScenarios(t *testing.T) {
	health, usage := scenario(t, "healthy")
	text := statusText(health, usage)
	contains(t, "healthy", text,
		"Claude 57% left First in line: Studio, 38% left, week resets in 18h",
		"Codex 38% left First in line: Pro Max, 46% left, week resets in 18h 239 credits",
		"Checked 2m ago. 3 requests running. Dashboard: http://127.0.0.1:8318")
	if lines := strings.Count(text, "\n"); lines != 6 {
		t.Errorf("a healthy pool needs four providers and one line of health, got %d lines:\n%s", lines, text)
	}

	health.Gateway.Accounting = "unsaved"
	contains(t, "unsaved", statusText(health, usage), "Conduit cannot save its request counts, so it refuses every request. Run conduit doctor to see what to do.")
	health.Gateway.Accounting = "clock_behind"
	contains(t, "clock behind", statusText(health, usage), "The clock is behind the last day Conduit counted")

	for name, wants := range map[string][]string{
		"credits": {"Codex 0% left First in line: Pro Max, on credits, week resets in 18h"},
		"stale": {
			"Claude Unknown No Claude account can take requests.",
			"Claude, Codex, Google and xAI are held back until Conduit gets a fresh usage reading. Choose Check usage in the dashboard: conduit dashboard",
			"Checked 46m ago.",
		},
		"empty": {"No account is signed in.", "conduit login claude"},
	} {
		health, usage := scenario(t, name)
		contains(t, name, statusText(health, usage), wants...)
	}

	health, usage = scenario(t, "attention")
	contains(t, "attention", statusText(health, usage, proxy.CooldownInfo{Model: "claude-fable-5-2", RetryAfterSec: 200, Reason: "Upstream returned HTTP 429"}),
		"Claude · Backup is signed out. Sign in again: conduit login claude",
		"claude-fable-5-2 is cooling down after a rate limit (HTTP 429). Try again in 4m, or see what else can run: conduit explain claude-fable-5-2")

	health = healthReply{EvaluatedAt: health.EvaluatedAt}
	text = statusText(health, usageReply{})
	contains(t, "no pool", text, "No subscription accounts here.", "No requests running.")
	if strings.Contains(text, "login") || strings.Contains(text, "Checked") {
		t.Errorf("a setup without subscriptions was told to sign in:\n%s", text)
	}
}

// at gives an epoch some way from the fixture's clock.
func at(d time.Duration) *int64 {
	ms := fixtureNow.Add(d).UnixMilli()
	return &ms
}

func codexAccount(name string, priority int, state pool.AccountState, session, week float64) pool.AccountStatus {
	read := fixtureNow.Add(-time.Minute).Format(time.RFC3339)
	return pool.AccountStatus{
		ID: name + ".json", Name: name + ".json", DisplayName: "Codex · " + name, Provider: pool.ProviderCodex, State: state, Priority: priority,
		ExcludedModels: []string{}, Models: []string{"gpt-6-astra"}, UsageAt: &read,
		Usage: &pool.Usage{Provider: pool.ProviderCodex, Session: &pool.UsageWindow{UsedPercent: session, ResetsAt: at(44 * time.Minute)}, Weekly: &pool.UsageWindow{UsedPercent: week, ResetsAt: at(18 * time.Hour)}},
	}
}

func reply(accounts ...pool.AccountStatus) usageReply {
	return usageReply{EvaluatedAt: fixtureNow.Format(time.RFC3339), Accounts: accounts}
}

func TestProviderWithNobodyLeftNamesWhoIsBackFirst(t *testing.T) {
	health := healthReply{EvaluatedAt: fixtureNow.Format(time.RFC3339)}
	spent, resting := codexAccount("Spent", -100, pool.StateExhausted, 10, 100), codexAccount("Tired", 40, pool.StateSessionLimited, 100, 40)
	contains(t, "nobody", statusText(health, reply(spent, resting)), "Codex 30% left No Codex account can take requests. Tired is back in 44m.")

	// When a manual rule is what stops the provider, say which command lifts it.
	paused := codexAccount("Work", 100, pool.StateReady, 10, 20)
	paused.Manual, paused.ExcludedModels = &pool.ManualRule{Kind: "paused"}, []string{"*"}
	contains(t, "paused", statusText(health, reply(spent, paused)), "Codex · Work is paused. Bring it back: conduit resume Work.json")
	aside := codexAccount("Work", 100, pool.StateReady, 10, 20)
	aside.Manual, aside.ExcludedModels = &pool.ManualRule{Kind: "sidelined", By: "Spent.json"}, []string{"*"}
	spent.Manual = &pool.ManualRule{Kind: "pinned"}
	contains(t, "pinned", statusText(health, reply(spent, aside)), "A pin keeps the other Codex accounts out. Use them again: conduit unpin codex")
}

func TestBurnOrderAndReasons(t *testing.T) {
	_, usage := scenario(t, "healthy")
	text := burnText(usage, false)
	contains(t, "healthy", text,
		"ACCOUNT STATE 5-HOUR LEFT WEEK LEFT RESETS",
		"1 Studio Ready 66% 38% in 18h 2 Work Ready 82% 73% in 4d Fable limit used up, back in 2d.",
		"3 Backup Resting 7% 59% in 6d Near the end of its 5-hour window, so the others go first. Back in 52m.",
		"3 Reserve On credits 0% 0% in 2d 48 credits left. Only gpt-6-luna and gpt-5.6-luna may spend them.",
		"Google (antigravity) 1 Primary Ready", "1 Grok Ready None 84%")
	contains(t, "used", burnText(usage, true), "5-HOUR USED WEEK USED", "1 Studio Ready 34% 62% in 18h")

	// A pin sorts the way it routes: the pinned account first, the rest last and out of line.
	pinned, aside, paused := codexAccount("B", 200, pool.StateReady, 12, 31), codexAccount("A", 100, pool.StateReady, 28, 54), codexAccount("C", 99, pool.StateReady, 0, 0)
	pinned.Manual = &pool.ManualRule{Kind: "pinned"}
	aside.Manual, aside.ExcludedModels = &pool.ManualRule{Kind: "sidelined", By: "B.json"}, []string{"*"}
	paused.Manual, paused.ExcludedModels = &pool.ManualRule{Kind: "paused"}, []string{"*"}
	contains(t, "pin", burnText(reply(paused, aside, pinned), false),
		"1 B Pinned 88% 69% in 18h Pinned, so no other Codex account is used. Undo: conduit unpin codex - A Set aside 72% 46% in 18h - C Paused")

	held := codexAccount("Held", 100, pool.StateReady, 5, 10)
	held.Provider, held.Usage.Provider, held.DisplayName = pool.ProviderClaude, pool.ProviderClaude, "Claude · Held"
	on := true
	held.Usage.ExtraUsageEnabled, held.ExcludedModels = &on, []string{"*"}
	contains(t, "extra usage", burnText(reply(held), false), "- Held Held back 95% 90% in 18h Paid extra usage is on. Turn it off in your Claude settings")
	contains(t, "extra usage status", statusText(healthReply{EvaluatedAt: fixtureNow.Format(time.RFC3339)}, reply(held)), "No Claude account can take requests.", "Claude · Held is held back because paid extra usage is on.")

	cooling := codexAccount("Hot", 100, pool.StateReady, 5, 10)
	cooling.Cooldowns = []pool.ProxyCooldown{{Scope: "credential", RetryAt: *at(4 * time.Minute), Reason: "rate-limit"}}
	contains(t, "cooling", burnText(reply(cooling, codexAccount("Next", 99, pool.StateReady, 0, 50)), false),
		"1 Next Ready", "2 Hot Cooling down", "Rate limited. Back in 4m.")

	// The only account near the end of its window is still the one in use.
	contains(t, "alone", burnText(reply(codexAccount("Solo", 100, pool.StateReady, 95, 10)), false), "1 Solo Ready 5%", "which resets in 44m.")

	// Credits nobody may spend do not make an account usable.
	broke := codexAccount("Broke", -10, pool.StateCredits, 0, 100)
	balance := 12.5
	broke.ExcludedModels, broke.Usage.Credits, broke.Usage.BankedResets = []string{"*"}, &pool.CreditInfo{HasCredits: true, Balance: &balance}, 2
	broke.ResetCredits = &pool.ResetCreditsInfo{CheckedAt: *broke.UsageAt, AvailableCount: 2}
	contains(t, "unspendable", burnText(reply(broke), false), "1 Broke Used up", "12.5 credits left, but no model may spend them.", "2 banked resets ready to use. The week resets by itself in 18h, so use one only if work cannot wait: conduit resets use Broke.json")
}

// A reading from a server that sends little must not crash or promise anything.
func TestSparseReadings(t *testing.T) {
	var usage usageReply
	if err := json.Unmarshal([]byte(`{"accounts":[{"id":"x","provider":"codex","usage":null},{"id":"y","provider":"other"},{"id":"z","provider":"claude","state":"ready","usage":{}}]}`), &usage); err != nil {
		t.Fatal(err)
	}
	contains(t, "sparse", burnText(usage, false), "- x Held back Unknown Unknown Unknown It has no usage reading yet.")
	contains(t, "sparse status", statusText(healthReply{}, usage), "No Codex account can take requests.")
}

func TestTablesStayWithinTheirWidth(t *testing.T) {
	for _, name := range []string{"healthy", "credits", "attention", "stale", "many", "fleet", "swarm"} {
		_, usage := scenario(t, name)
		text := burnText(usage, false)
		assertWidth(t, name, text)
		if strings.Contains(text, "exhausted") || strings.Contains(text, "scoped") || strings.Contains(text, "P100") {
			t.Errorf("%s: engine words in the table:\n%s", name, text)
		}
	}
}

func TestExplainReasons(t *testing.T) {
	explain := func(scenarioName, model string) string {
		_, usage := scenario(t, scenarioName)
		for _, m := range pool.ComputeAvailability(usage.Accounts, fixtureNow) {
			if m.ID == model {
				var out strings.Builder
				writeExplain(&out, m, "", usage, false)
				return out.String()
			}
		}
		t.Fatalf("no %s in %s", model, scenarioName)
		return ""
	}
	contains(t, "fable", explain("healthy", "claude-fable-5-2"),
		"claude-fable-5-2 can run now, on 2 accounts.", "1 Studio Yes Week resets in 18h", "2 Work No Fable limit used up, back in 2d",
		"3 Backup Yes Near the end of its 5-hour window, so the others go first")
	contains(t, "credits", explain("credits", "gpt-6-luna"), "but only by spending credits.", "1 Pro Max Yes By spending credits")
	contains(t, "no credits", explain("credits", "gpt-6-astra"), "gpt-6-astra cannot run now.", "Allowance used up, and this model may not spend credits")
	contains(t, "stale", explain("stale", "claude-opus-5-5"), "no fresh usage reading", "- Backup No Its last usage reading is from 46m ago")
	contains(t, "signed out", explain("attention", "claude-opus-5-5"), "- Backup No Signed out")
}

// Requests go on after a failed check. Nobody should have to guess on what reading.
func TestAFailedCheckIsSaidWhereTheAccountGoesOn(t *testing.T) {
	explain := func(a pool.AccountStatus) string {
		var out strings.Builder
		for _, m := range pool.ComputeAvailability([]pool.AccountStatus{a}, fixtureNow) {
			writeExplain(&out, m, "", reply(a), false)
		}
		return out.String()
	}
	read := fixtureNow.Add(-12 * time.Minute).Format(time.RFC3339)
	old := codexAccount("Old", 100, pool.StateReady, 10, 20)
	old.CheckError, old.UsageAt = "usage: upstream HTTP 503", &read
	contains(t, "explain", explain(old), "gpt-6-astra can run now, on 1 account.", "1 Old Yes The last usage check failed. Conduit goes on with the reading from 12m ago")
	contains(t, "burn", burnText(reply(old), false), "1 Old Ready 90% 80% in 18h The last usage check failed. Conduit goes on with the reading from 12m ago.")

	// An account with credits does not go on, where none may be spent.
	balance := 50.0
	held := old
	held.Usage = &pool.Usage{Provider: pool.ProviderCodex, Weekly: old.Usage.Weekly, Credits: &pool.CreditInfo{HasCredits: true, Balance: &balance}}
	held.ExcludedModels = []string{"*"}
	contains(t, "held", explain(held), "- Old No The last usage check failed, and it waits for the next one so that no credits are spent")
	contains(t, "held burn", burnText(reply(held), false), "- Old Held back", "The last usage check failed, and it waits for the next one so that no credits are spent.")
	near := codexAccount("Near", 100, pool.StateReady, 10, 98)
	near.Usage.Credits, near.ExcludedModels = held.Usage.Credits, []string{"gpt-6-astra"}
	contains(t, "near", explain(near), "- Near No Its allowance is nearly used up, and it stops here so that no credits are spent")
	near.Models = []string{"gpt-6-astra", "gpt-6-luna"}
	contains(t, "some", burnText(reply(near), false), "1 Near Ready 90% 2% in 18h Some models are held back, so that no credits are spent.")
}

func TestPreflightWords(t *testing.T) {
	for want, res := range map[string]preflightResult{
		"m is ready. 2 accounts can take it now.":          {Model: "m", Ready: true, ReasonCode: "ready", Detail: &pool.ModelAvailability{EligibleCount: 2}},
		"Conduit is ready.":                                {Ready: true, ReasonCode: "ready", Explanation: "Ready."},
		"Team models is ready.":                            {Provider: "codex", Ready: true, ReasonCode: "ready", Explanation: "Team models has eligible capacity."},
		"m is ready. It can run only by spending credits.": {Model: "m", Ready: true, CreditOnly: true, ReasonCode: "ready_credits"},
		"m is not ready. No account can take it now. See each one: conduit explain m":             {Model: "m", ReasonCode: "pool_unavailable"},
		"m is not ready. Daily UTC request budget exhausted for client \"app\".":                  {Model: "m", ReasonCode: "requests_budget", Explanation: "Daily UTC request budget exhausted for client \"app\"."},
		"m is not ready. It can run only by spending credits, and this client may not.":           {Model: "m", ReasonCode: "credits_preserve", CreditOnly: true},
		"m is not ready. It could go on to spend credits, and this client may not.":               {Model: "m", ReasonCode: "credits_preserve"},
		"m is not ready. It is cooling down after a rate limit (HTTP 429). Try again in 30s, at ": {Model: "m", ReasonCode: "cooldown", RetryAfterSeconds: 30, Explanation: "Model m is cooling down (Upstream returned HTTP 429)."},
	} {
		var out strings.Builder
		writePreflight(&out, res, fixtureNow, false)
		if !strings.HasPrefix(out.String(), want) {
			t.Errorf("got %q, want %q", out.String(), want)
		}
	}
}

func TestDoctorAccounts(t *testing.T) {
	ready, out := codexAccount("A", 100, pool.StateReady, 0, 0), codexAccount("B", -200, pool.StateSignedOut, 0, 0)
	for _, tc := range []struct {
		embedded, answered  bool
		saved               int
		live                []pool.AccountStatus
		status, say, repair string
	}{
		{status: "", say: ""},
		{embedded: true, status: "warn", say: "No account is signed in", repair: "conduit login codex"},
		{embedded: true, saved: 2, status: "ok", say: "2 saved sign-ins"},
		{embedded: true, saved: 1, answered: true, status: "warn", say: "No account is in use", repair: "--archived"},
		{embedded: true, saved: 1, answered: true, live: []pool.AccountStatus{ready}, status: "ok", say: "1 account signed in"},
		{answered: true, live: []pool.AccountStatus{ready, out}, status: "warn", say: "1 of 2 accounts signed in. Signed out: Codex · B", repair: "conduit login codex"},
		{answered: true, live: []pool.AccountStatus{out}, status: "warn", say: "No account is signed in", repair: "conduit login codex"},
	} {
		status, say, repair := accountsCheck(tc.embedded, tc.saved, tc.answered, tc.live)
		if status != tc.status || !strings.Contains(say, tc.say) || !strings.Contains(repair, tc.repair) || tc.say == "" && say != "" {
			t.Errorf("%+v: %q %q %q", tc, status, say, repair)
		}
	}
	if strings.Contains(secretRepair("env:NAME"), "store") || !strings.Contains(secretRepair("store:a/b"), "secret store") || strings.Contains(secretRepair("literal-key"), "literal") {
		t.Error("the advice does not match where the key comes from")
	}
}

// The 60s in starter files up to v0.3.5 stays in force, so doctor has to point it out.
func TestDoctorPointsAtAShortWaitForAnswers(t *testing.T) {
	for wait, say := range map[time.Duration]string{
		time.Minute: "within 60 seconds", 45 * time.Second: "within 45 seconds", 1500 * time.Millisecond: "within 2 seconds",
		61 * time.Second: "", 10 * time.Minute: "",
	} {
		message, repair := waitCheck(wait)
		if (message != "") != (say != "") || !strings.Contains(message, say) {
			t.Errorf("%s: %q", wait, message)
		}
		if say != "" && (!strings.Contains(repair, "timeouts.response_header") || !strings.Contains(repair, "not streamed") || !strings.Contains(repair, "restart")) {
			t.Errorf("%s: %q", wait, repair)
		}
	}
}

func TestInitEndsWithTheWayToAnAnswer(t *testing.T) {
	var out strings.Builder
	writeFirstSteps(&out, "t3-code", "/s/config.yaml", "/s/config.yaml")
	text := out.String()
	last := -1
	for _, step := range []string{"conduit setup", "conduit login codex", "conduit run codex"} {
		if i := strings.Index(text, step); i <= last {
			t.Errorf("%q is missing or out of order:\n%s", step, text)
		} else {
			last = i
		}
	}
	if strings.Contains(text, "CONDUIT_CONFIG") {
		t.Error("the default location needs no variable")
	}
	assertWidth(t, "init", text)
	out.Reset()
	writeFirstSteps(&out, "local", "/other dir/config.yaml", "/s/config.yaml")
	if !strings.Contains(out.String(), "1. Use this configuration in each terminal:  export CONDUIT_CONFIG='/other dir/config.yaml'") {
		t.Errorf("a config elsewhere is not found by the next commands:\n%s", out.String())
	}
}
