package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// resetWorld plays OpenAI with one account: its allowance, its banked resets and what a reset
// does to both. Every reply can be made to fail, to lag or to get lost after it took effect.
type resetWorld struct {
	t   *testing.T
	mu  sync.Mutex
	now time.Time
	c   *Controller

	files  []string // The sign-ins of that account. A second account of Claude is always there.
	used   float64
	resets time.Time
	banked []BankedReset

	answer     string   // Instead of using the reset.
	status     int      // Of the request to use one, when it is not 200.
	lost       bool     // The reset is used and the reply is not heard.
	blind      bool     // The balance cannot be read.
	dark       int      // The status of the usage, when it cannot be read.
	lag        bool     // The usage goes on showing the old figure.
	shown      []string // Resets that the list goes on naming after their use.
	uncounted  bool     // The usage names no count.
	credits    bool     // There are credits to go on with.
	miscounted int      // It counts so many more than there are.
	empty      bool     // The list is empty for a moment, whatever the count says.
	held       bool     // The SDK does not end its holds.
	apart      bool     // Every sign-in is an account of its own, and a reset always works.
	otherDark  int      // The status of the other account's usage, when it cannot be read.
	archived   map[string]bool

	onRedeem, onUsage, onOther func()

	done      map[string]bool // The requests that were carried out. OpenAI knows them again.
	requests  []string        // The resets that were asked for, one by one.
	ids       []string        // The IDs of those requests.
	cooldowns int
	lists     int // Of the sign-ins, which every check begins with.
	reads     int // Of this account's usage, and of the other one's.
	others    int
	log       bytes.Buffer
	events    []ResetEvent
	freed     [][]string
}

func newResetWorld(t *testing.T, used float64, resetsIn time.Duration, banked ...BankedReset) *resetWorld {
	w := &resetWorld{t: t, now: quotaNow, files: []string{"one.json"}, used: used, resets: quotaNow.Add(resetsIn), banked: banked}
	w.start("")
	return w
}

// start begins a new Conduit on what an earlier one saved.
func (w *resetWorld) start(dir string) {
	mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: w})
	w.c = NewController(mgmt, automatic(5), dir, false, slog.New(slog.NewTextHandler(&w.log, nil)), w.clock)
	w.c.EnableEmbeddedDispatch()
	w.c.resetSettle = 0
	w.c.OnResetEvent(func(e ResetEvent) { w.mu.Lock(); w.events = append(w.events, e); w.mu.Unlock() })
	w.c.OnRefilled(func(models []string) { w.mu.Lock(); w.freed = append(w.freed, models); w.mu.Unlock() })
}

func (w *resetWorld) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *resetWorld) at(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = quotaNow.Add(d)
}

func (w *resetWorld) later(d time.Duration) { w.at(w.clock().Add(d).Sub(quotaNow)) }

func banked(id string, expiresIn time.Duration) BankedReset {
	return BankedReset{ID: id, ExpiresAt: quotaNow.Add(expiresIn).UTC().Format(time.RFC3339)}
}

var requestUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (w *resetWorld) RoundTrip(r *http.Request) (*http.Response, error) {
	var raw []byte
	if r.Body != nil {
		raw, _ = io.ReadAll(r.Body)
	}
	w.mu.Lock()
	hook := func(run *func()) {
		if f := *run; f != nil {
			*run = nil
			w.mu.Unlock()
			f()
			w.mu.Lock()
		}
	}
	defer w.mu.Unlock()
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v8/management/credentials":
		w.lists++
		files := []string{`{"name":"other.json","provider":"claude","auth_index":"other"}`}
		for _, name := range w.files {
			files = append(files, fmt.Sprintf(`{"name":%q,"provider":"codex","auth_index":%q,"disabled":%v,"id_token":{"chatgpt_account_id":%q}}`, name, name, w.archived[name], w.workspace(name)))
		}
		return reply(200, `{"files":[`+strings.Join(files, ",")+`]}`)
	case "PATCH /v8/management/credentials/status":
		var change struct {
			Name     string `json:"name"`
			Disabled bool   `json:"disabled"`
		}
		if err := json.Unmarshal(raw, &change); err != nil || change.Name == "" {
			w.t.Errorf("invalid change: %s", raw)
		}
		w.archived = map[string]bool{change.Name: change.Disabled}
		return reply(200, `{"disabled":`+fmt.Sprint(change.Disabled)+`}`)
	case "GET /v8/management/credentials/models":
		return reply(200, `{"models":[{"id":"model-a"},{"id":"model-b"}]}`)
	case "POST /v8/management/routing/cooldown/reset":
		if w.held {
			return reply(502, "")
		}
		w.cooldowns++
		return reply(200, `{"status":"ok"}`)
	case "POST /v8/management/requests/api-call":
	default:
		w.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		return reply(404, "")
	}
	var req quotaRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.Header["Authorization"] != "Bearer $TOKEN$" {
		w.t.Errorf("invalid proxy call: %s", raw)
	}
	upstream := func(status int, body string) (*http.Response, error) {
		return reply(200, fmt.Sprintf(`{"status_code":%d,"body":%q}`, status, body))
	}
	switch req.Method + " " + req.URL {
	case "GET " + claudeUsageURL:
		w.others++
		hook(&w.onOther)
		if w.otherDark != 0 {
			return upstream(w.otherDark, "")
		}
		return upstream(200, `{"five_hour":null,"seven_day":{"utilization":12,"resets_at":"2031-01-01T00:00:00Z"},"extra_usage":{"is_enabled":false}}`)
	case "GET " + codexUsageURL:
		w.reads++
		count := fmt.Sprintf(`,"rate_limit_reset_credits":{"available_count":%d}`, len(w.banked)+len(w.shown)+w.miscounted)
		if w.uncounted {
			count = ""
		}
		body := fmt.Sprintf(`{"plan_type":"pro","rate_limit":{"allowed":%v,"primary_window":{"used_percent":%v,"limit_window_seconds":604800,"reset_at":%d}}%s}`, w.used < 100, w.used, w.resets.Unix(), count)
		if w.credits {
			body = strings.TrimSuffix(body, "}") + `,"credits":` + someCredits + `}`
		}
		hook(&w.onUsage)
		if w.dark != 0 {
			return upstream(w.dark, "")
		}
		return upstream(200, body)
	case "GET " + codexCreditsURL:
		if w.blind {
			return upstream(503, "")
		}
		var rows []string
		for _, b := range w.banked {
			ends, _ := json.Marshal(b.ExpiresAt)
			if b.ExpiresAt == "" {
				ends = []byte("null")
			}
			rows = append(rows, fmt.Sprintf(`{"id":%q,"status":"available","reset_type":"codex_rate_limits","expires_at":%s}`, b.ID, ends))
		}
		for _, id := range w.shown {
			rows = append(rows, fmt.Sprintf(`{"id":%q,"status":"available","reset_type":"codex_rate_limits","expires_at":%q}`, id, w.now.Add(time.Hour).Format(time.RFC3339)))
		}
		if w.empty {
			rows = nil
		}
		return upstream(200, `{"credits":[`+strings.Join(rows, ",")+`]}`)
	case "POST " + codexConsumeURL:
		var body map[string]string
		if err := json.Unmarshal([]byte(req.Data), &body); err != nil || len(body) != 2 || !requestUUID.MatchString(body["redeem_request_id"]) ||
			len(req.Header) != 3 || req.Header["Content-Type"] != "application/json" || req.Header["Chatgpt-Account-Id"] != w.workspace(req.AuthIndex) {
			w.t.Errorf("invalid request to use a reset: %s", raw)
		}
		w.requests, w.ids = append(w.requests, body["credit_id"]), append(w.ids, body["redeem_request_id"])
		hook(&w.onRedeem)
		if w.status != 0 {
			return upstream(w.status, `{"detail":"private-marker"}`)
		}
		if w.answer != "" {
			return upstream(200, fmt.Sprintf(`{"code":%q,"windows_reset":0,"credit":null}`, w.answer))
		}
		if w.done[body["redeem_request_id"]] {
			return upstream(200, `{"code":"already_redeemed","windows_reset":0,"credit":null}`)
		}
		if !w.apart && !w.spendLocked(body["credit_id"]) {
			return upstream(200, `{"code":"no_credit","windows_reset":0,"credit":null}`)
		}
		if w.done == nil {
			w.done = map[string]bool{}
		}
		w.done[body["redeem_request_id"]] = true
		if w.lost {
			return nil, errors.New("connection reset")
		}
		return upstream(200, `{"code":"reset","windows_reset":1}`)
	}
	w.t.Errorf("unexpected provider request: %s %s", req.Method, req.URL)
	return reply(404, "")
}

