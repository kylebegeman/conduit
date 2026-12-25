package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// resetWorld plays a provider with one account: its allowance, its banked resets and what a
// reset does to both. Every reply can be made to fail or to get lost after it took effect.
type resetWorld struct {
	t      *testing.T
	now    time.Time
	used   float64
	resets time.Time
	banked []BankedReset

	answer    string // Instead of using the reset.
	status    int    // Of the request to use one, when it is not 200.
	lost      bool   // The reset is used and the reply is not heard.
	blind     bool   // The balance cannot be read.
	dark      bool   // The usage cannot be read.
	out       bool   // The sign-in is no longer accepted.
	lag       bool   // The usage goes on showing the old figure.
	requests  []map[string]string
	cooldowns int
	usageRead int
	others    int // Readings of a second account, which has nothing to do with it.
	onRedeem  func()
	onUsage   func()
	serial    *sync.Mutex // For the test that runs the real loop.
	c         *Controller
	events    []ResetEvent
	freed     [][]string
}

func newResetWorld(t *testing.T, used float64, resetsIn time.Duration, banked ...BankedReset) *resetWorld {
	w := &resetWorld{t: t, now: quotaNow, used: used, resets: quotaNow.Add(resetsIn), banked: banked}
	w.start("")
	return w
}

func (w *resetWorld) start(dir string) {
	settings := automatic(5)
	mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: w})
	w.c = NewController(mgmt, settings, dir, false, nil, func() time.Time { return w.now })
	w.c.EnableEmbeddedDispatch()
	w.c.resetSettle = 0
	w.c.OnResetEvent(func(e ResetEvent) { w.events = append(w.events, e) })
	w.c.OnRefilled(func(models []string) { w.freed = append(w.freed, models) })
}

func banked(id string, expiresIn time.Duration) BankedReset {
	return BankedReset{ID: id, ExpiresAt: quotaNow.Add(expiresIn).UTC().Format(time.RFC3339)}
}

