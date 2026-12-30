package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// What an independent review found by playing out sequences of events. Each of these cost a
// reset once, or kept the gateway busy for nothing.

// count goes through the minutes before the end of a reset, as the loops do.
func (w *resetWorld) count(ends, from time.Duration, each func(left time.Duration)) {
	for left := from; left > 0; left -= time.Minute {
		w.at(ends - left)
		each(left)
	}
}

func TestLongLeadKeepsWhatWaitingIsWorth(t *testing.T) {
	// Used up for days. The week begins again by itself in an hour, and the reset has two days.
	w := newResetWorld(t, 100, 4*day, banked("first", 4*day+46*time.Hour))
	w.c.settings.UseBankedResets = false
	w.check()
	w.at(4*day - time.Hour)
	w.check()
	settings := w.c.Snapshot().Settings
	settings.UseBankedResets, settings.BankedResetLeadMinutes = true, MaxResetLeadMinutes
	if _, err := w.c.UpdateSettings(settings, ""); err != nil {
		t.Fatal(err)
	}
	w.check()
	w.asked("an hour before the refill that comes anyway")
}

// OpenAI is in trouble in the last minutes. The first request gets no answer, and from then on
// nothing can be read. Only the same request can go out again, so it does.
func TestUnansweredRequestIsRepeated(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 5*time.Minute))
	w.read()
	w.at(time.Second)
	w.dark, w.status = 503, 502
	w.c.useDueResets(t.Context())
	w.status = 0
	w.at(time.Minute + 2*time.Second)
	w.tend()
	w.asked("again", "first", "first")
}

// Requests for different accounts go out side by side, and the loop reads nobody else.
func TestSlowAnswersCostNobodyElse(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.files, w.apart = []string{"a.json", "b.json", "one.json"}, true
	w.read()
	stuck, done := make(chan struct{}), make(chan struct{})
	w.onRedeem = func() { <-stuck } // OpenAI does not answer the first request.
	go func() { w.c.useDueResets(t.Context()); close(done) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		w.mu.Lock()
		out := len(w.requests)
		w.mu.Unlock()
		if out == 3 {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("while one request waits for its answer, %d of 3 are out", out)
		}
	}
	// The one that waits can be archived meanwhile, and what became of its reset is still told.
	if _, err := w.c.SetArchived(t.Context(), "b.json", true); err != nil {
		t.Error(err)
	}
	close(stuck)
	<-done
	w.told("all three", ResetWasUsed, ResetWasUsed, ResetWasUsed)

	w = newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.otherDark = 503 // It has no reading at all, and each try takes its time.
	w.read()
	others := w.others
	w.at(3 * time.Minute)
	if a := w.tend(); week(a) != 0 || w.others != others {
		t.Errorf("after the use: %v%% used, and the other account was read %d times", week(a), w.others-others)
	}
}

func TestUnansweredRequestIsNotForgotten(t *testing.T) {
	t.Run("the reset ends before anything shows", func(t *testing.T) {
		w := newResetWorld(t, 100, 6*day, banked("first", 4*time.Minute), banked("second", 40*time.Hour))
		w.read()
		w.at(3 * time.Minute)
		w.lost, w.lag = true, true
		w.onRedeem = func() { w.blind = true } // No reply, and no list either.
		w.c.useDueResets(t.Context())
		w.at(4*time.Minute + 30*time.Second) // Over. OpenAI is back, and its usage lags.
		w.lost, w.blind = false, false
		for range 6 {
			w.check()
			w.later(2 * time.Minute)
		}
		w.asked("for one need", "first")
		w.lag, w.used = false, 0
		w.check()
		w.asked("once it shows", "first")
	})
	t.Run("it is asked again and refused", func(t *testing.T) {
		w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
		w.read()
		w.at(time.Second)
		w.lost, w.lag, w.blind = true, true, true
		w.onRedeem = func() { w.shown = []string{"first"} } // It is used, and nothing shows that yet.
		w.c.useDueResets(t.Context())
		w.at(time.Minute + 2*time.Second)
		w.lost, w.status = false, 429
		w.c.useDueResets(t.Context())
		w.asked("twice", "first", "first")
		w.at(2 * time.Minute)
		w.status, w.blind, w.lag, w.shown, w.used, w.resets = 0, false, false, nil, 0, w.clock().Add(7*day)
		w.check()
		w.told("Conduit used it", ResetWasUsed)
	})
	t.Run("a later one by hand never arrived", func(t *testing.T) {
		ends := 2 * time.Hour
		w := newResetWorld(t, 80, 5*day, banked("first", ends), banked("later", 9*day))
		w.check()
		w.at(ends - 40*time.Minute)
		w.status = 502
		if _, _, err := w.c.UseReset(t.Context(), "one", "later"); resetCode(err) != ResetUnconfirmed {
			t.Fatal(err)
		}
		w.status = 0
		w.count(ends, 39*time.Minute, func(time.Duration) { w.check() })
		w.asked("by hand, and then in the last minutes", "later", "first")
	})
}