// useDueResets uses the resets that are due, and waits for all of them.
func (c *Controller) useDueResets(ctx context.Context) {
	var work sync.WaitGroup
	c.startDueResets(ctx, make(chan struct{}, resetWorkers), &work)
	work.Wait()
}

func (w *resetWorld) workspace(file string) string {
	if w.apart {
		return file
	}
	return "workspace"
}

// elsewhere uses a reset in OpenAI's own app.
func (w *resetWorld) elsewhere(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.spendLocked(id) {
		w.t.Fatalf("%s is not there", id)
	}
}

func (w *resetWorld) spendLocked(id string) bool {
	i := slices.IndexFunc(w.banked, func(b BankedReset) bool { return b.ID == id })
	if i < 0 {
		return false
	}
	w.banked = slices.Delete(slices.Clone(w.banked), i, i+1)
	if !w.lag {
		w.used, w.resets = 0, w.now.Add(7*day)
	}
	return true
}

// check does what the two loops do between them: a usage check, the resets that are due, and
// another look at the accounts these were about.
func (w *resetWorld) check() AccountStatus {
	w.t.Helper()
	if err := w.c.RunPass(w.t.Context(), true); err != nil {
		w.t.Fatal(err)
	}
	return w.tend()
}

func (w *resetWorld) tend() AccountStatus {
	w.t.Helper()
	w.c.useDueResets(w.t.Context())
	w.later(time.Second)
	if w.c.wantsReading(w.clock()) {
		if err := w.c.collect(w.t.Context(), checkResets); err != nil {
			w.t.Fatal(err)
		}
	}
	return w.account()
}

// read is a usage check alone.
func (w *resetWorld) read() AccountStatus {
	w.t.Helper()
	if err := w.c.RunPass(w.t.Context(), true); err != nil {
		w.t.Fatal(err)
	}
	return w.account()
}

func (w *resetWorld) account() AccountStatus {
	w.t.Helper()
	accounts := w.c.Snapshot().Accounts
	i := slices.IndexFunc(accounts, func(a AccountStatus) bool { return a.Name == "one.json" })
	if i < 0 {
		w.t.Fatalf("the account is gone from %d", len(accounts))
	}
	return accounts[i]
}

// bank is what Conduit knows about the resets of that account.
func (w *resetWorld) bank() *resetBank {
	w.c.mu.Lock()
	defer w.c.mu.Unlock()
	return w.c.bankOfLocked(w.c.runtime["one.json"], w.clock())
}

// asked fails unless exactly these resets were asked for so far.
func (w *resetWorld) asked(when string, want ...string) {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Equal(w.requests, want) {
		w.t.Fatalf("%s: asked for %v, want %v", when, w.requests, want)
	}
}

// told fails unless exactly this was told so far.
func (w *resetWorld) told(when string, want ...ResetEventKind) {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	var got []ResetEventKind
	for _, e := range w.events {
		got = append(got, e.Kind)
	}
	if !slices.Equal(got, want) {
		w.t.Fatalf("%s: told %v, want %v", when, got, want)
	}
}

func resetCode(err error) string {
	var why *ResetError
	if errors.As(err, &why) {
		return why.Code
	}
	return fmt.Sprint(err)
}

func week(a AccountStatus) float64 { return a.Usage.Weekly.UsedPercent }

func TestResetIsUsedMinutesBeforeItExpires(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 3*day), banked("second", 20*day))
	a := w.check()
	if a.ResetPlan == nil || a.ResetPlan.ID != "first" || a.Usage.BankedResets != 2 || a.ResetCredits.NextCreditID != "first" {
		t.Fatalf("days before: %+v", a.ResetPlan)
	}
	if at := w.c.nextResetCheck(w.clock()); !at.Equal(quotaNow.Add(3*day - 5*time.Minute)) {
		t.Fatalf("wakes at %s", at)
	}
	w.at(3*day - 6*time.Minute)
	w.check()
	w.asked("a minute early")
	w.at(3*day - 5*time.Minute)
	used := w.clock()
	a = w.check()
	w.asked("at its time", "first")
	if w.cooldowns != 1 || week(a) != 0 || a.Usage.BankedResets != 1 || a.State != StateReady || a.ResetPlan == nil || a.ResetPlan.ID != "second" {
		t.Fatalf("after it: account %+v, plan %+v, cooldowns %d", a, a.ResetPlan, w.cooldowns)
	}
	want := ResetUse{ID: "first", At: used.Format(time.RFC3339), Automatic: true, Why: ResetExpiring, ExpiresAt: quotaNow.Add(3 * day).Format(time.RFC3339), Window: "weekly", Refilled: 80}
	if a.LastReset == nil || *a.LastReset != want {
		t.Errorf("last reset = %+v", a.LastReset)
	}
	if len(w.events) != 1 || w.events[0] != (ResetEvent{Kind: ResetWasUsed, Account: "one.json", Use: want}) {
		t.Errorf("events = %+v", w.events)
	}
	if len(w.freed) != 1 || !slices.Equal(w.freed[0], []string{"model-a", "model-b"}) {
		t.Errorf("models freed = %v", w.freed)
	}
	for range 5 { // The other one has weeks to go.
		w.later(3 * time.Minute)
		w.check()
	}
	w.asked("afterwards", "first")
}