func (w *resetWorld) RoundTrip(r *http.Request) (*http.Response, error) {
	if w.serial != nil {
		w.serial.Lock()
		defer w.serial.Unlock()
		w.now = w.c.nowFn()
	}
	reply := func(status int, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v8/management/credentials":
		return reply(200, `{"files":[{"name":"one.json","provider":"codex","auth_index":"test-index","id_token":{"chatgpt_account_id":"workspace"}},{"name":"two.json","provider":"claude","auth_index":"other-index"}]}`)
	case "GET /v8/management/credentials/models":
		return reply(200, `{"models":[{"id":"model-a"},{"id":"model-b"}]}`)
	case "POST /v8/management/routing/cooldown/reset":
		raw, _ := io.ReadAll(r.Body)
		if string(raw) != `{"auth_index":"test-index"}` {
			w.t.Errorf("cooldown of another account: %s", raw)
		}
		w.cooldowns++
		return reply(200, `{"status":"ok"}`)
	case "POST /v8/management/requests/api-call":
	default:
		w.t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
	}
	var req quotaRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	upstream := func(status int, body string) (*http.Response, error) {
		return reply(200, fmt.Sprintf(`{"status_code":%d,"body":%q}`, status, body))
	}
	if req.AuthIndex == "other-index" && req.URL == claudeUsageURL {
		w.others++
		return upstream(200, `{"five_hour":null,"seven_day":{"utilization":12,"resets_at":"2031-01-01T00:00:00Z"},"extra_usage":{"is_enabled":false}}`)
	}
	if err != nil || req.AuthIndex != "test-index" || req.Header["Authorization"] != "Bearer $TOKEN$" {
		w.t.Fatalf("invalid proxy call: %+v, %v", req, err)
	}
	switch req.Method + " " + req.URL {
	case "GET " + codexUsageURL:
		w.usageRead++
		if w.dark {
			return upstream(429, "")
		}
		if w.out {
			return upstream(401, "")
		}
		body := fmt.Sprintf(`{"plan_type":"pro","rate_limit":{"allowed":%v,"primary_window":{"used_percent":%v,"limit_window_seconds":604800,"reset_at":%d}},"rate_limit_reset_credits":{"available_count":%d}}`,
			w.used < 100, w.used, w.resets.Unix(), len(w.banked))
		if w.onUsage != nil {
			w.onUsage()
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
		return upstream(200, `{"credits":[`+strings.Join(rows, ",")+`]}`)
	case "POST " + codexConsumeURL:
		return w.redeem(req, upstream)
	}
	w.t.Fatalf("unexpected provider request: %s %s", req.Method, req.URL)
	return nil, nil
}

func (w *resetWorld) redeem(req quotaRequest, upstream func(int, string) (*http.Response, error)) (*http.Response, error) {
	var body map[string]string
	if err := json.Unmarshal([]byte(req.Data), &body); err != nil || len(body) != 2 || !regexpUUID.MatchString(body["redeem_request_id"]) ||
		len(req.Header) != 3 || req.Header["Content-Type"] != "application/json" || req.Header["Chatgpt-Account-Id"] != "workspace" {
		w.t.Fatalf("invalid request to use a reset: %+v, %v", req, err)
	}
	w.requests = append(w.requests, body)
	if w.onRedeem != nil {
		w.onRedeem()
	}
	if w.status != 0 {
		return upstream(w.status, `{"detail":"private-marker"}`)
	}
	if w.answer != "" {
		return upstream(200, fmt.Sprintf(`{"code":%q,"windows_reset":0,"credit":null}`, w.answer))
	}
	i := slices.IndexFunc(w.banked, func(b BankedReset) bool { return b.ID == body["credit_id"] })
	if i < 0 {
		return upstream(200, `{"code":"no_credit","windows_reset":0,"credit":null}`)
	}
	w.banked = slices.Delete(w.banked, i, i+1)
	if !w.lag {
		w.used, w.resets = 0, w.now.Add(7*day)
	}
	if w.lost {
		return nil, errors.New("connection reset")
	}
	return upstream(200, `{"code":"reset","windows_reset":1}`)
}

// check does what the background loop does each time it wakes.
func (w *resetWorld) check() AccountStatus {
	w.t.Helper()
	if err := w.c.RunPass(w.t.Context(), true); err != nil {
		w.t.Fatal(err)
	}
	if w.c.useDueResets(w.t.Context()) {
		if err := w.c.RunPass(w.t.Context(), false); err != nil {
			w.t.Fatal(err)
		}
	}
	return w.account()
}

func (w *resetWorld) account() AccountStatus {
	w.t.Helper()
	accounts := w.c.Snapshot().Accounts
	if len(accounts) != 2 || accounts[0].Name != "one.json" {
		w.t.Fatalf("got %d accounts", len(accounts))
	}
	return accounts[0]
}

func (w *resetWorld) at(d time.Duration) { w.now = quotaNow.Add(d) }

var regexpUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func resetCode(err error) string {
	var why *ResetError
	if errors.As(err, &why) {
		return why.Code
	}
	return fmt.Sprint(err)
}

func TestResetIsUsedMinutesBeforeItExpires(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 3*day), banked("second", 20*day))
	a := w.check()
	if len(w.requests) != 0 || a.ResetPlan == nil || a.ResetPlan.ID != "first" || a.Usage.BankedResets != 2 || a.ResetCredits.NextCreditID != "first" {
		t.Fatalf("days before: %+v, asked %v", a.ResetPlan, w.requests)
	}
	if at := w.c.nextResetCheck(w.now); !at.Equal(quotaNow.Add(3*day - 5*time.Minute)) {
		t.Fatalf("wakes at %s", at)
	}
	if w.at(3*day - 6*time.Minute); w.check().Usage.UsedPercentOfWeek() != 80 || len(w.requests) != 0 {
		t.Fatalf("a minute early: %v", w.requests)
	}
	w.at(3*day - 5*time.Minute)
	a = w.check()
	if len(w.requests) != 1 || w.requests[0]["credit_id"] != "first" || w.cooldowns != 1 || a.Usage.UsedPercentOfWeek() != 0 || a.Usage.BankedResets != 1 || a.State != StateReady {
		t.Fatalf("at its time: asked %v, account %+v", w.requests, a)
	}
	want := ResetUse{ID: "first", At: w.now.Format(time.RFC3339), Automatic: true, Window: "weekly", Refilled: 80}
	if a.LastReset == nil || *a.LastReset != want {
		t.Errorf("last reset = %+v", a.LastReset)
	}
	if len(w.events) != 1 || w.events[0] != (ResetEvent{Kind: ResetWasUsed, Account: "one.json", Use: want, Why: ResetExpiring}) {
		t.Errorf("events = %+v", w.events)
	}
	if len(w.freed) != 1 || !slices.Equal(w.freed[0], []string{"model-a", "model-b"}) {
		t.Errorf("models freed = %v", w.freed)
	}
	// The other one has weeks to go.
	for range 5 {
		w.now = w.now.Add(3 * time.Minute)
		w.check()
	}
	if len(w.requests) != 1 || len(w.events) != 1 {
		t.Errorf("went on: %v, %+v", w.requests, w.events)
	}
}