// The owner uses one in OpenAI's own app while Conduit is not looking, and the figure lags.
func TestUseElsewhereWhileNobodyLooks(t *testing.T) {
	two := func(t *testing.T) *resetWorld {
		w := newResetWorld(t, 80, 6*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour))
		w.start(t.TempDir())
		return w
	}
	t.Run("during a restart", func(t *testing.T) {
		w := two(t)
		w.check()
		w.used, w.lag = 100, true
		w.elsewhere("first")
		w.later(time.Minute)
		w.start(w.c.stateDir)
		w.check()
		w.asked("on top of the owner's own")
	})
	t.Run("while signed out", func(t *testing.T) {
		w := two(t)
		w.check()
		w.later(3 * time.Minute)
		w.dark = 401
		w.read()
		w.used, w.lag = 100, true
		w.elsewhere("first")
		w.dark = 0
		w.later(20 * time.Minute)
		w.c.InvalidateCredential("one.json") // What a new sign-in does.
		w.check()
		w.asked("on top of the owner's own")
	})
}

// The owner uses another one in the very second in which Conduit reads the account.
func TestUseElsewhereInTheSameSecond(t *testing.T) {
	for name, known := range map[string]bool{"both are known": true, "neither was ever listed": false} {
		w := newResetWorld(t, 100, 6*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour))
		w.lag, w.empty = true, !known
		during := func() { w.elsewhere("second") }
		if known {
			w.read()
			w.onUsage = during
		} else {
			w.read()
			w.later(3 * time.Minute)
			w.empty, w.onUsage = false, during
			w.read()
		}
		w.c.useDueResets(t.Context())
		if w.asked(name); len(w.banked) != 1 {
			t.Fatalf("%s: nothing happened in between", name)
		}
		for range 10 {
			w.later(3 * time.Minute)
			w.check()
		}
		w.asked(name + ", half an hour later")
	}
	// Whatever OpenAI counts, it costs nobody a reset that is about to end.
	w := newResetWorld(t, 80, 5*day, banked("first", 20*time.Minute))
	w.miscounted = 1
	for range 18 {
		w.check()
		w.later(time.Minute)
	}
	w.asked("with one more counted than listed", "first")
}

// A mistake about the balance holds back nothing in the last minutes.
func TestMistakenUseElsewhere(t *testing.T) {
	ends := 2 * time.Hour
	t.Run("the count is zero for a moment", func(t *testing.T) {
		w := newResetWorld(t, 80, 5*day, banked("first", ends))
		w.check()
		w.at(ends - 50*time.Minute)
		all := w.banked
		w.banked = nil
		w.check()
		w.banked = all
		w.count(ends, 47*time.Minute, func(time.Duration) { w.check() })
		w.asked("in the last minutes", "first")
	})
	t.Run("it is noticed late", func(t *testing.T) {
		w := newResetWorld(t, 60, 5*day, banked("first", ends), banked("second", ends))
		w.check()
		w.at(ends - 70*time.Minute)
		w.elsewhere("first")
		w.onUsage = func() { w.shown = []string{"first"} } // The list lags behind the count for a moment.
		w.check()
		w.shown = nil
		w.count(ends, 69*time.Minute, func(left time.Duration) {
			w.used = float64(1 + int(70-left.Minutes())/10)
			if int(left.Minutes())%3 == 0 {
				_ = w.c.RunPass(t.Context(), false)
			}
			w.tend()
		})
		w.asked("in the last minutes, with 7% used", "second")
	})
}