func TestResetIsLeftAloneUnlessAskedFor(t *testing.T) {
	for name, change := range map[string]func(*PolicySettings){
		"off":     func(s *PolicySettings) { s.UseBankedResets = false },
		"dry run": func(s *PolicySettings) { s.DryRun = true },
	} {
		t.Run(name, func(t *testing.T) {
			w := newResetWorld(t, 100, 5*day, banked("first", time.Hour))
			change(&w.c.settings)
			for minutes := 0; minutes < 75; minutes += 3 {
				w.at(time.Duration(minutes) * time.Minute)
				w.check()
			}
			w.asked("without permission")
			w.told("at its end", ResetExpired)
			if e := w.events[0]; !w.c.nextResetCheck(quotaNow).IsZero() || e.Count != 1 || e.Automatic != (name == "dry run") || e.DryRun != (name == "dry run") {
				t.Fatalf("event = %+v", w.events[0])
			}
			if _, _, err := w.c.UseReset(t.Context(), "one", "first"); name == "dry run" && resetCode(err) != ResetDryRun {
				t.Errorf("by hand: %v", err)
			}
		})
	}
	// Whoever switches it off, or a dry run on, while Conduit is still reading, is heard.
	for _, change := range []func(*PolicySettings){func(s *PolicySettings) { s.UseBankedResets = false }, func(s *PolicySettings) { s.DryRun = true }} {
		w := newResetWorld(t, 100, 5*day, banked("first", time.Hour))
		w.read()
		w.onUsage = func() {
			settings := w.c.Snapshot().Settings
			change(&settings)
			if _, err := w.c.UpdateSettings(settings, ""); err != nil {
				t.Error(err)
			}
		}
		w.c.useDueResets(t.Context())
		w.asked("after it was switched off")
	}
}

func TestUsedUpAccountIsRefilledAtOnce(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 3*day))
	w.check()
	w.asked("with allowance left")
	w.at(time.Hour)
	w.used = 100
	if a := w.check(); a.State != StateReady || w.events[0].Use.Why != ResetUsedUp {
		t.Fatalf("used up: %+v, %+v", a, w.events)
	}
	w.asked("used up", "first")
	// Out of the line for now, nobody waits for it. It is kept for the last minutes.
	w = newResetWorld(t, 100, 5*day, banked("first", 3*day))
	if err := w.c.SetOverrides([]Override{{Kind: OverridePause, Account: "one.json", Provider: ProviderCodex}}); err != nil {
		t.Fatal(err)
	}
	if a := w.check(); a.ResetPlan == nil || a.ResetPlan.Why != ResetExpiring || a.ResetPlan.At != quotaNow.Add(3*day-5*time.Minute).Format(time.RFC3339) {
		t.Fatalf("paused: plan %+v", a.ResetPlan)
	}
	w.asked("paused")
	w.at(3*day - 4*time.Minute)
	w.check()
	w.asked("paused, in the last minutes", "first")
}

// One reset at a time: the next may only go once the last one shows, whoever used that.
func TestOneNeedNeverTakesTwoResets(t *testing.T) {
	two := func(t *testing.T) *resetWorld {
		return newResetWorld(t, 100, 6*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour))
	}
	minutes := func(w *resetWorld, n int) {
		for range n {
			w.later(3 * time.Minute)
			w.check()
		}
	}
	t.Run("the usage lags", func(t *testing.T) {
		w := two(t)
		w.lag = true
		w.check()
		if at := w.c.nextResetCheck(w.clock()); at.Sub(w.clock()) != unseenCheck {
			t.Errorf("looks for the effect in %s", at.Sub(w.clock()))
		}
		minutes(w, 10)
		w.asked("on an old reading", "first")
		// It shows at last, and the account runs out again. No account needs two within the hour.
		w.lag, w.used = false, 3
		minutes(w, 1)
		w.used = 100
		if minutes(w, 1); !w.account().ResetPlan.Due(w.clock()) && w.account().ResetPlan.Doubt != DoubtSettling {
			t.Errorf("held back without saying so: %+v", w.account().ResetPlan)
		}
		minutes(w, 5)
		w.asked("within the hour", "first")
		minutes(w, 5)
		w.asked("the next one", "first", "second")
	})
	t.Run("a reply is lost and the list drops the reset late", func(t *testing.T) {
		w := two(t)
		w.lag, w.lost, w.shown = true, true, []string{"first"}
		w.check()
		w.told("nothing is certain")
		w.lost, w.shown = false, nil
		minutes(w, 6)
		w.asked("after a lost reply", "first")
		w.told("once the list says so", ResetWasUsed)
		if w.cooldowns != 1 {
			t.Errorf("holds ended %d times", w.cooldowns)
		}
	})
	t.Run("the usage shows it, and then the old figure again", func(t *testing.T) {
		w := two(t)
		resets := w.resets
		w.check()
		if week(w.account()) != 0 {
			t.Fatal("it does not show")
		}
		w.used, w.resets = 100, resets
		minutes(w, 10)
		w.asked("on a figure from before", "first")
	})
	t.Run("a restart in between", func(t *testing.T) {
		w, dir := two(t), t.TempDir()
		w.start(dir)
		w.lag = true
		w.check()
		w.start(dir)
		if a := w.check(); a.LastReset == nil || a.LastReset.ID != "first" || !a.LastReset.Automatic {
			t.Errorf("last reset = %+v", a.LastReset)
		}
		minutes(w, 5)
		w.asked("after a restart", "first")
	})
	t.Run("a stop during the request", func(t *testing.T) {
		w, dir := two(t), t.TempDir()
		w.start(dir)
		w.read()
		w.lag = true
		file := filepath.Join(dir, "state", "pool-runtime.json")
		var saved []byte
		w.onRedeem = func() { saved, _ = os.ReadFile(file) } // The machine stops here.
		w.c.useDueResets(t.Context())
		if !strings.Contains(string(saved), `"open"`) {
			t.Fatalf("saved before the request: %s", saved)
		}
		if err := os.WriteFile(file, saved, 0o600); err != nil {
			t.Fatal(err)
		}
		w.start(dir)
		w.events = nil
		w.check()
		minutes(w, 5)
		w.asked("after the stop", "first")
		w.told("by the next Conduit", ResetWasUsed)
	})
	t.Run("the owner uses one elsewhere", func(t *testing.T) {
		w := two(t)
		w.used = 80
		w.check()
		w.lag, w.used = true, 100
		w.elsewhere("first")
		minutes(w, 5)
		w.asked("on top of the owner's own")
		if w.told("that was not Conduit"); w.cooldowns != 1 {
			t.Errorf("the account stays on hold: %d", w.cooldowns)
		}
	})
	t.Run("one account signed in twice", func(t *testing.T) {
		w := two(t)
		w.files = append(w.files, "two.json")
		w.lag = true
		w.check()
		minutes(w, 5)
		w.asked("under two names", "first")
	})
	t.Run("a new sign-in", func(t *testing.T) {
		w := two(t)
		w.lag = true
		w.check()
		w.c.InvalidateCredential("one.json")
		minutes(w, 5)
		w.asked("after signing in again", "first")
	})
	t.Run("a reading from before the reset comes in after it", func(t *testing.T) {
		w := two(t)
		w.read()
		w.used = 99 // What the slow check reads. The account runs out right after.
		w.onUsage = func() {
			w.used, w.lag = 100, true
			w.later(time.Second)
			if _, _, err := w.c.UseReset(t.Context(), "one", "first"); err != nil {
				t.Error(err)
			}
		}
		w.read()
		minutes(w, 5)
		w.asked("on the old reading", "first")
	})
	t.Run("a person uses one while Conduit reads for another", func(t *testing.T) {
		w := two(t)
		w.c.settings.BankedResetLeadMinutes = MaxResetLeadMinutes
		w.used = 99 // What Conduit reads. The account runs out right after.
		w.read()
		w.onUsage = func() {
			w.used, w.lag = 100, true
			w.later(time.Second)
			if _, _, err := w.c.UseReset(t.Context(), "one", "first"); err != nil {
				t.Error(err)
			}
		}
		w.c.useDueResets(t.Context())
		minutes(w, 5)
		w.asked("on top of the person's own", "first")
	})
}