// UsedPercentOfWeek keeps the tests readable.
func (u *Usage) UsedPercentOfWeek() float64 { return u.Weekly.UsedPercent }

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
			if len(w.requests) != 0 || !w.c.nextResetCheck(quotaNow).IsZero() {
				t.Fatalf("used without permission: %v", w.requests)
			}
			if len(w.events) != 1 || w.events[0].Kind != ResetExpired || w.events[0].Count != 1 || w.events[0].Automatic != (name == "dry run") {
				t.Fatalf("events = %+v", w.events)
			}
		})
	}
}

func TestUsedUpAccountIsRefilledAtOnce(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 3*day))
	if w.check(); len(w.requests) != 0 {
		t.Fatal("used with allowance left")
	}
	w.at(time.Hour)
	w.used = 100
	if a := w.check(); len(w.requests) != 1 || a.State != StateReady || w.events[0].Why != ResetUsedUp {
		t.Fatalf("used up: asked %v, %+v", w.requests, w.events)
	}
	// Out of the line for now, nobody waits for it. It is kept for the last minutes.
	w = newResetWorld(t, 100, 5*day, banked("first", 3*day))
	if err := w.c.SetOverrides([]Override{{Kind: OverridePause, Account: "one.json", Provider: ProviderCodex}}); err != nil {
		t.Fatal(err)
	}
	a := w.check()
	if len(w.requests) != 0 || a.ResetPlan == nil || a.ResetPlan.Why != ResetExpiring || a.ResetPlan.At != quotaNow.Add(3*day-5*time.Minute).Format(time.RFC3339) {
		t.Fatalf("paused: asked %v, plan %+v", w.requests, a.ResetPlan)
	}
	w.at(3*day - 4*time.Minute)
	if w.check(); len(w.requests) != 1 {
		t.Fatalf("paused, in the last minutes: asked %v", w.requests)
	}
}

// One reset at a time: the next may only go once the last one shows.
func TestOneResetIsNotFollowedByAnotherOnAnOldReading(t *testing.T) {
	w := newResetWorld(t, 100, 6*day, banked("first", 2*day), banked("second", 3*day))
	w.lag = true
	w.check()
	if len(w.requests) != 1 {
		t.Fatalf("asked %v", w.requests)
	}
	if at := w.c.nextResetCheck(w.now); at.Sub(w.now) != refillCheck {
		t.Errorf("looks for the effect in %s", at.Sub(w.now))
	}
	for range 10 {
		w.now = w.now.Add(3 * time.Minute)
		if w.check(); len(w.requests) != 1 {
			t.Fatalf("a second one went after %s: %v", w.now.Sub(quotaNow), w.requests)
		}
	}
	// It shows at last, and the account runs out again.
	w.lag, w.used = false, 3
	w.now = w.now.Add(3 * time.Minute)
	w.check()
	w.used = 100
	w.now = w.now.Add(3 * time.Minute)
	if w.check(); len(w.requests) != 2 || w.requests[1]["credit_id"] != "second" {
		t.Fatalf("the next one: %v", w.requests)
	}
}

