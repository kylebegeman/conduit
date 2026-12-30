package pool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// readings runs the real collector against a fake provider. Timers and the clock belong to
// the test bubble. asleep is wall time that passed while the timers stood still.
type readings struct {
	*Controller
	t       *testing.T
	dir     string
	mu      sync.Mutex
	asleep  time.Duration
	at      []time.Time // of every usage read
	respond func(account string) string
	broken  bool // the engine cannot list its accounts
	lists   int
}

const readingModel = "gpt-test"

func newReadings(t *testing.T, accounts ...string) *readings {
	t.Helper()
	r := &readings{t: t, dir: t.TempDir()}
	files := make([]string, 0, len(accounts))
	for _, name := range accounts {
		provider := ProviderCodex
		if strings.HasPrefix(name, "claude") {
			provider = ProviderClaude
		}
		files = append(files, fmt.Sprintf(`{"name":%q,"provider":%q,"auth_index":%q}`, name, provider, name))
	}
	transport := quotaTransport(func(req *http.Request) string {
		switch req.URL.Path {
		case "/v8/management/credentials":
			r.mu.Lock()
			defer r.mu.Unlock()
			r.lists++
			if r.broken {
				return `{}`
			}
			return `{"files":[` + strings.Join(files, ",") + `]}`
		case "/v8/management/credentials/models":
			if strings.HasPrefix(req.URL.Query().Get("name"), "claude") {
				return `{"models":[{"id":"claude-opus-5-5"},{"id":"claude-haiku-5-5"}]}`
			}
			return `{"models":[{"id":"` + readingModel + `"},{"id":"gpt-6-luna"}]}`
		case "/v8/management/requests/api-call":
			var call quotaRequest
			if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
				t.Error(err)
			}
			r.mu.Lock()
			r.at = append(r.at, r.nowLocked())
			respond := r.respond
			r.mu.Unlock()
			return respond(call.AuthIndex)
		}
		t.Errorf("unexpected request %s", req.URL.Path)
		return ""
	})
	mgmt := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: transport})
	r.Controller = NewController(mgmt, DefaultPolicySettings(), r.dir, false, nil, r.now)
	r.EnableEmbeddedDispatch()
	return r
}

func (r *readings) nowLocked() time.Time { return time.Now().Add(r.asleep) }
func (r *readings) now() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nowLocked()
}

func (r *readings) answer(respond func(account string) string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.respond = respond
}

func (r *readings) sleep(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asleep += d
}

func (r *readings) times() []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.at)
}

func (r *readings) count() int { return len(r.times()) }

func (r *readings) start() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	r.t.Cleanup(func() { cancel(); <-done })
	synctest.Wait()
}

func (r *readings) can(account string, preserve bool) bool {
	provider, model := ProviderCodex, readingModel
	if strings.HasPrefix(account, "claude") {
		provider, model = ProviderClaude, "claude-opus-5-5"
	}
	_, _, ok := r.Dispatch(account, account, string(provider), model, preserve, r.now())
	return ok
}

func (r *readings) account(name string) AccountStatus {
	r.t.Helper()
	for _, a := range r.Snapshot().Accounts {
		if a.Name == name {
			return a
		}
	}
	r.t.Fatalf("no account %s", name)
	return AccountStatus{}
}

// codexUsage is a five-hour window that ends at reset, and a week, with or without credits.
func codexUsage(session, week float64, reset time.Time, credits string) string {
	if credits != "" {
		credits = `,"credits":` + credits
	}
	return fmt.Sprintf(`{"status_code":200,"body":{"rate_limit":{"allowed":true,
		"primary_window":{"used_percent":%g,"limit_window_seconds":18000,"reset_at":%d},
		"secondary_window":{"used_percent":%g,"limit_window_seconds":604800,"reset_at":%d}}%s}}`,
		session, reset.Unix(), week, reset.Add(72*time.Hour).Unix(), credits)
}

const someCredits = `{"has_credits":true,"unlimited":false,"balance":"50"}`

func TestAWindowThatEndsIsReadAgainAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a", "b")
		start := r.now()
		reset := map[string]time.Time{"a": start.Add(70 * time.Second), "b": start.Add(4 * time.Hour)}
		r.answer(func(name string) string {
			if !r.now().Before(reset[name]) {
				return codexUsage(0, 40, reset[name].Add(5*time.Hour), "")
			}
			return codexUsage(40, 40, reset[name], "")
		})
		r.start()
		time.Sleep(69 * time.Second)
		if !r.can("a", false) || r.count() != 2 {
			t.Fatalf("not eligible before the reset, %d reads", r.count())
		}
		time.Sleep(5 * time.Second)
		if !r.can("a", false) {
			t.Fatal("refused after the reset although the provider has a new window")
		}
		if r.count() != 3 {
			t.Errorf("%d reads, only the account that reset had to be read", r.count())
		}
		// The other account keeps its place in the schedule.
		time.Sleep(start.Add(182 * time.Second).Sub(r.now()))
		if r.count() != 5 {
			t.Errorf("%d reads after one interval, want both accounts read again", r.count())
		}
	})
}

func TestAProviderThatStillReportsTheOldWindowIsNotHammered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		start := r.now()
		behind := func(reset, caughtUp time.Time) {
			r.answer(func(string) string {
				if r.now().Before(caughtUp) {
					return codexUsage(40, 40, reset, "")
				}
				return codexUsage(0, 40, reset.Add(5*time.Hour), "")
			})
		}
		behind(start.Add(20*time.Second), start.Add(75*time.Second))
		r.start()
		time.Sleep(150 * time.Second)
		if !r.can("a", false) {
			t.Error("not back although the provider caught up")
		}
		if n := r.count(); n < 3 || n > 5 {
			t.Errorf("%d reads, want a few", n)
		}
		at := r.times()
		for i := 2; i < len(at); i++ {
			if gap := at[i].Sub(at[i-1]); gap < 30*time.Second {
				t.Errorf("read again after %s", gap)
			}
		}
		// A provider that never catches up is asked about as often as any other.
		behind(r.now().Add(time.Hour), r.now().Add(24*time.Hour))
		time.Sleep(time.Hour + time.Minute)
		before := r.count()
		time.Sleep(time.Hour)
		if n := r.count() - before; n > 25 {
			t.Errorf("%d reads in an hour of old answers", n)
		}
	})
}

func TestRequestsWaitForOneSharedCheckAfterSleep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a", "b")
		r.answer(func(string) string {
			time.Sleep(time.Second)
			return codexUsage(40, 40, r.now().Add(5*time.Hour), "")
		})
		r.start()
		time.Sleep(10 * time.Second)
		r.sleep(8 * time.Hour)
		if r.can("a", false) {
			t.Fatal("dispatched on last night's reading")
		}
		before, woke := r.count(), time.Now()
		route := Route{Model: readingModel, Provider: "codex"}
		gone, leave := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		for i := range 40 {
			ctx := t.Context()
			if i == 0 {
				ctx = gone
			}
			wg.Go(func() {
				if _, waiting := r.WaitForReading(ctx, route); waiting {
					t.Error("still waiting after the check")
				}
				if i == 0 && time.Since(woke) != 0 {
					t.Error("a client that left kept waiting")
				}
			})
		}
		synctest.Wait()
		leave()
		wg.Wait()
		if waited := time.Since(woke); waited > readingWait || !r.can("a", false) || !r.can("b", false) {
			t.Errorf("waited %s, a %t, b %t", waited, r.can("a", false), r.can("b", false))
		}
		if n := r.count() - before; n != 2 {
			t.Errorf("%d reads for 40 requests, want one of each account", n)
		}
		// With a good reading nobody waits, and nobody asks for more.
		now := time.Now()
		if _, waiting := r.WaitForReading(t.Context(), route); waiting || !time.Now().Equal(now) {
			t.Error("waited although an account is ready")
		}
	})
}