// What came of a request is only told when it is certain, and then once.
func TestLostReplies(t *testing.T) {
	near := func(t *testing.T) *resetWorld { return newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute)) }
	t.Run("it was used", func(t *testing.T) {
		w := near(t)
		w.lost = true
		if a := w.check(); a.LastReset == nil || week(a) != 0 || w.cooldowns != 1 {
			t.Fatalf("last %+v, cooldowns %d", a.LastReset, w.cooldowns)
		}
		w.told("by the balance", ResetWasUsed)
	})
	t.Run("it never arrived", func(t *testing.T) {
		w := near(t)
		w.status = 502
		w.check()
		w.told("nothing yet")
		w.later(30 * time.Second)
		w.check()
		w.asked("without waiting", "first")
		w.status = 0
		w.later(time.Minute)
		w.check()
		w.asked("again", "first", "first")
		w.told("the second time", ResetWasUsed)
		if w.ids[0] != w.ids[1] {
			t.Errorf("a repeated request must be the same one: %v", w.ids)
		}
	})
	t.Run("OpenAI remembers it", func(t *testing.T) {
		w := near(t)
		w.status = 504
		w.check()
		w.status, w.answer = 0, "already_redeemed"
		w.later(time.Minute)
		w.check()
		w.told("asked again", ResetWasUsed)
	})
	t.Run("a balance that proves nothing", func(t *testing.T) {
		for name, change := range map[string]func(*resetWorld){
			"an empty list":  func(w *resetWorld) { w.empty = true },
			"no count":       func(w *resetWorld) { w.empty, w.uncounted = true, true },
			"no list at all": func(w *resetWorld) { w.blind = true },
		} {
			w := near(t)
			w.read()
			w.status = 502
			w.onRedeem = func() { change(w) }
			w.tend()
			w.told(name)
			w.status, w.empty, w.uncounted, w.blind = 0, false, false, false
			w.later(time.Minute)
			w.check()
			w.asked(name, "first", "first")
			w.told(name+", then a good one", ResetWasUsed)
		}
	})
	for name, used := range map[string]bool{"it expired unused": false, "it was used, and then expired": true} {
		t.Run(name, func(t *testing.T) {
			w := near(t)
			w.read()
			w.at(3 * time.Minute)
			w.onRedeem = func() { w.blind = true }
			if w.lost = used; !used {
				w.status = 502
			}
			w.c.useDueResets(t.Context())
			// Gone from the list either way, so the usage has to say. It gets an hour for that.
			w.at(5 * time.Minute)
			w.blind, w.banked = false, nil
			if w.read(); !used {
				w.told(name + ", a minute later")
			}
			w.at(64 * time.Minute)
			w.read()
			w.told(name, map[bool]ResetEventKind{true: ResetWasUsed, false: ResetExpired}[used])
		})
	}
	t.Run("the list goes on naming it", func(t *testing.T) {
		w := near(t)
		w.shown = []string{"first"}
		w.banked = []BankedReset{banked("first", 4*time.Minute)}
		w.check()
		w.used = 1
		for range 3 {
			w.later(time.Minute)
			if a := w.check(); a.ResetCredits != nil && a.ResetCredits.holds("first") || a.LastReset.Refilled != 80 {
				t.Fatalf("shown again: %+v, last %+v", a.ResetCredits, a.LastReset)
			}
		}
		w.asked("once", "first")
		w.told("once", ResetWasUsed)
	})
}

func TestResetByHand(t *testing.T) {
	use := func(w *resetWorld, id string) string {
		w.read()
		w.later(time.Second)
		_, got, err := w.c.UseReset(t.Context(), "one", id)
		w.later(time.Second)
		if err == nil {
			return "used " + got.ID
		}
		return resetCode(err)
	}
	three := func() *resetWorld {
		w := newResetWorld(t, 30, 5*day, banked("later", 9*day), banked("sooner", 8*day), BankedReset{ID: "endless"})
		w.c.settings.UseBankedResets = false // By hand it works either way.
		return w
	}
	for id, want := range map[string]string{"": ResetUnnamed, "later": "used later", "endless": "used endless", "nope": ResetNone} {
		if got := use(three(), id); got != want {
			t.Errorf("asked for %q: %s, want %s", id, got, want)
		}
	}
	for name, tc := range map[string]struct {
		want   string
		change func(*resetWorld)
	}{
		"nothing used":       {ResetNothingUsed, func(w *resetWorld) { w.used = 0 }},
		"none there":         {ResetNone, func(w *resetWorld) { w.banked = nil }},
		"no list":            {ResetUnread, func(w *resetWorld) { w.blind = true }},
		"kept":               {ResetTooEarly, func(w *resetWorld) { w.answer = "nothing_to_reset" }},
		"used elsewhere":     {ResetNone, func(w *resetWorld) { w.answer = "no_credit" }},
		"refused":            {ResetRefused, func(w *resetWorld) { w.status = 422 }},
		"rate limited":       {ResetWaiting, func(w *resetWorld) { w.status = 429 }},
		"signed out":         {ResetSignedOut, func(w *resetWorld) { w.status = 401 }},
		"an answer to doubt": {ResetUnconfirmed, func(w *resetWorld) { w.answer = "something_new" }},
		"a server error":     {ResetUnconfirmed, func(w *resetWorld) { w.status = 500 }},
	} {
		w := three()
		tc.change(w)
		if got := use(w, "sooner"); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
		if a := w.account(); a.LastReset != nil || len(w.events) != 0 || w.cooldowns != 0 {
			t.Errorf("%s was taken for a use: %+v, %+v", name, a.LastReset, w.events)
		}
	}
	out := three()
	out.read()
	out.dark = 401
	if _, _, err := out.c.UseReset(t.Context(), "one", "sooner"); resetCode(err) != ResetSignedOut {
		t.Errorf("signed out since: %v", err)
	}
	// The same request twice, and another one before the first shows.
	w := three()
	if got := use(w, "sooner"); got != "used sooner" {
		t.Fatal(got)
	}
	w.used = 1
	if got := use(w, "sooner"); got != ResetNone {
		t.Errorf("the same again: %s", got)
	}
	w = three()
	w.lag = true
	use(w, "sooner")
	if got := use(w, "later"); got != ResetSettling {
		t.Errorf("another at once: %s", got)
	}
	w.later(unseenSoon)
	if got := use(w, "later"); got != ResetSettling {
		t.Errorf("while the first does not show: %s", got)
	}
	w.used, w.resets = 30, w.clock().Add(7*day-4*time.Minute) // It shows, and as much is used since.
	if got := use(w, "later"); got != "used later" {
		t.Errorf("once it shows: %s", got)
	}
	w.used, w.resets = 30, quotaNow.Add(5*day) // This one never shows.
	w.later(unseenWait)
	if got := use(w, "endless"); got != "used endless" {
		t.Errorf("after an hour: %s", got)
	}
	// Without a new reading a person's word is enough, and what was known before.
	w = three()
	w.read()
	w.dark = 503
	w.later(2 * time.Hour)
	if _, got, err := w.c.UseReset(t.Context(), "one", "sooner"); err != nil || got.Refilled != 30 {
		t.Errorf("without a reading: %+v, %v", got, err)
	}
	if _, _, err := three().c.UseReset(t.Context(), "nobody", "sooner"); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	// Whoever asked may go away. A request on its way is seen through, and none begins after that.
	w = three()
	w.read()
	ctx, cancel := context.WithCancel(t.Context())
	w.onRedeem = cancel
	if _, got, err := w.c.UseReset(ctx, "one", "sooner"); err != nil || got.ID != "sooner" || w.account().LastReset == nil {
		t.Errorf("after the reader left: %+v, %v", got, err)
	}
	w = three()
	w.read()
	ctx, cancel = context.WithCancel(t.Context())
	w.onUsage = cancel
	if _, _, err := w.c.UseReset(ctx, "one", "sooner"); !errors.Is(err, context.Canceled) {
		t.Errorf("the reader left before: %v", err)
	}
	w.asked("the reader left before")
}

