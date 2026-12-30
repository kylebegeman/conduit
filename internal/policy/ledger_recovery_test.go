package policy

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fullDisk makes every write of the manager stop after a few bytes for as long as it is on.
func fullDisk(m *Manager) *atomic.Bool {
	full := new(atomic.Bool)
	m.ledgerWrite = func(f *os.File, data []byte) (int, error) {
		if !full.Load() {
			return f.Write(data)
		}
		n, _ := f.Write(data[:5])
		return n, errors.New("no space left on device")
	}
	return full
}

func TestLedgerRecoversOnceTheDiskHasRoom(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 4, 1_000)
	m, client := openBudget(t, fc, &now)
	var logs bytes.Buffer
	m.LogTo(slog.New(slog.NewTextHandler(&logs, nil)))
	full := fullDisk(m)
	running := mustAdmit(t, m, client, 10)

	full.Store(true)
	for range 5 {
		if _, refusal := m.Admit(client, 10); refusal == nil || refusal.Type != "accounting_unavailable" {
			t.Fatalf("admitted a request that could not be saved: %v", refusal)
		}
		if state := m.AccountingState(); state != AccountingUnsaved {
			t.Fatalf("state while the disk is full: %q", state)
		}
		now = now.Add(10 * time.Second)
	}
	actual := int64(25)
	running.Settle(&actual, true)

	// Room again. A request that comes at once does not wait for the next try, and any later
	// one is admitted without a restart.
	m.Flush()
	full.Store(false)
	if _, refusal := m.Admit(client, 10); refusal == nil {
		t.Fatal("tried again within a second")
	}
	now = now.Add(24 * time.Hour).Truncate(24 * time.Hour).Add(-time.Second) // Still the same day.
	mustAdmit(t, m, client, 10).Settle(nil, false)
	if state := m.AccountingState(); state != AccountingOK {
		t.Fatalf("state after recovery: %q", state)
	}
	if failed, saved := strings.Count(logs.String(), "level=ERROR"), strings.Count(logs.String(), "saved again"); failed != 1 || saved != 1 {
		t.Fatalf("logged the failure %d times and the recovery %d times:\n%s", failed, saved, logs.String())
	}
	// Nothing that ran is missing from the budget, now or after a restart.
	want := ClientCounter{Requests: 2, Tokens: 35}
	checkCounter(t, m, want)
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, want)
}

func TestLedgerRecoversWithoutARequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fc := budgetConfig(t, 3, 100)
		m, err := NewManager(t.Context(), fc, nil)
		if err != nil {
			t.Fatal(err)
		}
		client, _ := m.CurrentClient("client-a")
		full := fullDisk(m)
		full.Store(true)
		if _, refusal := m.Admit(client, 10); refusal == nil {
			t.Fatal("admitted a request that could not be saved")
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan struct{})
		go func() { m.Run(ctx); close(ended) }()
		time.Sleep(time.Minute)
		if state := m.AccountingState(); state != AccountingUnsaved {
			t.Fatalf("state on a full disk: %q", state)
		}
		full.Store(false)
		time.Sleep(ledgerRetryTick + time.Second)
		if state := m.AccountingState(); state != AccountingOK {
			t.Fatalf("state once there is room: %q", state)
		}
		stop()
		<-ended
	})
}

// A full disk accepts a new file, or a few bytes, and then no more. What it kept must not stop
// the next start.
func TestLedgerFailedRecordLeavesNothingBehind(t *testing.T) {
	for _, earlier := range []int{0, 1} {
		now := time.Unix(1_700_000_000, 0)
		fc := budgetConfig(t, 5, 100)
		m, client := openBudget(t, fc, &now)
		for range earlier {
			mustAdmit(t, m, client, 10)
		}
		fullDisk(m).Store(true)
		if _, refusal := m.Admit(client, 10); refusal == nil {
			t.Fatal("admitted a request that could not be saved")
		}
		// The process is killed here.
		m, client = openBudget(t, fc, &now)
		checkCounter(t, m, ClientCounter{Requests: earlier, Tokens: int64(10 * earlier)})
		mustAdmit(t, m, client, 10)
	}
}