func TestTheCollectorNoticesThatTheComputerSlept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
		r.start()
		time.Sleep(10 * time.Second)
		r.sleep(8 * time.Hour)
		time.Sleep(31 * time.Second)
		if !r.can("a", false) {
			t.Error("still on last night's reading half a minute after waking")
		}
	})
	// The age of a reading has to include the night.
	c := NewController(nil, DefaultPolicySettings(), "", false, nil, nil)
	if now := c.nowFn(); now != now.Round(0) {
		t.Error("ages follow a clock that stops while the computer sleeps")
	}
}

func TestRequestsHearHowLongACheckTakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a", "claude-a")
		wait := `{"status_code":429,"header":{"Retry-After":["700"]}}`
		r.answer(func(string) string { return wait })
		r.start()
		began := time.Now()
		retry, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel})
		if !waiting || retry <= 10*time.Minute || retry > 700*time.Second || !time.Now().Equal(began) {
			t.Fatalf("retry %s waiting %t after %s", retry, waiting, time.Since(began))
		}
		if r.count() != 2 {
			t.Fatal("a request went around the provider's Retry-After")
		}
		// What a check cannot change is not worth waiting for.
		r.SetOverrides([]Override{{Kind: OverridePause, Account: "a", Provider: ProviderCodex}})
		for _, route := range []Route{{Model: readingModel}, {Model: "gpt-unknown"}, {Model: readingModel, Provider: "claude"}, {Model: readingModel, Account: "other"}} {
			if _, waiting := r.WaitForReading(t.Context(), route); waiting {
				t.Errorf("%+v waits for a reading that would not help", route)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) {
		// A provider that does not answer must not hold requests for longer than a few seconds.
		r := newReadings(t, "a")
		r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
		r.start()
		r.sleep(time.Hour)
		r.answer(func(string) string {
			time.Sleep(15 * time.Second)
			return codexUsage(40, 40, r.now().Add(5*time.Hour), "")
		})
		began := time.Now()
		if _, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel}); !waiting || time.Since(began) != readingWait {
			t.Errorf("waiting %t after %s", waiting, time.Since(began))
		}
		time.Sleep(20 * time.Second)
	})
	synctest.Test(t, func(t *testing.T) {
		// A sign-in that was turned down is no reading to wait for.
		r := newReadings(t, "a")
		r.answer(func(string) string { return `{"status_code":401}` })
		r.start()
		if _, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel}); waiting || r.account("a").State != StateSignedOut {
			t.Error("a rejected sign-in must stay a refusal")
		}
	})
}

func TestAFailedPassIsNotRepeatedForEveryRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
		r.start()
		r.mu.Lock()
		r.broken = true
		r.mu.Unlock()
		r.sleep(time.Hour)
		for range 20 {
			if retry, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel}); !waiting || retry > checkSpacing || retry < 20*time.Second {
				t.Fatalf("waiting %t, retry %s", waiting, retry)
			}
		}
		if r.lists != 2 {
			t.Errorf("%d passes for 20 requests", r.lists)
		}
		r.mu.Lock()
		r.broken = false
		r.mu.Unlock()
		time.Sleep(checkSpacing)
		if _, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel}); waiting || !r.can("a", false) {
			t.Error("did not recover")
		}
	})
}