// Nothing goes out without a record of it, except where the reset would be lost.
func TestUseThatCannotBeWrittenDown(t *testing.T) {
	for name, tc := range map[string]struct {
		used float64
		ends time.Duration
		want []string
	}{
		"with time left":      {100, 30 * time.Hour, nil},
		"in the last minutes": {80, 4 * time.Minute, []string{"first"}},
	} {
		w := newResetWorld(t, tc.used, 6*day, banked("first", tc.ends))
		w.start(t.TempDir())
		w.read()
		// Stands for a full disk. Something in the way of the file does that on every system.
		file := filepath.Join(w.c.stateDir, "state", "pool-runtime.json")
		if err := errors.Join(os.Remove(file), os.MkdirAll(filepath.Join(file, "x"), 0o700)); err != nil {
			t.Fatal(err)
		}
		w.c.useDueResets(t.Context())
		w.asked(name, tc.want...)
		if !strings.Contains(w.log.String(), "could not be written down") {
			t.Errorf("%s: nobody is told: %s", name, w.log.String())
		}
		if err := os.RemoveAll(file); err != nil {
			t.Fatal(err)
		}
		w.later(resetRetry)
		w.c.useDueResets(t.Context())
		w.asked(name+", then with room again", "first")
	}
}

// loops runs the real ones for a while, on a clock that keeps up with the real one.
func (w *resetWorld) loops(d time.Duration, during func()) {
	w.t.Helper()
	begun, offset := time.Now(), atomic.Int64{}
	base := w.clock()
	w.c.nowFn = func() time.Time { return base.Add(time.Since(begun) + time.Duration(offset.Load())) }
	ctx, cancel := context.WithCancel(w.t.Context())
	done := make(chan struct{})
	go func() { w.c.Run(ctx); close(done) }()
	time.Sleep(d)
	if during != nil {
		during()
		time.Sleep(d)
	}
	cancel()
	<-done
}

// Archiving an account after a reset was used on it, or a clock that is set back, must not
// keep the loops running in circles.
func TestLoopsComeToRest(t *testing.T) {
	used := func(t *testing.T) *resetWorld {
		w := newResetWorld(t, 80, 5*day, banked("first", 9*day))
		w.c.settings.UseBankedResets = false
		w.read()
		w.later(time.Second)
		if _, _, err := w.c.UseReset(t.Context(), "one", "first"); err != nil {
			t.Fatal(err)
		}
		w.later(time.Second)
		w.tend()
		return w
	}
	seen := func(w *resetWorld) int {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.lists + w.reads
	}
	t.Run("archived", func(t *testing.T) {
		w := used(t)
		var before int
		w.loops(300*time.Millisecond, func() {
			if _, err := w.c.SetArchived(t.Context(), "one", true); err != nil {
				t.Error(err)
			}
			before = seen(w)
		})
		if n := seen(w) - before; n > 6 {
			t.Errorf("%d requests in a moment", n)
		}
	})
	t.Run("the clock is set back", func(t *testing.T) {
		w := used(t)
		w.later(-10 * time.Minute)
		before := seen(w)
		w.loops(400*time.Millisecond, nil)
		if n := seen(w) - before; n > 8 {
			t.Errorf("%d requests in a moment", n)
		}
	})
}