func TestClockSetBack(t *testing.T) {
	const day = "2023-11-14"
	start := time.Unix(1_700_000_000, 0)
	for _, limited := range []bool{true, false} {
		requests, tokens := 0, int64(0)
		if limited {
			requests, tokens = 1, 100
		}
		fc := budgetConfig(t, requests, tokens)
		now := start
		m, client := openBudget(t, fc, &now)
		mustAdmit(t, m, client, 10).Settle(nil, false)
		now = start.Add(-48 * time.Hour)

		_, refusal := m.Admit(client, 10)
		_, _, ledger := m.Snapshot()
		if limited {
			if refusal == nil || refusal.Type != "accounting_unavailable" || !strings.Contains(refusal.Message, day) || !strings.Contains(refusal.Message, "clock") {
				t.Fatalf("a client got a second daily budget, or no reason: %v", refusal)
			}
			if state := m.AccountingState(); state != AccountingClockBehind {
				t.Fatalf("state: %q", state)
			}
			for _, save := range []struct {
				name string
				do   func()
			}{{"ledger.journal", func() {}}, {"ledger.json", m.Flush}} {
				save.do()
				_, err := NewManager(t.Context(), fc, func() time.Time { return now })
				if err == nil {
					t.Fatal("started with a second daily budget")
				}
				for _, want := range []string{filepath.Join(fc.StateDir, "state", save.name) + " has counts for " + day, "2023-11-12", "correct it", "move ledger.json and ledger.journal out of " + filepath.Join(fc.StateDir, "state")} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("missing %q in %v", want, err)
					}
				}
			}
			continue
		}

		if refusal != nil || ledger.Day != day || m.AccountingState() != AccountingOK {
			t.Fatalf("no client has a daily limit, but: %v, %s, %s", refusal, ledger.Day, m.AccountingState())
		}
		m.Flush()
		m, client = openBudget(t, fc, &now)
		var logs bytes.Buffer
		m.LogTo(slog.New(slog.NewTextHandler(&logs, nil)))
		for _, want := range []string{"level=WARN", day, "2023-11-12", m.ledgerPath, "correct it", "move ledger.json and ledger.journal"} {
			if !strings.Contains(logs.String(), want) {
				t.Errorf("missing %q in %s", want, logs.String())
			}
		}
		mustAdmit(t, m, client, 10).Settle(nil, false)
		// The counts of the recorded day stay, so a limit that is set now cannot start afresh.
		if _, _, ledger = m.Snapshot(); ledger.Day != day || ledger.Clients["client-a"].Requests != 3 {
			t.Fatalf("lost the recorded counts: %+v", ledger)
		}
		policies, rev, _ := m.Snapshot()
		limits := policies.Clients["client-a"]
		limits.RequestsPerDay = 1
		policies.Clients["client-a"] = limits
		if _, err := m.ApplyMutablePolicies(policies, rev); err != nil {
			t.Fatal(err)
		}
		client, _ = m.CurrentClient("client-a")
		if _, refusal := m.Admit(client, 10); refusal == nil || refusal.Type != "accounting_unavailable" {
			t.Fatalf("a new limit is not protected: %v", refusal)
		}
		// Once the clock is past the recorded day, a new day starts as usual.
		now = start.Add(24 * time.Hour)
		mustAdmit(t, m, client, 10)
	}
}

// Requests that wait for a recovery over midnight belong to the new day.
func TestRecoveryAcrossMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, err := NewManager(t.Context(), budgetConfig(t, 50, 1_000), nil)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour - 3*time.Second)))
		client, _ := m.CurrentClient("client-a")
		full := fullDisk(m)
		full.Store(true)
		if _, refusal := m.Admit(client, 10); refusal == nil {
			t.Fatal("admitted a request that could not be saved")
		}
		full.Store(false)
		time.Sleep(ledgerRetryEvery + 200*time.Millisecond) // The write below ends after midnight.
		write := m.ledgerWrite
		m.ledgerWrite = func(f *os.File, data []byte) (int, error) {
			time.Sleep(2 * time.Second)
			return write(f, data)
		}
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Go(func() {
				time.Sleep(time.Duration(i) * 100 * time.Millisecond)
				if _, refusal := m.Admit(client, 10); refusal != nil && strings.Contains(refusal.Message, "clock") {
					t.Errorf("request %d: %s", i, refusal.Message)
				}
			})
		}
		wg.Wait()
	})
}