func TestAFailedCheckLeavesTheLastReadingInUse(t *testing.T) {
	for name, tc := range map[string]struct {
		body      string
		trusted   bool
		rateLimit bool
	}{
		"network":        {`{"error":"request failed"}`, true, false},
		"provider 500":   {`{"status_code":500}`, true, false},
		"provider 503":   {`{"status_code":503}`, true, false},
		"provider 529":   {`{"status_code":529}`, true, false},
		"usage limit":    {`{"status_code":429}`, true, true},
		"signed out":     {`{"status_code":401}`, false, false},
		"not understood": {`{"status_code":200,"body":{}}`, false, false},
		"not found":      {`{"status_code":404}`, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			now := quotaNow
			cred := `{"name":"a","provider":"codex","auth_index":"test-index"}`
			body := codexUsage(40, 40, now.Add(20*time.Minute), "")
			c := quotaController(t, &now, &cred, []string{readingModel}, func(quotaRequest) string { return body })
			c.mgmt.client.Transport = engineFailures{c.mgmt.client.Transport}
			quotaPass(t, c, true)
			can := func() bool {
				_, _, ok := c.Dispatch("a", "test-index", "codex", readingModel, false, now)
				return ok
			}
			body, now = tc.body, now.Add(3*time.Minute)
			a := quotaPass(t, c, true)
			if can() != tc.trusted || (a.CheckError != "") != tc.trusted || (a.Error != "") == tc.trusted || a.RateLimited != tc.rateLimit || a.PausedUntil == nil {
				t.Fatalf("dispatch %t after the failure: %+v", can(), a)
			}
			if !tc.trusted {
				return
			}
			if a.Stale || a.UsageAt == nil || *a.UsageAt != quotaNow.Format(time.RFC3339) || a.State != StateReady {
				t.Errorf("the reading lost its own age: %+v", a)
			}
			// Also while the pause keeps the account from being read.
			now = now.Add(20 * time.Second)
			if a = quotaPass(t, c, false); !can() || a.CheckError == "" || a.Error != "" {
				t.Fatalf("refused during the pause: %+v", a)
			}
			// A window that has ended is not trusted, whatever failed.
			now = quotaNow.Add(20*time.Minute + time.Second)
			if can() {
				t.Error("dispatched on a window that has ended")
			}
			if a = quotaPass(t, c, true); can() || a.Error == "" || a.CheckError != "" {
				t.Errorf("trusted an ended window: %+v", a)
			}
			body = codexUsage(5, 41, now.Add(5*time.Hour), "")
			now = now.Add(2 * time.Hour)
			if a = quotaPass(t, c, true); !can() || a.CheckError != "" || a.Error != "" || a.PausedUntil != nil {
				t.Errorf("did not recover: %+v", a)
			}
		})
	}
}

// engineFailures answers like the engine when its own request to the provider failed.
type engineFailures struct{ http.RoundTripper }

func (f engineFailures) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := f.RoundTripper.RoundTrip(r)
	if err != nil || r.URL.Path != "/v8/management/requests/api-call" {
		return resp, err
	}
	raw := make([]byte, 64)
	n, _ := resp.Body.Read(raw)
	resp.Body = &joined{Reader: strings.NewReader(string(raw[:n])), rest: resp.Body}
	switch {
	case strings.HasPrefix(string(raw[:n]), `{"error":"request failed"`):
		resp.StatusCode = http.StatusBadGateway
	case strings.HasPrefix(string(raw[:n]), `{"error":"auth token refresh failed"`):
		resp.StatusCode = http.StatusBadRequest
	}
	return resp, nil
}

type joined struct {
	*strings.Reader
	rest interface{ Read([]byte) (int, error) }
}

func (j *joined) Read(p []byte) (int, error) {
	if j.Len() > 0 {
		return j.Reader.Read(p)
	}
	return j.rest.Read(p)
}
func (j *joined) Close() error { return nil }

func TestAReadingIsTrustedForHalfAnHourAtMost(t *testing.T) {
	now := quotaNow
	cred := `{"name":"a","provider":"codex","auth_index":"test-index"}`
	body := codexUsage(40, 40, now.Add(4*time.Hour), "")
	c := quotaController(t, &now, &cred, []string{readingModel}, func(quotaRequest) string { return body })
	quotaPass(t, c, true)
	body = `{"status_code":503}`
	for now = quotaNow.Add(3 * time.Minute); now.Before(quotaNow.Add(45 * time.Minute)); now = now.Add(3 * time.Minute) {
		a := quotaPass(t, c, false)
		_, _, ok := c.Dispatch("a", "test-index", "codex", readingModel, false, now)
		if want := now.Sub(quotaNow) <= StaleUsageMaxAge; ok != want {
			t.Errorf("after %s: dispatch %t, %+v", now.Sub(quotaNow), ok, a)
		}
	}
}