// A reset by hand during a usage check: the check keeps what it read of the others, and its old
// reading of this account does not last.
func TestResetDuringACheck(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 9*day))
	w.c.settings.UseBankedResets = false
	w.read()
	w.c.snapshot.Health.NextScheduledAt = "soon"
	reading, used := make(chan struct{}), make(chan struct{})
	w.onUsage = func() { close(reading); <-used }
	w.later(3 * time.Minute)
	done := make(chan error)
	go func() { done <- w.c.RunPass(t.Context(), true) }()
	<-reading
	w.later(time.Second)
	if _, _, err := w.c.UseReset(t.Context(), "one", "first"); err != nil {
		t.Fatal(err)
	}
	if err := w.c.collect(t.Context(), checkResets); err != nil { // Does not wait for the slow one.
		t.Fatal(err)
	}
	close(used)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := w.account(); a.LastReset == nil || a.ResetCredits != nil && a.ResetCredits.holds("first") {
		t.Fatalf("after the check: %+v, %+v", a.LastReset, a.ResetCredits)
	}
	if other := w.c.Snapshot().Accounts; *other[0].UsageAt != quotaNow.Add(3*time.Minute).Format(time.RFC3339) {
		t.Errorf("the other account's new reading was thrown away: %s", *other[0].UsageAt)
	}
	others := w.others
	if a := w.tend(); a.State != StateReady || week(a) != 0 || w.others != others {
		t.Fatalf("the next look: %+v, read the other one %d times more", a, w.others-others)
	}
	if got := w.c.Snapshot().Health.NextScheduledAt; got != "soon" {
		t.Errorf("the next check is forgotten: %q", got)
	}
}

// Whatever fails on the way, the last minutes before the end are not missed.
func TestNothingKeepsAResetFromItsLastMinutes(t *testing.T) {
	ends := 20 * time.Minute
	for name, tc := range map[string]struct {
		before func(*resetWorld) // At ten minutes, and what is still so at the end.
		again  bool              // Conduit restarts after that.
	}{
		"one failed read of the list":     {func(w *resetWorld) { w.blind = true; w.read(); w.blind = false }, false},
		"no list any more":                {func(w *resetWorld) { w.blind = true; w.read() }, false},
		"a new count and no list":         {func(w *resetWorld) { w.blind = true; w.banked = append(w.banked, banked("new", 9*day)); w.read() }, false},
		"a usage without the count":       {func(w *resetWorld) { w.uncounted = true; w.read(); w.uncounted = false }, false},
		"no usage at the end":             {func(w *resetWorld) { w.dark = 429 }, false},
		"one rejected sign-in":            {func(w *resetWorld) { w.dark = 401; w.read(); w.dark = 0 }, false},
		"a restart":                       {func(*resetWorld) {}, true},
		"a restart with the usage paused": {func(w *resetWorld) { w.dark = 429; w.read(); w.dark = 0 }, true},
	} {
		t.Run(name, func(t *testing.T) {
			w, dir := newResetWorld(t, 80, 5*day, banked("first", ends)), t.TempDir()
			w.start(dir)
			w.check()
			w.at(10 * time.Minute)
			tc.before(w)
			if tc.again {
				w.start(dir)
				w.read()
			}
			for _, before := range []time.Duration{5 * time.Minute, 4 * time.Minute, 3 * time.Minute} {
				w.at(ends - before)
				w.c.useDueResets(t.Context())
			}
			w.asked("in the last minutes", "first")
		})
	}
	// What is used of a week only grows, so an old reading will do. Only then, though.
	for name, again := range map[string]bool{"unread for hours": false, "unread for hours, and a restart": true} {
		w, dir := newResetWorld(t, 80, 5*day, banked("first", 2*time.Hour)), t.TempDir()
		w.start(dir)
		w.c.settings.BankedResetLeadMinutes = 60
		w.c.settings.UseBankedResets = false
		w.check()
		w.c.settings.UseBankedResets = true
		w.dark = 429
		w.at(70 * time.Minute)
		w.check()
		w.asked(name + ", with time left")
		if again {
			w.start(dir)
		}
		w.at(2*time.Hour - 3*time.Minute)
		w.read()
		w.tend()
		w.asked(name, "first")
	}
	// Another week has begun since then. Nobody knows anything about that one.
	w := newResetWorld(t, 80, time.Hour, banked("first", 2*time.Hour))
	w.check()
	w.dark = 429
	w.at(2*time.Hour - 3*time.Minute)
	w.check()
	w.asked("on a reading from last week")
}

func TestPutOffNeverSkipsTheEnd(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 3*time.Hour), banked("second", 9*day))
	w.read()
	wait := func(err error) time.Duration {
		w.c.putOff("one.json", err)
		return w.bank().after.Sub(w.clock())
	}
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		if got := wait(notUsed(ResetWaiting)); got != want*time.Minute {
			t.Errorf("waits %s, want %dm", got, want)
		}
	}
	if got := wait(notUsed(ResetNotDue)); got != resetRetry {
		t.Errorf("not due yet: waits %s", got)
	}
	w.at(3*time.Hour - 20*time.Minute) // Five minutes before the end is in a quarter of an hour.
	if got := wait(notUsed(ResetWaiting)); got != 15*time.Minute {
		t.Errorf("close to the end: waits %s", got)
	}
	w.at(3 * time.Hour) // It is over, and the next one starts afresh.
	if got := wait(notUsed(ResetWaiting)); got != resetRetry {
		t.Errorf("another reset: waits %s", got)
	}
}

// Resets that were given to everybody expire at the same moment. Accounts that do not answer
// must not cost the others their turn.
func TestAccountsDoNotWaitForEachOther(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.files, w.apart = []string{"a.json", "b.json", "one.json"}, true
	w.read()
	stuck := make(chan struct{})
	w.onUsage = func() { <-stuck } // The first of them.
	done := make(chan struct{})
	go func() { w.c.useDueResets(t.Context()); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		asked := len(w.requests)
		w.mu.Unlock()
		if asked > 0 {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the others waited")
		}
	}
	close(stuck)
	<-done
}