// OpenAI counts a reset and names none. That is not the same as none, and the next check asks.
func TestCountWithoutNames(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 2*day))
	w.empty = true
	if a := w.check(); a.ResetCredits == nil || a.ResetCredits.Error == "" {
		t.Fatalf("an empty list: %+v", a.ResetCredits)
	}
	w.empty = false
	w.later(3 * time.Minute)
	if a := w.check(); a.ResetCredits == nil || a.ResetCredits.Error != "" || a.ResetCredits.NextCreditID != "first" || a.ResetPlan == nil {
		t.Errorf("the next check: %+v", a.ResetCredits)
	}
	// One that this plan cannot use is counted and named, so nothing is missing.
	client := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: quotaTransport(func(*http.Request) string {
		return `{"status_code":200,"body":"{\"credits\":[{\"id\":\"other\",\"status\":\"available\",\"reset_type\":\"codex_rate_limits\",\"expires_at\":null,\"is_supported_by_plan\":false}]}"}`
	})})
	info, err := client.balance(t.Context(), Credential{Name: "one.json", Provider: ProviderCodex, AuthIndex: "one"}, quotaNow, &Usage{Provider: ProviderCodex, BankedResets: 1})
	if err != nil || info.Error != "" || info.AvailableCount != 0 || !info.whole {
		t.Errorf("one for another plan: %+v, %v", info, err)
	}
}

// Whoever is refilled in the same second is known before, also where the page is not sure.
func TestRefilledAtOnceIsKnownBefore(t *testing.T) {
	for name, tc := range map[string]struct {
		used float64
		have []BankedReset
		then func(*resetWorld)
	}{
		"nothing is due": {80, []BankedReset{banked("r1", 2*day)}, func(*resetWorld) {}},
		"used up":        {100, []BankedReset{banked("r1", 2*day)}, func(*resetWorld) {}},
		"used up, and paused": {100, []BankedReset{banked("r1", 2*day)}, func(w *resetWorld) {
			if err := w.c.SetOverrides([]Override{{Kind: OverridePause, Account: "one.json", Provider: ProviderCodex}}); err != nil {
				t.Fatal(err)
			}
		}},
		"the last check failed":       {80, []BankedReset{banked("r1", 4*time.Minute)}, func(w *resetWorld) { w.at(time.Minute); w.dark = 503; w.read() }},
		"the first of two just ended": {100, []BankedReset{banked("r1", 5*time.Minute), banked("r2", 2*day)}, func(w *resetWorld) { w.at(6 * time.Minute) }},
		"one was used a minute ago": {100, []BankedReset{banked("r1", 2*day), banked("r2", 3*day)}, func(w *resetWorld) {
			w.lag = true
			w.later(time.Minute)
			_, _, _ = w.c.UseReset(t.Context(), "one", "r1")
			w.later(time.Minute)
			w.read()
			w.requests = nil
		}},
	} {
		w := newResetWorld(t, tc.used, 4*day, tc.have...)
		w.c.settings.UseBankedResets = false
		w.check()
		tc.then(w)
		on := w.c.Snapshot().Settings
		on.UseBankedResets = true
		names := w.c.RefilledAtOnce(on)
		if err := w.c.SetBankedResets(true, 5); err != nil {
			t.Fatal(err)
		}
		if again := w.c.RefilledAtOnce(on); len(again) != 0 {
			t.Errorf("%s: %v is no news once it is on", name, again)
		}
		w.c.useDueResets(t.Context())
		if (len(names) > 0) != (len(w.requests) > 0) {
			t.Errorf("%s: named %v, and used %v right after the switch", name, names, w.requests)
		}
	}
}

func TestPreviewKnowsWhoIsPaused(t *testing.T) {
	c := NewController(nil, DefaultPolicySettings(), t.TempDir(), false, nil, func() time.Time { return quotaNow })
	read := quotaNow.Format(time.RFC3339)
	account := func(name string, resetsIn time.Duration, info *ResetCreditsInfo) AccountStatus {
		return AccountStatus{ID: name, Name: name, Provider: ProviderCodex, Models: []string{"m"}, Usage: planUsage(60, resetsIn), UsageAt: &read, ResetCredits: info}
	}
	c.mu.Lock()
	c.snapshot.Accounts = []AccountStatus{account("front.json", 3*day, nil), account("paused.json", 5*day, bankedInfo(day))}
	c.overrides = []Override{{Kind: OverridePause, Account: "paused.json", Provider: ProviderCodex}}
	c.recomputeLocked(quotaNow)
	c.mu.Unlock()
	on := c.Snapshot().Settings
	on.UseBankedResets = true
	changes := c.PreviewPolicy(on).Changes
	for _, change := range changes {
		if (change.Before.Manual == nil) != (change.After.Manual == nil) {
			t.Errorf("%s is said to be paused by this", change.Account)
		}
	}
	if len(changes) == 0 {
		t.Error("nothing changed, so this proves nothing")
	}
}