func TestLostReplyNeverUsesTwo(t *testing.T) {
	t.Run("it was used", func(t *testing.T) {
		w := newResetWorld(t, 60, 5*day, banked("first", 2*time.Minute))
		w.lost = true
		if a := w.check(); len(w.requests) != 1 || a.LastReset == nil || len(w.events) != 1 || w.events[0].Kind != ResetWasUsed {
			t.Fatalf("asked %v, last %+v, events %+v", w.requests, a.LastReset, w.events)
		}
	})
	t.Run("it was not", func(t *testing.T) {
		w := newResetWorld(t, 60, 5*day, banked("first", 4*time.Minute))
		w.status = 502
		if a := w.check(); len(w.requests) != 1 || a.LastReset != nil || len(w.events) != 0 {
			t.Fatalf("asked %v, last %+v", w.requests, a.LastReset)
		}
		w.now = w.now.Add(30 * time.Second)
		if w.check(); len(w.requests) != 1 {
			t.Fatal("did not wait")
		}
		w.status, w.now = 0, w.now.Add(time.Minute)
		if w.check(); len(w.requests) != 2 || len(w.events) != 1 {
			t.Fatalf("second try: %v, %+v", w.requests, w.events)
		}
		if fmt.Sprint(w.requests[0]) != fmt.Sprint(w.requests[1]) {
			t.Fatalf("a repeated request must be the same one: %v", w.requests)
		}
	})
	t.Run("the balance cannot be read", func(t *testing.T) {
		w := newResetWorld(t, 60, 5*day, banked("first", 4*time.Minute))
		w.read()
		w.lost = true
		w.onRedeem = func() { w.blind = true }
		if _, _, err := w.c.UseReset(t.Context(), "one.json", "first"); resetCode(err) != ResetUnconfirmed || len(w.events) != 0 {
			t.Fatalf("answer = %v, events %+v", err, w.events)
		}
		// The next balance settles it, and it is told once.
		w.blind, w.onRedeem = false, nil
		w.now = w.now.Add(time.Minute)
		if a := w.check(); len(w.requests) != 1 || a.LastReset == nil || a.LastReset.ID != "first" || len(w.events) != 1 || w.events[0].Kind != ResetWasUsed {
			t.Fatalf("asked %v, last %+v, events %+v", w.requests, a.LastReset, w.events)
		}
		// And the SDK stops skipping the account, as it would have at once.
		if w.cooldowns != 1 || !w.c.lookForRefills(w.now) {
			t.Fatalf("cooldowns cleared %d times", w.cooldowns)
		}
	})
	for name, used := range map[string]bool{"it expired unused": false, "it was used and then expired": true} {
		t.Run(name, func(t *testing.T) {
			w := newResetWorld(t, 60, 5*day, banked("first", 4*time.Minute))
			w.read()
			w.at(3 * time.Minute)
			w.onRedeem = func() { w.blind = true }
			if w.lost = used; !used {
				w.status = 502
			}
			w.c.useDueResets(t.Context())
			// Gone from the list either way, so the usage has to say.
			w.at(5 * time.Minute)
			w.blind, w.banked = false, nil
			w.read()
			want := map[bool]ResetEventKind{true: ResetWasUsed, false: ResetExpired}[used]
			if len(w.events) != 1 || w.events[0].Kind != want {
				t.Fatalf("events = %+v, want %s", w.events, want)
			}
		})
	}
	t.Run("the balance lags behind", func(t *testing.T) {
		w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
		w.status = 504
		w.check()
		// Asked again, OpenAI remembers the request.
		w.status, w.answer = 0, "already_redeemed"
		w.now = w.now.Add(time.Minute)
		if a := w.check(); len(w.requests) != 2 || a.LastReset == nil || len(w.events) != 1 || w.events[0].Kind != ResetWasUsed || w.cooldowns != 1 {
			t.Errorf("asked again: %v, last %+v, events %+v", w.requests, a.LastReset, w.events)
		}
	})
	cred, other := Credential{Name: "one.json"}, Credential{Name: "two.json"}
	one := resetRequestID(cred, banked("first", day))
	if one != resetRequestID(cred, banked("first", 2*day)) || one == resetRequestID(cred, banked("second", day)) || one == resetRequestID(other, banked("first", day)) || !regexpUUID.MatchString(one) {
		t.Errorf("request ID %s", one)
	}
}

// read reads the account without acting on it.
func (w *resetWorld) read() AccountStatus {
	w.t.Helper()
	if err := w.c.RunPass(w.t.Context(), true); err != nil {
		w.t.Fatal(err)
	}
	return w.account()
}