func TestHoldOfARefilledAccountIsEndedLater(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.held = true
	w.check()
	if w.asked("once", "first"); w.cooldowns != 0 || !w.c.runtime["one.json"].held {
		t.Fatal("the hold is forgotten")
	}
	w.held = false
	w.later(3 * time.Minute)
	if w.check(); w.cooldowns != 1 || w.c.runtime["one.json"].held {
		t.Errorf("not tried again: %d", w.cooldowns)
	}
}

func TestExpiredResetSaysWhatSpokeAgainstIt(t *testing.T) {
	for name, tc := range map[string]struct {
		used   float64
		resets time.Duration
		status int
		doubt  string
	}{
		"nothing to refill":  {0, 5 * day, 0, DoubtNothingUsed},
		"the week goes on":   {30, day, 0, DoubtLasts},
		"the provider won't": {60, 5 * day, 422, ""},
	} {
		w := newResetWorld(t, tc.used, tc.resets, banked("first", 20*time.Minute))
		w.status = tc.status
		for minute := range 25 {
			w.at(time.Duration(minute) * time.Minute)
			if minute == 20 {
				w.banked = nil
			}
			w.check()
		}
		w.told(name, ResetExpired)
		if e := w.events[0]; e.Doubt != tc.doubt || !e.Automatic || e.Count != 1 {
			t.Errorf("%s: event = %+v", name, e)
		}
		if asked := len(w.requests); (tc.status != 0) != (asked > 0) || asked > 6 {
			t.Errorf("%s: asked %d times", name, asked)
		}
	}
	// It is told once, also while the balance cannot be read.
	w := newResetWorld(t, 0, 5*day, banked("first", 4*time.Minute), banked("second", 9*day))
	w.check()
	w.blind = true
	for range 5 {
		w.later(3 * time.Minute)
		w.check()
	}
	w.told("while the list is down", ResetExpired)
}

// The list has the last word on when a reset ends, earlier or later.
func TestExpiryDateMoves(t *testing.T) {
	w := newResetWorld(t, 60, 5*day, banked("first", time.Hour))
	w.check()
	w.banked = []BankedReset{banked("first", 2*day)}
	for minutes := 15; minutes <= 90; minutes += 5 {
		w.at(time.Duration(minutes) * time.Minute)
		if a := w.check(); a.ResetPlan == nil || a.ResetPlan.At != quotaNow.Add(2*day-5*time.Minute).Format(time.RFC3339) {
			t.Fatalf("after %d minutes: plan %+v", minutes, a.ResetPlan)
		}
	}
	w.asked("past its old date")
	w.told("past its old date")
	w.banked = []BankedReset{banked("first", 2*time.Hour)}
	w.at(110 * time.Minute)
	w.check()
	w.at(116 * time.Minute)
	w.check()
	w.asked("before its new one", "first")
}

func TestUsedUpSince(t *testing.T) {
	w, dir := newResetWorld(t, 100, 5*day), t.TempDir()
	w.start(dir)
	since := func() time.Duration {
		return time.UnixMilli(w.read().Usage.Weekly.FullSince).Sub(quotaNow)
	}
	w.at(time.Hour)
	first := since()
	w.at(4 * time.Hour)
	if got := since(); first != time.Hour || got != first {
		t.Errorf("used up since %s, then %s", first, got)
	}
	w.start(dir) // Readings do not outlive a restart. The history does.
	if got := since(); got != first {
		t.Errorf("after a restart: %s", got)
	}
	w.resets = w.resets.Add(3 * day)
	w.at(9 * time.Hour)
	if got := since(); got != 9*time.Hour {
		t.Errorf("another week: %s", got)
	}
	w.used = 99
	if got := w.read().Usage.Weekly.FullSince; got != 0 {
		t.Errorf("with something left: %d", got)
	}
}

// Go measures between two readings of its own clock with one that stands still while a Mac
// sleeps. Deadlines are meant by the clock on the wall, so none of its readings may get in.
func TestClockIsTheOneOnTheWall(t *testing.T) {
	c := NewController(nil, DefaultPolicySettings(), "", false, nil, nil)
	if now := c.nowFn(); strings.Contains(now.String(), "m=") {
		t.Errorf("reads %s", now)
	}
	var mu sync.Mutex
	now, call := quotaNow, make(chan struct{}, 1)
	c.nowFn = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if c.pause(ctx, time.Hour, call) {
		t.Error("went on while shutting down")
	}
	call <- struct{}{}
	if !c.pause(t.Context(), time.Hour, call) || !c.pause(t.Context(), 10*time.Millisecond, call) {
		t.Error("did not end by a call or in time")
	}
	c.wallCheck = 5 * time.Millisecond
	time.AfterFunc(20*time.Millisecond, func() { mu.Lock(); now = quotaNow.Add(2 * time.Hour); mu.Unlock() })
	if begun := time.Now(); !c.pause(t.Context(), time.Hour, call) || time.Since(begun) > 10*time.Second {
		t.Error("slept on after waking up")
	}
}

// The real loops, with a clock that runs a thousand times as fast, and a provider of other
// accounts that takes ten minutes to answer just then.
func TestLoopsUseAResetInTimeAndLeaveOthersAlone(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 40*time.Minute))
	w.c.settings.IntervalSeconds = 15 * 60
	w.lag = true
	begun := time.Now()
	clock := func() time.Time { return quotaNow.Add(time.Since(begun) * 1000) }
	w.c.nowFn = clock
	w.c.wallCheck = time.Millisecond // Waits end by this clock, not by timers.
	used := make(chan ResetEvent, 9)
	w.c.OnResetEvent(func(e ResetEvent) { used <- e })
	go func() {
		for clock().Before(quotaNow.Add(20 * time.Minute)) {
			time.Sleep(time.Millisecond)
		}
		w.mu.Lock()
		w.onOther = func() { time.Sleep(600 * time.Millisecond) } // From minute 30 to 40.
		w.mu.Unlock()
	}()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.c.Run(ctx); close(done) }()
	var event ResetEvent
	select {
	case event = <-used:
	case <-time.After(20 * time.Second):
		t.Error("never used")
	}
	time.Sleep(200 * time.Millisecond) // Over three minutes on that clock.
	cancel()
	<-done
	if at := event.Use.at(); event.Kind != ResetWasUsed || at.Before(quotaNow.Add(35*time.Minute)) || !at.Before(quotaNow.Add(40*time.Minute)) {
		t.Errorf("used at %s: %+v", at.Sub(quotaNow), event)
	}
	w.asked("by the loop", "first")
	if checks := int(clock().Sub(quotaNow)/(15*time.Minute)) + 1; w.others > checks || w.reads <= w.others {
		t.Errorf("read the other account %d times in %d checks, and this one %d times", w.others, checks, w.reads)
	}
}