func TestPlanSaysThatItWaits(t *testing.T) {
	w := newResetWorld(t, 100, 4*day, banked("first", 2*day), banked("second", 3*day))
	w.lag = true
	w.check()
	for range 3 {
		w.later(3 * time.Minute)
		if a := w.check(); a.ResetPlan == nil || a.ResetPlan.ID != "second" || a.ResetPlan.Doubt != DoubtSettling || a.ResetPlan.Due(w.clock()) {
			t.Fatalf("plan %+v", a.ResetPlan)
		}
	}
	w.asked("meanwhile", "first")
	// Gone within the hour, it says what kept it.
	w = newResetWorld(t, 80, 5*day, banked("first", 5*time.Minute), banked("second", 6*time.Minute))
	w.lag = true
	for range 10 {
		w.check()
		w.later(time.Minute)
	}
	w.asked("two that end together", "first")
	if w.told("both", ResetWasUsed, ResetExpired); w.events[1].Doubt != DoubtSettling {
		t.Errorf("it expired: %+v", w.events[1])
	}
}

func TestResetLogsNameNobodyAndDoNotRepeat(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.files = []string{"codex-1a2b3c4d-sam.private@example.test-pro.json"}
	if err := w.c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	w.onUsage = func() { _, _ = w.c.SetArchived(t.Context(), w.files[0], true) } // During the reading.
	w.c.useDueResets(t.Context())
	if w.asked("an archived account"); strings.Contains(w.log.String(), "sam.private") || !strings.Contains(w.log.String(), "the account changed") {
		t.Error(w.log.String())
	}
	// An engine that cannot end holds is told of once.
	w = newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute))
	w.held = true
	for range 9 {
		w.check()
		w.later(3 * time.Minute)
	}
	if n := strings.Count(w.log.String(), "could not be ended yet"); n != 1 {
		t.Errorf("warned %d times", n)
	}
}

// A second review looked at the answer to the first one. These are its cases.

func TestListLeavesOneOutForAMoment(t *testing.T) {
	w := newResetWorld(t, 100, 5*day, banked("first", 2*day))
	w.start(t.TempDir())
	w.read()
	all := w.banked
	w.status = 504                         // No clear answer, and it is not used.
	w.onRedeem = func() { w.banked = nil } // Neither counted nor listed for a moment.
	w.tend()
	w.told("nothing is certain")
	w.status, w.banked = 0, all
	for range 25 {
		w.later(3 * time.Minute)
		w.check()
	}
	w.asked("once it is there again", "first", "first")
	w.told("once it is there again", ResetWasUsed)

	// Taken for used, because it stayed away for a while, it still comes back.
	w = newResetWorld(t, 100, 5*day, banked("first", 2*day))
	w.start(t.TempDir())
	w.read()
	all = w.banked
	w.status = 504
	w.onRedeem = func() { w.banked = nil }
	w.tend()
	w.status = 0
	for range 4 {
		w.later(3 * time.Minute)
		w.check()
	}
	w.told("gone for twelve minutes", ResetWasUsed)
	w.banked = all
	for range 25 {
		w.later(3 * time.Minute)
		w.check()
	}
	w.asked("there again after an hour", "first", "first")

	// While OpenAI is working on it, it is neither there nor gone.
	b := &resetBank{Known: []BankedReset{banked("first", day)}, Notes: []resetNote{{ResetUse: ResetUse{ID: "first", Window: "weekly", Refilled: 100}, Since: quotaNow.Add(-10 * time.Minute), Open: true}}}
	w.c.takeBalanceLocked("one.json", b, planUsage(100, 4*day), &ResetCreditsInfo{whole: true, going: []string{"first"}}, quotaNow)
	if !b.open("first") || len(b.Known) != 1 {
		t.Errorf("while it is on its way: %+v", b)
	}
}

