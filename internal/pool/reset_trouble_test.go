package pool

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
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
	t.Run("the same with two, and the account runs out", func(t *testing.T) {
		w := newResetWorld(t, 80, 5*day, banked("first", 2*day), banked("second", 3*day))
		w.check()
		all := w.banked
		w.later(3 * time.Minute)
		w.banked = nil
		w.check()
		w.later(3 * time.Minute)
		w.banked, w.used = all, 100 // They are still there after all, so nothing has to wait.
		w.check()
		w.asked("within the hour", "first")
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
		state := filepath.Join(w.c.stateDir, "state")
		if err := os.Chmod(state, 0o500); err != nil { // Stands for a full disk.
			t.Fatal(err)
		}
		w.c.useDueResets(t.Context())
		w.asked(name, tc.want...)
		if !strings.Contains(w.log.String(), "could not be written down") {
			t.Errorf("%s: nobody is told: %s", name, w.log.String())
		}
		if err := os.Chmod(state, 0o700); err != nil {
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