func TestCodexResetList(t *testing.T) {
	list, err := parseCodexResets([]byte(`{"credits":[
		{"id":"endless","status":"available","reset_type":"codex_rate_limits","expires_at":null},
		{"id":"second","status":"available","reset_type":"codex_rate_limits","expires_at":"2030-04-08T10:00:00Z"},
		{"id":"another plan","status":"available","reset_type":"codex_rate_limits","expires_at":"2030-04-02T10:00:00Z","is_supported_by_plan":false},
		{"id":"going","status":"redeeming","reset_type":"codex_rate_limits","expires_at":"2030-04-02T10:00:00Z"},
		{"id":"first","status":"available","reset_type":"codex_rate_limits","expires_at":"2030-04-05T10:00:00Z","is_supported_by_plan":true}]}`), quotaNow)
	want := []BankedReset{{ID: "first", ExpiresAt: "2030-04-05T10:00:00Z"}, {ID: "second", ExpiresAt: "2030-04-08T10:00:00Z"}, {ID: "endless"}}
	if err != nil || !slices.Equal(list.Resets, want) || list.named != 4 || !slices.Equal(list.going, []string{"going"}) {
		t.Fatalf("resets = %+v, %v", list, err)
	}
	if _, err := parseCodexResets([]byte(`{"credits":null}`), quotaNow); err == nil {
		t.Error("no list is not an empty list")
	}
	cred, other := Credential{Name: "one.json"}, Credential{Name: "two.json"}
	if one := resetRequestID(cred, "first"); one != resetRequestID(cred, "first") || one == resetRequestID(cred, "second") || one == resetRequestID(other, "first") || !requestUUID.MatchString(one) {
		t.Errorf("request ID %s", one)
	}
}

// An account with credits stops at 98 percent, so that nothing is spent unnoticed. From then on
// it sits idle, and its reset is as good as for one with nothing left.
func TestAnAccountThatStopsBeforeItsCreditsIsUsedUp(t *testing.T) {
	for _, tc := range []struct {
		name    string
		used    float64
		credits bool
		models  []string // May spend credits.
		goes    bool
	}{
		{"stopped", 98, true, nil, true},
		{"stopped for all but one model", 98, true, []string{"model-a"}, true},
		{"not yet", 97, true, nil, false},
		{"goes on with credits", 98, true, []string{"*"}, false},
		{"no credits, goes on to the end", 98, false, nil, false},
		{"nothing left", 100, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// It would expire two days before the week begins again by itself.
			w := newResetWorld(t, tc.used, 4*day, banked("first", 2*day))
			w.credits, w.c.settings.CodexCreditModels = tc.credits, tc.models
			a := w.read()
			if goes := a.ResetPlan.Due(w.clock()); goes != tc.goes || goes != (a.Usage.Weekly.FullSince != 0) {
				t.Fatalf("plan %+v, used up since %d", a.ResetPlan, a.Usage.Weekly.FullSince)
			}
			w.c.useDueResets(t.Context())
			if tc.goes {
				w.asked(tc.name, "first")
			} else {
				w.asked(tc.name)
			}
		})
	}
	// A request that waits for a reading gets it from a check for the resets as well.
	w := newResetWorld(t, 40, 5*day, banked("first", 9*day))
	w.check()
	w.later(time.Hour)
	reads := w.reads
	w.c.mu.Lock()
	w.c.wanted, w.c.wantedFor = make(chan struct{}), map[string]bool{"one.json": true}
	heard := w.c.wanted
	w.c.mu.Unlock()
	if err := w.c.collect(t.Context(), checkResets); err != nil || w.reads != reads+1 {
		t.Errorf("read %d times, %v", w.reads-reads, err)
	}
	select {
	case <-heard:
	default:
		t.Error("nobody told the request")
	}
}

// Which models may spend credits decides whether 98 percent is the end. A change of that is as
// good a reason for a reset as switching the automatic on, and has to be named the same way.
func TestRulesForCreditsDecideWhatIsUsedUp(t *testing.T) {
	pin := []Override{{Kind: OverridePin, Account: "one.json", Provider: ProviderCodex, AllowCredits: true}}
	for name, tc := range map[string]struct {
		from, to []string
		off      bool // Automatic use is switched on with the same change.
		pin      []Override
		dark     int // The usage cannot be read any more.
		goes     bool
	}{
		"every model, then none":           {from: []string{"*"}, goes: true},
		"every model, then one":            {from: []string{"*"}, to: []string{"model-a"}, goes: true},
		"and switched on":                  {from: []string{"*"}, off: true, goes: true},
		"none, then every model":           {to: []string{"*"}, off: true},
		"the same, and nothing to be read": {to: []string{"*"}, off: true, dark: 503},
		"every model by a pattern":         {to: []string{"model-*"}, off: true},
		"every model by name":              {to: []string{"model-a", "MODEL-B"}, off: true},
		"a pin that allows credits":        {off: true, pin: pin},
	} {
		t.Run(name, func(t *testing.T) {
			w := newResetWorld(t, 98, 4*day, banked("first", 2*day))
			w.credits = true
			w.c.settings.CodexCreditModels, w.c.settings.UseBankedResets = tc.from, !tc.off
			if err := w.c.SetOverrides(tc.pin); err != nil {
				t.Fatal(err)
			}
			w.read()
			w.c.useDueResets(t.Context())
			w.asked("before the change")
			next := w.c.Snapshot().Settings
			next.CodexCreditModels, next.UseBankedResets = tc.to, true
			named := w.c.RefilledAtOnce(next)
			if _, err := w.c.UpdateSettings(next, w.c.Snapshot().SettingsRevision); err != nil {
				t.Fatal(err)
			}
			w.dark = tc.dark
			w.c.useDueResets(t.Context())
			if len(w.requests) > 0 != tc.goes || len(named) > 0 != tc.goes {
				t.Errorf("named %v, and used %v right after", named, w.requests)
			}
			if full := w.account().Usage.Weekly.FullSince; !tc.goes && full != 0 {
				t.Errorf("the page says it is used up since %d", full)
			}
		})
	}
	// While the usage cannot be read, the last reading still says that the account is stopped.
	w := newResetWorld(t, 98, 4*day, banked("first", 2*day))
	w.credits = true
	w.read()
	w.dark = 503
	w.c.useDueResets(t.Context())
	w.asked("stopped, and nothing to be read", "first")
}

// The access token ran out overnight, and the computer wakes in the last minute of a reset.
func TestSignInIsRenewedBeforeAReset(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 9*time.Hour))
	w.check()
	w.at(9*time.Hour - 50*time.Second)
	w.dark = 401
	renewed := 0
	w.c.OnRenew(func(context.Context, string) error {
		renewed++
		w.mu.Lock()
		w.dark = 0
		w.mu.Unlock()
		return nil
	})
	w.c.useDueResets(t.Context())
	w.asked("in its last minute", "first")
	if renewed != 1 {
		t.Errorf("renewed %d times", renewed)
	}
}

// The first reading after a use can still show the old figure. The holds end once it does not.
func TestHoldsEndOnceAStoppedAccountIsBack(t *testing.T) {
	w := newResetWorld(t, 98, 4*day, banked("first", 2*day))
	w.credits, w.lag = true, true
	w.check()
	w.asked("stopped", "first")
	if len(w.freed) != 0 {
		t.Fatalf("back before anything shows: %v", w.freed)
	}
	w.used, w.resets, w.lag = 0, w.clock().Add(7*day), false
	w.later(time.Minute)
	w.check()
	if len(w.freed) != 1 || !slices.Equal(w.freed[0], []string{"model-a", "model-b"}) {
		t.Errorf("ended the holds of %v", w.freed)
	}
}