// Many resets end together, and nothing can be read any more. Requests are answered again
// shortly before the end, so the loop must not be waiting for its own readings then.
func TestLoopWaitsForNothing(t *testing.T) {
	const n, speed, ends = 16, 400, 20 * time.Minute
	w := newResetWorld(t, 80, 5*day, banked("first", ends))
	w.files, w.apart = nil, true
	for i := range n {
		w.files = append(w.files, fmt.Sprintf("a%02d.json", i))
	}
	w.c.settings.IntervalSeconds = 13 * 60
	begun := time.Now()
	w.c.nowFn = func() time.Time { return quotaNow.Add(time.Since(begun) * speed) }
	w.c.wallCheck = time.Millisecond
	at := func(left time.Duration, do func()) {
		time.AfterFunc((ends-left)/speed, func() { w.mu.Lock(); do(); w.mu.Unlock() })
	}
	var hang func()
	hang = func() { // A reading gets no answer in 20 seconds.
		time.Sleep(20 * time.Second / speed)
		w.mu.Lock()
		w.onUsage = hang
		w.mu.Unlock()
	}
	at(6*time.Minute, func() { w.dark, w.status, w.onUsage = 503, 504, hang })
	at(150*time.Second, func() { w.status = 0 })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.c.Run(ctx); close(done) }()
	time.Sleep((ends + 2*time.Minute) / speed)
	cancel()
	<-done
	used := 0
	for _, e := range w.events {
		if e.Kind == ResetWasUsed {
			used++
		}
	}
	if used < n {
		t.Errorf("%d of %d used, with %d requests", used, n, len(w.requests))
	}
}

// patched is an external pool that is told each account's place and models.
type patched struct {
	*resetWorld
	sent []string
}

func (p *patched) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/v8/management/credentials/fields" {
		return p.resetWorld.RoundTrip(r)
	}
	raw, _ := io.ReadAll(r.Body)
	p.sent = append(p.sent, string(raw))
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
}

func TestFocusedPassLeavesTheOthersAsTheyAre(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 50*time.Minute))
	p, s := &patched{resetWorld: w}, automatic(5)
	s.IntervalSeconds = 3600 // From config.yaml. Readings are old long before the next check.
	w.c = NewController(NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: p}), s, "", false, nil, w.clock)
	w.read()
	p.sent = nil
	w.at(45 * time.Minute)
	w.tend()
	if w.asked("at its time", "first"); len(p.sent) > 0 {
		t.Errorf("a healthy Claude account: %v", p.sent)
	}

	// One with an open request keeps its balance and its plan as well.
	w = newResetWorld(t, 100, 5*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour))
	w.files, w.apart = []string{"b.json", "one.json"}, true
	w.c.settings.UseBankedResets = false
	w.read()
	w.c.settings.UseBankedResets = true
	focused := func() AccountStatus {
		w.later(time.Second)
		w.c.wantsReading(w.clock())
		if err := w.c.collect(t.Context(), checkResets); err != nil {
			t.Fatal(err)
		}
		return w.account()
	}
	w.later(time.Second)
	w.status = 502
	_, _, _ = w.c.UseReset(t.Context(), "one.json", "first") // Unconfirmed.
	w.status = 0
	focused()
	_, _, _ = w.c.UseReset(t.Context(), "b.json", "first")
	if a := focused(); a.ResetCredits == nil || a.ResetPlan == nil {
		t.Errorf("after a pass about another one: %d banked, balance %v, plan %v", a.Usage.BankedResets, a.ResetCredits, a.ResetPlan)
	}
}