func TestResetByHand(t *testing.T) {
	use := func(w *resetWorld, id string) string {
		out := w.out
		w.out = false
		w.read()
		w.out = out
		_, _, err := w.c.UseReset(t.Context(), "one", id)
		if err == nil {
			return "used " + w.requests[len(w.requests)-1]["credit_id"]
		}
		return resetCode(err)
	}
	two := func() *resetWorld {
		w := newResetWorld(t, 30, 5*day, banked("later", 9*day), banked("sooner", 8*day), BankedReset{ID: "endless"})
		w.c.settings.UseBankedResets = false // By hand it works either way.
		return w
	}
	for id, want := range map[string]string{"": "used sooner", "later": "used later", "endless": "used endless", "nope": ResetNone} {
		if got := use(two(), id); got != want {
			t.Errorf("asked for %q: %s, want %s", id, got, want)
		}
	}
	for name, tc := range map[string]struct {
		want   string
		change func(*resetWorld)
	}{
		"nothing used":       {ResetNothingUsed, func(w *resetWorld) { w.used = 0 }},
		"unknown":            {ResetNone, func(w *resetWorld) { w.banked = nil }},
		"no reading":         {ResetUnread, func(w *resetWorld) { w.blind = true }},
		"kept":               {ResetTooEarly, func(w *resetWorld) { w.answer = "nothing_to_reset" }},
		"used elsewhere":     {ResetNone, func(w *resetWorld) { w.answer = "no_credit" }},
		"refused":            {ResetRefused, func(w *resetWorld) { w.status = 422 }},
		"rate limited":       {ResetWaiting, func(w *resetWorld) { w.status = 429 }},
		"signed out":         {ResetSignedOut, func(w *resetWorld) { w.status = 401 }},
		"signed out before":  {ResetSignedOut, func(w *resetWorld) { w.out = true }},
		"an answer to doubt": {ResetWaiting, func(w *resetWorld) { w.answer = "something_new" }},
	} {
		w := two()
		tc.change(w)
		if got := use(w, "sooner"); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
		if a := w.account(); a.LastReset != nil || len(w.events) != 0 || w.cooldowns != 0 {
			t.Errorf("%s was taken for a use: %+v, %+v", name, a.LastReset, w.events)
		}
	}
	// A second one right after the first would only repeat it, by either name.
	impatient := two()
	impatient.lag = true
	if got := use(impatient, ""); got != "used sooner" {
		t.Fatal(got)
	}
	for _, id := range []string{"", "later"} {
		if got := use(impatient, id); got != ResetSettling || len(impatient.requests) != 1 {
			t.Errorf("again at once: %s, asked %v", got, impatient.requests)
		}
	}
	impatient.now = impatient.now.Add(refillSoon)
	if got := use(impatient, ""); got != "used later" {
		t.Errorf("minutes later: %s", got)
	}
	if _, _, err := two().c.UseReset(t.Context(), "nobody", ""); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
	// Whoever asked may go away. A request on its way is seen through.
	w := two()
	w.read()
	ctx, cancel := context.WithCancel(t.Context())
	w.onRedeem = cancel
	if _, got, err := w.c.UseReset(ctx, "one", ""); err != nil || got.ID != "sooner" || w.account().LastReset == nil {
		t.Errorf("after the reader left: %+v, %v", got, err)
	}
}

// A check that began before a reset must not bring the old reading back after it.
func TestResetDuringACheck(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 9*day))
	w.c.settings.UseBankedResets = false
	w.read()
	reading, used := make(chan struct{}), make(chan struct{})
	w.onUsage = func() {
		w.onUsage = nil
		close(reading)
		<-used
	}
	done := make(chan error)
	go func() { done <- w.c.RunPass(t.Context(), true) }()
	<-reading
	if _, _, err := w.c.UseReset(t.Context(), "one", ""); err != nil {
		t.Fatal(err)
	}
	close(used)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if a := w.account(); a.LastReset == nil || a.ResetCredits != nil {
		t.Fatalf("the old check was published: %+v", a)
	}
	if a := w.read(); a.State != StateReady || a.Usage.UsedPercentOfWeek() != 0 || a.LastReset == nil {
		t.Fatalf("the next check = %+v", a)
	}
}