// A clock that is corrected forward does not make an hour pass. One that a Mac slept through
// does count where a reset would be lost.
func TestAnHourIsNotSkippedByTheClock(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 2*day), banked("second", 3*day))
	awake := time.Hour
	w.c.steady = func() time.Duration { return awake }
	w.lag = true // OpenAI's figures do not show the first one.
	w.check()
	w.asked("used up", "first")
	pass := func(clock, real time.Duration) {
		w.later(clock)
		awake += real
		w.check()
	}
	pass(3*time.Hour, 6*time.Minute)
	pass(3*time.Minute, 3*time.Minute)
	w.asked("nine minutes later", "first")
	pass(time.Hour, time.Hour)
	w.asked("an hour later", "first", "second")

	w = newResetWorld(t, 100, 5*day, banked("first", 2*day), banked("second", 2*day+3*time.Hour))
	w.c.steady = func() time.Duration { return awake }
	w.lag = true
	w.check()
	pass(2*day+2*time.Hour+56*time.Minute, time.Minute)
	w.asked("after a long sleep, in its last minutes", "first", "second")
}

// The clock was days ahead when a reset was used. Once it is right, the next one is not held up.
func TestAUseInTheFutureHoldsNothingUp(t *testing.T) {
	w := newResetWorld(t, 100, 6*day, banked("first", 3*day), banked("second", 4*day))
	w.lag = true
	w.at(2 * day)
	w.check()
	w.asked("with the clock ahead", "first")
	w.at(0)
	w.check()
	w.asked("just corrected", "first")
	w.at(time.Hour + time.Minute)
	w.check()
	w.asked("an hour later", "first", "second")
}

// Ending a rule can leave a used up account in line. Whoever does that is told before.
func TestEndingARuleNamesWhoIsRefilled(t *testing.T) {
	codex := func(kind OverrideKind, account string, credits bool) []Override {
		return []Override{{Kind: kind, Account: account, Provider: ProviderCodex, AllowCredits: credits}}
	}
	for name, tc := range map[string]struct {
		used         float64
		credits      bool
		before, then []Override
		goes         bool
	}{
		"a pin with credits is removed": {98, true, codex(OverridePin, "one.json", true), nil, true},
		"the pin may spend no more":     {98, true, codex(OverridePin, "one.json", true), codex(OverridePin, "one.json", false), true},
		"a pause ends":                  {100, false, codex(OverridePause, "one.json", false), nil, true},
		"a pause ends, with some left":  {60, false, codex(OverridePause, "one.json", false), nil, false},
		"a pause begins":                {60, false, nil, codex(OverridePause, "one.json", false), false},
		"a pin with credits begins":     {60, true, nil, codex(OverridePin, "one.json", true), false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newResetWorld(t, tc.used, 4*day, banked("first", 2*day))
			w.credits = tc.credits
			if err := w.c.SetOverrides(tc.before); err != nil {
				t.Fatal(err)
			}
			w.check()
			w.asked("before")
			named := w.c.RefilledByRules(tc.then)
			if again := w.c.RefilledByRules(tc.before); len(again) != 0 {
				t.Errorf("the rules in force refill %v", again)
			}
			if err := w.c.SetOverrides(tc.then); err != nil {
				t.Fatal(err)
			}
			w.c.useDueResets(t.Context())
			if len(named) > 0 != tc.goes || len(w.requests) > 0 != tc.goes {
				t.Errorf("named %v, and used %v right after", named, w.requests)
			}
		})
	}
}

// Two resets end one morning, twelve hours are allowed, and the computer sleeps in between. Ten
// hours are an hour, whether it was awake or not, once OpenAI shows what the first one did.
func TestASleepingComputerUsesBothInTheirTime(t *testing.T) {
	for _, lag := range []bool{false, true} {
		w := newResetWorld(t, 100, 5*day, banked("first", 12*time.Hour), banked("second", 12*time.Hour))
		w.c.settings.BankedResetLeadMinutes = 12 * 60
		awake := time.Hour
		w.c.steady = func() time.Duration { return awake }
		w.lag = lag
		w.check()
		w.asked("in the evening", "first")
		w.later(45 * time.Minute)
		awake += 45 * time.Minute
		if !lag {
			w.used = 29
		}
		w.check()
		w.at(11*time.Hour + 30*time.Minute)
		w.check()
		awake += 10 * time.Minute
		w.later(10 * time.Minute)
		w.check()
		if lag { // Nobody can tell yet whether the first one did anything.
			w.asked("in the morning, with old figures", "first")
		} else {
			w.asked("in the morning", "first", "second")
		}
	}
}

// The count is lower than the list is long: one was used a moment ago, in OpenAI's own app.
func TestCountBelowTheList(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 2*day), banked("second", 3*day))
	w.miscounted = -1
	w.check()
	w.asked("on top of somebody else's")
	w = newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute), banked("second", 3*day))
	w.miscounted = -1
	w.check()
	w.asked("in its last minutes", "first")
}

// Three resets end within half an hour, and the list is twelve minutes behind. Each is asked for
// and told once, and none is held back for one that is over and done with.
func TestAListThatLagsBehindTwoUses(t *testing.T) {
	const ends, behind = 3 * time.Hour, 12 * time.Minute
	w := newResetWorld(t, 80, 5*day, banked("first", ends), banked("second", ends), banked("third", ends+20*time.Minute))
	w.c.settings.BankedResetLeadMinutes = 15
	w.check()
	used := map[string]time.Duration{}
	for at := ends - 17*time.Minute; at < ends+20*time.Minute; at += time.Minute {
		w.at(at)
		w.used += 0.4 // The account is in use all the time.
		w.banked = slices.DeleteFunc(slices.Clone(w.banked), func(b BankedReset) bool {
			since, gone := used[b.ID]
			return b.over(w.now) || gone && at-since > behind
		})
		have, before := slices.Clone(w.banked), len(w.requests)
		w.check()
		for _, id := range w.requests[before:] {
			if _, again := used[id]; !again {
				used[id], w.banked = at, have // The list has not heard of it.
			}
		}
	}
	w.asked("one after the other", "first", "second", "third")
	w.told("each of them once", ResetWasUsed, ResetWasUsed, ResetWasUsed)

	// The answer got lost and the list lags. The usage says that it worked.
	w = newResetWorld(t, 100, 5*day, banked("first", 2*day))
	w.lost, w.shown = true, []string{"first"}
	w.check()
	for range 4 {
		w.later(2 * time.Minute)
		w.check()
	}
	w.shown = nil
	w.later(2 * time.Minute)
	w.check()
	w.told("used after all", ResetWasUsed)
}

// Somebody used the first of two that end together, and the list cannot be read.
func TestAResetThatIsGoneDoesNotCostItsTwin(t *testing.T) {
	w := newResetWorld(t, 30, 6*day, banked("first", 30*time.Minute), banked("second", 30*time.Minute))
	w.read()
	w.blind = true
	w.banked = w.banked[1:]
	for minutes := 24; minutes < 30; minutes++ {
		w.at(time.Duration(minutes) * time.Minute)
		w.check()
	}
	if len(w.requests) < 2 || w.requests[0] != "first" || w.requests[1] != "second" {
		t.Errorf("asked for %v", w.requests)
	}
}