// A check can take minutes. What it finds out about resets happened when it heard of it.
func TestLongCheck(t *testing.T) {
	ends := 20 * time.Minute
	slow := func(used float64, resets time.Duration, all ...BankedReset) *resetWorld {
		w := newResetWorld(t, used, resets, all...)
		w.files, w.apart = []string{"a.json", "one.json"}, true
		return w
	}
	during := func(w *resetWorld, left ...BankedReset) { // The end comes while a.json is read.
		w.at(ends - 5*time.Second)
		w.onUsage = func() { w.later(10 * time.Second); w.banked = left }
		w.read()
	}
	mine := func(w *resetWorld) (kinds []ResetEventKind) {
		for _, e := range w.events {
			if e.Account == "one.json" {
				kinds = append(kinds, e.Kind)
			}
		}
		return kinds
	}
	t.Run("one expires meanwhile", func(t *testing.T) {
		second := banked("second", 30*time.Hour)
		w := slow(30, day, banked("first", ends), second)
		w.check()
		during(w, second)
		if !slices.Equal(mine(w), []ResetEventKind{ResetExpired}) || len(w.bank().Notes) != 0 {
			t.Errorf("told %v, noted %+v", mine(w), w.bank().Notes)
		}
		w.used = 100
		w.later(3 * time.Minute)
		if a := w.check(); a.LastReset == nil {
			t.Errorf("used up, and the next one waits: %+v", a.ResetPlan)
		}
	})
	t.Run("one expires after every request was turned away", func(t *testing.T) {
		w := slow(80, 5*day, banked("first", ends))
		w.check()
		w.status = 502
		w.count(ends, 5*time.Minute, func(time.Duration) { w.tend() })
		during(w)
		if a := w.account(); a.LastReset != nil {
			t.Errorf("told %v at %v%% used", mine(w), week(a))
		}
	})
	t.Run("a person asks for one meanwhile", func(t *testing.T) {
		w := slow(100, 6*day, banked("first", 30*time.Hour), banked("later", 40*time.Hour))
		w.c.settings.UseBankedResets = false
		w.read()
		w.at(3 * time.Minute)
		w.onUsage = func() { // Reading a.json takes seven minutes.
			w.later(7 * time.Minute)
			w.lost = true
			_, _, _ = w.c.UseReset(t.Context(), "one.json", "later") // No answer: unconfirmed.
			w.lost = false
		}
		w.read()
		w.later(10 * time.Second)
		if _, _, err := w.c.UseReset(t.Context(), "one.json", "first"); err == nil {
			t.Errorf("asked for %v within ten seconds", w.requests)
		}
	})
}

// The owner uses one elsewhere. Whatever is noted after that, the others wait for the hour.
func TestHourAfterAUseIsKept(t *testing.T) {
	noticed := func(t *testing.T) (*resetWorld, []BankedReset) {
		w := newResetWorld(t, 80, 6*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour), banked("third", 41*time.Hour))
		w.check()
		all := w.banked
		w.lag, w.used = true, 100 // The week runs out, and from here on the figure is behind.
		w.elsewhere("second")
		w.later(time.Minute)
		w.check()
		w.asked("when the owner's own is noticed")
		return w, all
	}
	t.Run("the next list is behind", func(t *testing.T) {
		w, all := noticed(t)
		w.banked = all
		w.later(time.Minute)
		w.check()
		w.asked("two minutes after the owner's own")
	})
	t.Run("the count is zero for a moment", func(t *testing.T) {
		w, _ := noticed(t)
		left := w.banked
		w.banked = nil
		w.later(time.Minute)
		w.check()
		w.banked = left
		w.later(time.Minute)
		w.check()
		w.asked("three minutes after the owner's own")
		w.later(time.Hour)
		w.check()
		w.asked("after the hour", "first")
	})
	t.Run("after a mistake about the same one", func(t *testing.T) {
		w := newResetWorld(t, 60, 6*day, banked("first", 30*time.Hour), banked("second", 40*time.Hour))
		w.check()
		all := w.banked
		w.later(3 * time.Minute)
		w.banked = nil
		w.check() // Both are taken for used.
		w.banked = all
		for range 18 {
			w.later(3 * time.Minute)
			w.check()
		}
		w.lag, w.used = true, 100
		w.elsewhere("second")
		w.later(8 * time.Minute) // More than an hour after the mistake.
		w.check()
		w.asked("right after the owner's own")
		w.later(30 * time.Minute)
		w.check()
		w.asked("half an hour after the owner's own")
	})
	t.Run("another one by hand never arrives", func(t *testing.T) {
		w, _ := noticed(t)
		w.later(5 * time.Minute)
		w.status = 502
		_, _, _ = w.c.UseReset(t.Context(), "one", "third")
		w.status = 0
		w.later(5 * time.Minute)
		w.check()
		w.asked("twelve minutes after the owner's own", "third")
	})
}