func TestBackoffGrowsOnlyWhenTheProviderAnswered(t *testing.T) {
	after := func(body string, failures int) time.Duration {
		now := quotaNow
		cred := `{"name":"a","provider":"codex","auth_index":"test-index"}`
		c := quotaController(t, &now, &cred, []string{readingModel}, func(quotaRequest) string { return body })
		c.mgmt.client.Transport = engineFailures{c.mgmt.client.Transport}
		var a AccountStatus
		for range failures {
			a = quotaPass(t, c, true)
			until, err := time.Parse(time.RFC3339, *a.PausedUntil)
			if err != nil {
				t.Fatal(err)
			}
			now = until
		}
		until, _ := time.Parse(time.RFC3339, *a.PausedUntil)
		read, _ := time.Parse(time.RFC3339, c.Snapshot().Health.LastAttemptAt)
		return until.Sub(read)
	}
	if one, many := after(`{"error":"request failed"}`, 1), after(`{"error":"request failed"}`, 12); one != 30*time.Second || many != one {
		t.Errorf("an unreachable provider is tried again after %s, and later after %s", one, many)
	}
	if one, many := after(`{"status_code":503}`, 1), after(`{"status_code":503}`, 5); one != time.Minute || many != 16*time.Minute {
		t.Errorf("a provider that answers 503 is asked again after %s, and later after %s", one, many)
	}
	// Offline, a sign-in that ran out cannot be renewed either.
	if many := after(`{"error":"auth token refresh failed"}`, 12); many != maxShortPause {
		t.Errorf("a sign-in that could not be renewed waits %s", many)
	}
}