func TestResetAtTheEndGoesByTheLastReading(t *testing.T) {
	w := newResetWorld(t, 40, 5*day, banked("first", 20*time.Minute))
	w.check()
	// The address that says how much is used has had enough of Conduit for now.
	w.dark = true
	w.at(16 * time.Minute)
	if a := w.check(); len(w.requests) != 1 || a.LastReset == nil {
		t.Fatalf("lost for want of a reading: %v", w.requests)
	}
	// Too old to route by is too old for this as well.
	w = newResetWorld(t, 40, 5*day, banked("first", 2*time.Hour))
	w.check()
	w.dark = true
	w.at(2*time.Hour - 3*time.Minute)
	if w.check(); len(w.requests) != 0 {
		t.Fatalf("used on a reading from hours ago: %v", w.requests)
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
			w.check()
			if minute >= 20 {
				w.banked = nil
			}
		}
		if len(w.events) != 1 || w.events[0].Kind != ResetExpired || w.events[0].Doubt != tc.doubt || !w.events[0].Automatic || w.events[0].At != quotaNow.Add(20*time.Minute).Format(time.RFC3339) {
			t.Errorf("%s: events = %+v", name, w.events)
		}
		if asked := len(w.requests); (tc.status != 0) != (asked > 0) || asked > 6 {
			t.Errorf("%s: asked %d times", name, asked)
		}
	}
}

func TestLastResetSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	w := &resetWorld{t: t, now: quotaNow, used: 60, resets: quotaNow.Add(5 * day), banked: []BankedReset{banked("first", 3*time.Minute)}}
	w.start(dir)
	w.check()
	w.start(dir)
	if a := w.check(); a.LastReset == nil || a.LastReset.ID != "first" || !a.LastReset.Automatic || len(w.requests) != 1 {
		t.Fatalf("after a restart: %+v, asked %v", a.LastReset, w.requests)
	}
}

// The real loop, with a clock that runs a thousand times as fast. In the last minutes and after
// a use it looks at the one account often, and leaves the others at their pace.
func TestLoopUsesAResetInTimeAndLeavesOthersAlone(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 40*time.Minute))
	w.c.settings.IntervalSeconds = 15 * 60
	w.lag = true
	var mu sync.Mutex
	begun := time.Now()
	clock := func() time.Time { return quotaNow.Add(time.Since(begun) * 1000) }
	w.c.nowFn = clock
	w.c.wallCheck = time.Millisecond // It goes by this clock, not by timers.
	w.serial = &mu
	used := make(chan ResetEvent, 9)
	w.c.OnResetEvent(func(e ResetEvent) { used <- e })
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
	at, err := time.Parse(time.RFC3339, event.Use.At)
	if err != nil || event.Kind != ResetWasUsed || at.Before(quotaNow.Add(35*time.Minute)) || !at.Before(quotaNow.Add(40*time.Minute)) {
		t.Errorf("used at %s: %+v", at.Sub(quotaNow), event)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(w.requests) != 1 {
		t.Errorf("asked %v", w.requests)
	}
	// One reading at the start and one each quarter of an hour.
	if checks := int(clock().Sub(quotaNow)/(15*time.Minute)) + 1; w.others > checks || w.usageRead < w.others+2 {
		t.Errorf("read the other account %d times in %d checks, and this one %d times", w.others, checks, w.usageRead)
	}
}

func TestPauseEndsByRequestTimeOrClock(t *testing.T) {
	w := newResetWorld(t, 60, 5*day)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := w.c.pause(ctx, time.Hour); got != wakeToStop {
		t.Errorf("shutting down: %v", got)
	}
	w.c.TriggerSync()
	if got := w.c.pause(t.Context(), time.Hour); got != wakeForCheck {
		t.Errorf("asked for: %v", got)
	}
	w.c.lookAgain()
	if got := w.c.pause(t.Context(), time.Hour); got != wakeForReset {
		t.Errorf("after a reset: %v", got)
	}
	if got := w.c.pause(t.Context(), 20*time.Millisecond); got != wakeInTime {
		t.Errorf("after the wait: %v", got)
	}
	// A laptop slept through an hour. Its timers stood still, and the clock on the wall did not.
	w.c.wallCheck = 5 * time.Millisecond
	asleep := time.Now().Add(20 * time.Millisecond)
	w.c.nowFn = func() time.Time {
		if time.Now().After(asleep) {
			return quotaNow.Add(2 * time.Hour)
		}
		return quotaNow
	}
	if got := w.c.pause(t.Context(), time.Hour); got != wakeInTime {
		t.Errorf("after waking up: %v", got)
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
	if err != nil || !slices.Equal(list, want) {
		t.Fatalf("resets = %+v, %v", list, err)
	}
	if _, err := parseCodexResets([]byte(`{"credits":null}`), quotaNow); err == nil {
		t.Error("no list is not an empty list")
	}
}