// Two requests can be open at once, and what became of each is told.
func TestTwoOpenRequests(t *testing.T) {
	ends := 10 * time.Minute
	w := newResetWorld(t, 80, 5*day, banked("first", ends), banked("later", 9*day))
	w.read()
	w.at(5*time.Minute + time.Second)
	w.lost, w.lag = true, true
	w.onRedeem = func() { w.blind = true } // No list from here on.
	w.c.useDueResets(t.Context())          // It is used, and the answer gets lost.
	w.at(ends + 30*time.Second)
	w.lost, w.status = false, 429
	_, _, _ = w.c.UseReset(t.Context(), "one", "later") // A person tries the other one: wait.
	w.status, w.lag, w.blind, w.used, w.resets = 0, false, false, 3, quotaNow.Add(5*time.Minute+7*day)
	w.later(3 * time.Minute)
	w.check()
	w.told("Conduit used the first one", ResetWasUsed)
}

// The request got lost, and then nobody could look for two hours.
func TestOpenRequestOutlivesTheHour(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 9*day), banked("later", 10*day))
	w.read()
	w.later(time.Second)
	w.lost, w.lag, w.blind = true, true, true
	if _, _, err := w.c.UseReset(t.Context(), "one", "first"); resetCode(err) != ResetUnconfirmed {
		t.Fatal(err)
	}
	w.lost, w.lag, w.used, w.resets = false, false, 7, w.clock().Add(7*day)
	for range 3 {
		w.later(time.Hour)
		w.read()
	}
	w.told("without a list")
	w.blind = false
	w.later(11 * time.Minute)
	w.read()
	w.told("by the first list", ResetWasUsed)
}

// Every request was turned away, and the reset expired. That the account is refilled by another
// one after that proves nothing about the first.
func TestRefillByAnotherOneProvesNothing(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 4*time.Minute), banked("second", 9*day))
	w.read()
	w.status = 502
	for range 3 {
		w.later(time.Minute)
		w.tend()
	}
	w.status = 0
	w.later(2 * time.Minute)
	w.read()
	w.elsewhere("second")
	w.used, w.resets, w.blind = 0, w.clock().Add(7*day), true // The usage is there before the list is.
	w.later(3 * time.Minute)
	w.read()
	w.told("without a list")
	w.blind = false
	for range 25 {
		w.later(3 * time.Minute)
		w.check()
	}
	w.told("an hour later", ResetExpired)
}

// Two requests got no answer, one after the other. The first may go out again only once the
// second had its time.
func TestRepeatedRequestWaitsForAnother(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 9*day), banked("later", 10*day))
	w.c.settings.UseBankedResets = false
	w.read()
	w.status = 502
	use := func(id string) string {
		w.later(time.Second)
		_, _, err := w.c.UseReset(t.Context(), "one", id)
		return resetCode(err)
	}
	w.blind = true
	if first, again := use("first"), use("first"); first != ResetUnconfirmed || again != ResetUnconfirmed {
		t.Fatal(first, again)
	}
	w.later(unseenSoon)
	if got := use("later"); got != ResetUnconfirmed {
		t.Fatal(got)
	}
	w.later(30 * time.Second)
	if got := use("first"); got != ResetSettling {
		t.Errorf("right after the other one: %s", got)
	}
	w.later(unseenSoon)
	if got := use("first"); got != ResetUnconfirmed {
		t.Errorf("minutes after the other one: %s", got)
	}
}

// One account, signed in twice, and one of the two is signed out. The other one is asked.
func TestTheSignInThatWorksIsAsked(t *testing.T) {
	w := newResetWorld(t, 80, 5*day, banked("first", 20*time.Minute))
	w.files = []string{"a.json", "one.json"}
	w.check()
	w.c.runtime["a.json"].LoginRejected = true
	w.at(16 * time.Minute)
	if due := w.c.dueResets(w.clock()); !slices.Equal(due, []string{"one.json"}) {
		t.Errorf("asks %v", due)
	}
}