func TestRefreshLiftsOnlyConduitsOwnPause(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		reads bool
	}{
		"own pause":     {`{"status_code":429}`, true},
		"provider asks": {`{"status_code":429,"header":{"Retry-After":["3600"]}}`, false},
		"overloaded":    {`{"status_code":529,"header":{"Retry-After":["3600"]}}`, false},
		"signed out":    {`{"status_code":401}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := newReadings(t, "a")
				r.answer(func(string) string { return tc.body })
				r.start()
				time.Sleep(90 * time.Second)
				r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
				before := r.count()
				if accepted, _ := r.RequestRefresh(); !accepted {
					t.Fatal("refresh not accepted")
				}
				synctest.Wait()
				if r.can("a", false) != tc.reads || r.count()-before != map[bool]int{true: 1}[tc.reads] {
					t.Errorf("eligible %t after %d reads", r.can("a", false), r.count()-before)
				}
				// Asking again too soon stays coordinated.
				if accepted, next := r.RequestRefresh(); accepted || next.Sub(r.now()) != refreshCooldown {
					t.Errorf("second refresh accepted %t, next %s", accepted, next)
				}
			})
		})
	}
}

func TestPausesFromAnOlderVersionCountAsAskedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		r.answer(func(string) string { return `{"status_code":429}` })
		r.start()
		file := filepath.Join(r.dir, "state", "pool-runtime.json")
		var saved persistedRuntimeState
		if err := readPoolFile(filepath.Dir(file), filepath.Base(file), &saved); err != nil {
			t.Fatal(err)
		}
		entry := saved.Entries["a"]
		if entry.PausedUntil == "" || entry.RetryAt == nil || *entry.RetryAt != "" {
			t.Fatalf("a pause Conduit chose is not told apart: %+v", entry)
		}
		for _, old := range []bool{false, true} {
			if old {
				entry.RetryAt = nil
				saved.Entries["a"] = entry
				raw, _ := json.Marshal(saved)
				if err := writePoolAtomic(file, raw); err != nil {
					t.Fatal(err)
				}
			}
			c := NewController(r.mgmt, DefaultPolicySettings(), r.dir, false, nil, r.now)
			if rt := c.runtime["a"]; rt.pausedFor(checkManual, r.now()) != old || !rt.pausedFor(checkScheduled, r.now()) {
				t.Errorf("old file %t: pause %+v", old, rt)
			}
		}
	})
}

func TestCreditsAreNotSpentOnAnOldReading(t *testing.T) {
	type want struct{ rule, listed, preserve bool }
	for name, tc := range map[string]struct {
		credits       string
		session, week float64
		fail          bool
		want          want // a model the pool rule keeps off credits, one it allows, a client that may not spend
	}{
		"plenty left":               {someCredits, 40, 60, false, want{true, true, true}},
		"nearly used up":            {someCredits, 40, 98, false, want{false, true, false}},
		"session nearly used up":    {someCredits, 98.5, 60, false, want{false, true, false}},
		"check failed":              {someCredits, 40, 60, true, want{false, true, false}},
		"no credits, nearly out":    {"", 40, 99, false, want{true, true, true}},
		"no credits, check failed":  {"", 40, 60, true, want{true, true, true}},
		"empty credits, check fail": {`{"has_credits":true,"unlimited":false,"balance":"0"}`, 40, 60, true, want{true, true, true}},
	} {
		t.Run(name, func(t *testing.T) {
			now := quotaNow
			cred := `{"name":"a","provider":"codex","auth_index":"test-index"}`
			body := codexUsage(tc.session, tc.week, now.Add(4*time.Hour), tc.credits)
			c := quotaController(t, &now, &cred, []string{readingModel, "gpt-6-luna"}, func(quotaRequest) string { return body })
			quotaPass(t, c, true)
			if tc.fail {
				body, now = `{"status_code":503}`, now.Add(3*time.Minute)
				quotaPass(t, c, true)
			}
			can := func(model string, preserve bool) bool {
				_, _, ok := c.Dispatch("a", "test-index", "codex", model, preserve, now)
				return ok
			}
			if got := (want{can(readingModel, false), can("gpt-6-luna", false), can("gpt-6-luna", true)}); got != tc.want {
				t.Errorf("got %+v, want %+v: %+v", got, tc.want, c.Snapshot().Accounts[0])
			}
			if blocked, _ := c.CreditPreserveBlocked("gpt-6-luna", now); blocked == tc.want.preserve {
				t.Errorf("client that may not spend credits blocked %t", blocked)
			}
			// Only a failed check is worth waiting for.
			for _, route := range []Route{{Model: readingModel}, {Model: "gpt-6-luna", Preserve: true}} {
				allowed := tc.want.rule
				if route.Preserve {
					allowed = tc.want.preserve
				}
				if _, waiting := c.AwaitsReading(route, now); waiting != (tc.fail && !allowed) {
					t.Errorf("%+v waits %t", route, waiting)
				}
			}
			// The reader can still lift the pool's own rule for one account.
			c.SetOverrides([]Override{{Kind: OverridePin, Account: "a", Provider: ProviderCodex, AllowCredits: true}})
			if !can(readingModel, false) || can(readingModel, true) != tc.want.preserve {
				t.Error("a pin with credits does not lift the pool rule, or lifts the client's")
			}
		})
	}
}

func TestClaudeExtraUsageStopsClientsThatMayNotSpend(t *testing.T) {
	now := quotaNow
	cred := `{"name":"c","provider":"claude","auth_index":"test-index"}`
	used, extra := 60.0, true
	c := quotaController(t, &now, &cred, []string{"claude-opus-5-5"}, func(quotaRequest) string {
		return fmt.Sprintf(`{"status_code":200,"body":{"five_hour":{"utilization":%g},"seven_day":{"utilization":20},"extra_usage":{"is_enabled":%t}}}`, used, extra)
	})
	settings := DefaultPolicySettings()
	settings.ClaudeRequireExtraUsageDisabled = false
	if _, err := c.UpdateSettings(settings, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		used           float64
		extra, inherit bool
		preserve       bool
	}{{60, true, true, true}, {99, true, true, false}, {99, false, true, true}} {
		used, extra = tc.used, tc.extra
		now = now.Add(2 * time.Minute)
		quotaPass(t, c, true)
		for _, preserve := range []bool{false, true} {
			want := tc.inherit
			if preserve {
				want = tc.preserve
			}
			if _, _, ok := c.DispatchRegisteredClaude("c", "test-index", "claude-opus-5-5", preserve, now); ok != want {
				t.Errorf("%+v preserve=%t: dispatch %t", tc, preserve, ok)
			}
		}
		if blocked, _ := c.CreditPreserveBlocked("claude-opus-5-5", now); blocked == tc.preserve {
			t.Errorf("%+v: blocked %t", tc, blocked)
		}
	}
}

func TestAccountsNearTheirCreditsAreWatched(t *testing.T) {
	reads := func(week float64, credits string) int {
		n := 0
		synctest.Test(t, func(t *testing.T) {
			r := newReadings(t, "a")
			r.answer(func(string) string { return codexUsage(10, week, r.now().Add(5*time.Hour), credits) })
			r.start()
			time.Sleep(12*time.Minute + time.Second)
			n = r.count()
		})
		return n
	}
	if far, near, none := reads(80, someCredits), reads(92, someCredits), reads(92, ""); far != 5 || none != 5 || near < 12 || near > 14 {
		t.Errorf("12 minutes: %d reads at 80%%, %d at 92%%, %d at 92%% without credits", far, near, none)
	}
}

func TestAClaudeModelLimitThatResetAsksForAReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "claude-a")
		reset := r.now().Add(40 * time.Second)
		r.answer(func(string) string {
			used := 100
			if at := r.now(); !at.Before(reset) {
				used, reset = 0, at.Add(7*24*time.Hour)
			}
			return fmt.Sprintf(`{"status_code":200,"body":{"five_hour":{"utilization":10},"seven_day":{"utilization":20},"extra_usage":{"is_enabled":false},"limits":[{"kind":"weekly_scoped","percent":%d,"resets_at":%q,"scope":{"model":{"display_name":"Opus"}}}]}}`, used, reset.UTC().Format(time.RFC3339))
		})
		r.start()
		if r.can("claude-a", false) {
			t.Fatal("the limit is not used up")
		}
		time.Sleep(45 * time.Second)
		if !r.can("claude-a", false) || r.count() != 2 {
			t.Errorf("eligible %t after %d reads", r.can("claude-a", false), r.count())
		}
	})
}

func TestAnUnusableAnswerIsNotAskedForAgainAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Half of a Google account is up to date, and the model asked for is not.
		now := time.Now()
		c := NewController(NewManagementClient("http://engine.invalid", "x", &http.Client{}), DefaultPolicySettings(), "", false, nil, nil)
		c.EnableEmbeddedDispatch()
		old, next := now.Add(-time.Minute).UnixMilli(), now.Add(time.Hour).UnixMilli()
		read := now.UTC().Format(time.RFC3339)
		u := &Usage{Provider: ProviderAntigravity, Scoped: []ScopedLimit{{Model: "gemini-a", ResetsAt: &old}, {Model: "gemini-b", ResetsAt: &next}}}
		c.snapshot.Accounts = []AccountStatus{{Name: "g", AuthIndex: "g", Provider: ProviderAntigravity, Models: []string{"gemini-a", "gemini-b"}, Usage: u, UsageAt: &read, State: StateReady}}
		*c.ensureRuntimeLocked("g") = accountRuntimeState{LastUsage: u, LastUsageAt: &now}
		c.recomputeLocked(now)
		if retry, waiting := c.WaitForReading(t.Context(), Route{Model: "gemini-a"}); !waiting || retry != checkSpacing || !time.Now().Equal(now) {
			t.Errorf("waiting %t, retry %s after %s", waiting, retry, time.Since(now))
		}
		if _, waiting := c.WaitForReading(t.Context(), Route{Model: "gemini-b"}); waiting {
			t.Error("the other model was held up as well")
		}
	})
}

func TestASignInIsRenewedBeforeItsUsageIsRead(t *testing.T) {
	now := quotaNow
	cred := `{"name":"a","provider":"codex","auth_index":"test-index"}`
	var order []string
	c := quotaController(t, &now, &cred, []string{readingModel}, func(quotaRequest) string {
		order = append(order, "read")
		return codexUsage(40, 40, now.Add(4*time.Hour), "")
	})
	var failure error
	c.OnRenew(func(_ context.Context, index string) error {
		order = append(order, "renew "+index)
		return failure
	})
	quotaPass(t, c, true)
	if !slices.Equal(order, []string{"renew test-index", "read"}) {
		t.Fatalf("order %v", order)
	}
	// Whether the sign-in still counts is open, so neither a read nor the old reading settles it.
	failure, order, now = errOldWindow, nil, now.Add(3*time.Minute)
	a := quotaPass(t, c, true)
	if _, _, ok := c.Dispatch("a", "test-index", "codex", readingModel, false, now); ok || a.LoginRejected || a.Error == "" || !slices.Equal(order, []string{"renew test-index"}) {
		t.Errorf("dispatch %t, order %v, %+v", ok, order, a)
	}
}

// The clock had been ahead, and is corrected while an account is paused.
func TestAClockSetBackDoesNotStretchAPause(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		pause time.Duration
	}{
		"own pause":     {`{"status_code":503}`, time.Minute},
		"provider asks": {`{"status_code":429,"header":{"Retry-After":["900"]}}`, 15 * time.Minute},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %t", name, restart), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := newReadings(t, "a")
					r.answer(func(string) string { return tc.body })
					if err := r.RunPass(t.Context(), true); err != nil {
						t.Fatal(err)
					}
					r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
					r.sleep(-3 * time.Hour)
					if restart {
						r.Controller = NewController(r.mgmt, DefaultPolicySettings(), r.dir, false, nil, r.now)
						r.EnableEmbeddedDispatch()
					}
					r.start()
					// The provider still gets the whole pause it asked for.
					time.Sleep(tc.pause - 10*time.Second)
					if r.count() != 1 {
						t.Errorf("asked again %s into a pause of %s", tc.pause-10*time.Second, tc.pause)
					}
					time.Sleep(10*time.Second + 3*time.Minute + clockTick)
					if !r.can("a", false) {
						_, retry := r.WaitForReading(t.Context(), Route{Model: readingModel})
						t.Errorf("still out after the pause, waiting %t: %+v", retry, r.runtime["a"])
					}
				})
			})
		}
	}
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(5*time.Hour), "") })
		r.start()
		if accepted, _ := r.RequestRefresh(); !accepted {
			t.Fatal("refresh not accepted")
		}
		r.sleep(-3 * time.Hour)
		if accepted, next := r.RequestRefresh(); accepted || next.Sub(r.now()) > refreshCooldown {
			t.Errorf("accepted %t, next refresh in %s", accepted, next.Sub(r.now()))
		}
	})
}

func TestAnAccountListThatCannotBeReadIsNotAskedForEverySecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a")
		r.answer(func(string) string { return codexUsage(40, 40, r.now().Add(time.Minute), "") })
		r.start()
		r.mu.Lock()
		r.broken, r.lists = true, 0
		r.mu.Unlock()
		time.Sleep(11 * time.Minute)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.lists < 10 || r.lists > 25 {
			t.Errorf("%d tries in ten minutes", r.lists)
		}
	})
}

// The watch near the limit is only a plan. A provider that hangs, or a short sleep, breaks it.
func TestAnOldReadingNearTheLimitDoesNotCountForClientsThatMayNotSpend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newReadings(t, "a", "b")
		week := 95.0
		r.answer(func(account string) string {
			credits := someCredits
			if account == "b" {
				credits = ""
			}
			return codexUsage(10, week, r.now().Add(5*time.Hour), credits)
		})
		r.start()
		if !r.can("a", true) || !r.can("b", true) {
			t.Fatal("a fresh reading below the stop does not count")
		}
		r.sleep(5 * time.Minute)
		if r.can("a", true) || !r.can("a", false) || !r.can("b", true) {
			t.Errorf("old reading: never spend %t, may spend %t, without credits %t", r.can("a", true), r.can("a", false), r.can("b", true))
		}
		// A request that lacks nothing but the reading has it made.
		if _, waiting := r.WaitForReading(t.Context(), Route{Model: readingModel, Account: "a", Preserve: true}); waiting || !r.can("a", true) {
			t.Errorf("waiting %t, %+v", waiting, r.account("a"))
		}
	})
}
