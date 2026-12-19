package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestLedgerRefusesCorruptState(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	for _, tc := range []struct {
		path, contents string
	}{
		{"state", "unavailable"},
		{"state/ledger.json", "{"},
		{"state/ledger.journal", ""},
		{"state/ledger.journal", `{"version":1,`},
		{"state/ledger.journal", "{}\n"},
		{"clients.json", "{"},
		{"clients.json", `{"version":1,"maxConcurrent":0,"interactiveReserved":0,"clients":{"client-a":{}}}`},
		{"clients.json", `{"version":1,"clients":{"client-a":{"tokensPerDay":-10}}}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			fc := budgetConfig(t, 1, 10)
			path := filepath.Join(fc.StateDir, tc.path)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewManager(context.Background(), fc, func() time.Time { return now }); err == nil {
				t.Fatal("silently ignored unusable state")
			}
		})
	}
}

func TestLedgerCorruptJournalCannotFallBackToOlderState(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 2, 20)
	m, client := openBudget(t, fc, &now)
	mustAdmit(t, m, client, 10).Settle(nil, true)
	m.Flush()
	mustAdmit(t, m, client, 10).Settle(nil, false)
	journal, err := os.ReadFile(m.ledgerJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, damaged := range [][]byte{
		bytes.ReplaceAll(journal, []byte(`"tokens":20`), []byte(`"tokens":10`)),
		append(bytes.Clone(journal), []byte("corrupt\n")...),
		append(bytes.Clone(journal), []byte("garbage")...),
		append(bytes.Clone(journal), journal...),
	} {
		if err := os.WriteFile(m.ledgerJournalPath, damaged, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewManager(context.Background(), fc, func() time.Time { return now }); err == nil {
			t.Fatal("reloaded stale checkpoint or damaged journal")
		}
	}
}

func TestLedgerLegacyCheckpointAndRepeatedCrashRecovery(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 2, 20)
	m, _ := openBudget(t, fc, &now)
	_, _, ledger := m.Snapshot()
	ledger.UpdatedAt = now.UTC().Format(time.RFC3339)
	ledger.Clients["client-a"] = ClientCounter{Requests: 2, Tokens: 10, Active: 1, ReservedTokens: 10}
	raw, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.ledgerPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		m, client := openBudget(t, fc, &now)
		checkCounter(t, m, ClientCounter{Requests: 2, Tokens: 20})
		_, _, snapshot := m.Snapshot()
		if snapshot.RecoveredReservations != 1 {
			t.Fatalf("recovered %d reservations", snapshot.RecoveredReservations)
		}
		if _, refusal := m.Admit(client, 1); refusal == nil {
			t.Fatal("recovered reservation bypassed")
		}
	}
}

func TestLedgerFailedGroupCommitRefusesAndReleasesAllSlots(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 100, 1_000)
	m, client := openBudget(t, fc, &now)
	if err := os.Mkdir(m.ledgerJournalPath, 0o700); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if lease, refusal := m.Admit(client, 10); lease != nil || refusal == nil || refusal.Type != "accounting_unavailable" {
				t.Errorf("failed write returned lease %v, refusal %v", lease != nil, refusal)
			}
		}()
	}
	close(start)
	wg.Wait()
	checkCounter(t, m, ClientCounter{})
	if m.ledgerPersisted != 0 {
		t.Fatal("failed generation marked persisted")
	}
	if err := os.Remove(m.ledgerJournalPath); err != nil {
		t.Fatal(err)
	}
	m.Flush()
	mustAdmit(t, m, client, 10).Settle(nil, false)
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 1, Tokens: 10})
}

func TestLedgerFailureWhileSettlingBlocksDispatch(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 3, 40)
	m, client := openBudget(t, fc, &now)
	a := mustAdmit(t, m, client, 10)
	b := mustAdmit(t, m, client, 10)
	// Simulate an inaccessible writer without deleting any durable state.
	path := m.ledgerJournalPath
	m.ledgerJournalPath = filepath.Dir(path)
	actual := int64(17)
	a.Settle(&actual, true)
	m.ledgerJournalPath = path
	checkCounter(t, m, ClientCounter{Requests: 2, Active: 1, Tokens: 17, ReservedTokens: 10})
	if _, err := m.Admit(client, 1); err == nil || err.Type != "accounting_unavailable" {
		t.Fatalf("admission with failed settlement: %v", err)
	}
	if err := b.Revalidate("model-a"); err == nil || err.Type != "accounting_unavailable" {
		t.Fatalf("dispatch with failed settlement: %v", err)
	}
	b.Settle(nil, false)
	m.Flush()
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 2, Tokens: 27})
}

func TestLedgerFailedCheckpointPreservesJournalAndBlocksRecovery(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 3, 40)
	m, client := openBudget(t, fc, &now)
	mustAdmit(t, m, client, 10)
	before, err := os.ReadFile(m.ledgerJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(m.ledgerPath, 0o700); err != nil {
		t.Fatal(err)
	}
	m.Flush()
	if _, err := m.Admit(client, 1); err == nil || err.Type != "accounting_unavailable" {
		t.Fatalf("admission after failed checkpoint: %v", err)
	}
	if _, err := NewManager(context.Background(), fc, func() time.Time { return now }); err == nil {
		t.Fatal("manager opened after recovery checkpoint failed")
	}
	after, err := os.ReadFile(m.ledgerJournalPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed recovery damaged journal: %v", err)
	}
	if err := os.Remove(m.ledgerPath); err != nil {
		t.Fatal(err)
	}
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 1, Tokens: 10})
}

func TestLedgerOverageCheckpointAfterInterruptedJournal(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 2, 20)
	m, client := openBudget(t, fc, &now)
	lease := mustAdmit(t, m, client, 10)
	// The append cannot open the missing journal. A complete snapshot can
	// still be saved, including usage beyond the original hold.
	if err := os.Rename(m.ledgerJournalPath, m.ledgerJournalPath+".old"); err != nil {
		t.Fatal(err)
	}
	actual := int64(20)
	lease.Settle(&actual, false)
	m, client = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 1, Tokens: 20})
	if _, err := m.Admit(client, 1); err == nil || err.Reason != "tokens" {
		t.Fatalf("overage not enforced: %v", err)
	}
}

func TestLedgerCheckpointUsesFreshPrivateFile(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 3, 40)
	m, client := openBudget(t, fc, &now)
	stale := m.ledgerPath + ".tmp"
	if err := os.WriteFile(stale, []byte("unrelated"), 0644); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, m, client, 10).Settle(nil, false)
	m.Flush()
	if raw, err := os.ReadFile(stale); err != nil || string(raw) != "unrelated" {
		t.Error("checkpoint reused a pre-existing temporary file")
	}
	m, _ = openBudget(t, fc, &now)
	checkCounter(t, m, ClientCounter{Requests: 1, Tokens: 10})
}

func TestLedgerRejectsSharedJournalBeforeAppendAndRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix file modes")
	}
	now := time.Unix(1_700_000_000, 0)
	fc := budgetConfig(t, 3, 40)
	m, client := openBudget(t, fc, &now)
	mustAdmit(t, m, client, 10).Settle(nil, false)
	before, err := os.ReadFile(m.ledgerJournalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(m.ledgerJournalPath, 0644); err != nil {
		t.Fatal(err)
	}
	if _, refusal := m.Admit(client, 10); refusal == nil || refusal.Type != "accounting_unavailable" {
		t.Error("accepted admission with a shared journal")
	}
	if _, err := NewManager(t.Context(), fc, func() time.Time { return now }); err == nil {
		t.Error("recovered from a shared journal")
	}
	if after, err := os.ReadFile(m.ledgerJournalPath); err != nil || !bytes.Equal(before, after) {
		t.Error("shared journal changed")
	}
}

func TestPrivatePolicyAndLedgerRequiredOnStartup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix file modes")
	}
	for _, which := range []string{"clients", "ledger"} {
		t.Run(which, func(t *testing.T) {
			now := time.Unix(1_700_000_000, 0)
			fc := budgetConfig(t, 2, 40)
			m, client := openBudget(t, fc, &now)
			policies, rev, _ := m.Snapshot()
			if _, err := m.ApplyMutablePolicies(policies, rev); err != nil {
				t.Fatal(err)
			}
			mustAdmit(t, m, client, 10).Settle(nil, false)
			m.Flush()
			path := m.policiesPath
			if which == "ledger" {
				path = m.ledgerPath
			}
			if err := os.Chmod(path, 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := NewManager(t.Context(), fc, func() time.Time { return now }); err == nil {
				t.Fatal("accepted shared state")
			}
		})
	}
}

func TestStorageDirectoriesProtectAccountingState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix directory modes")
	}
	for _, which := range []string{"linked state", "writable state", "writable root"} {
		t.Run(which, func(t *testing.T) {
			fc := budgetConfig(t, 1, 10)
			path := filepath.Join(fc.StateDir, "state")
			var err error
			switch which {
			case "linked state":
				err = os.Symlink(t.TempDir(), path)
			case "writable state":
				if err = os.Mkdir(path, 0700); err == nil {
					err = os.Chmod(path, 0770)
				}
			case "writable root":
				err = os.Chmod(fc.StateDir, 0770)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := NewManager(t.Context(), fc, nil); err == nil {
				t.Error("started with unprotected accounting storage")
			}
		})
	}
}
