package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kylebegeman/conduit/internal/statefile"
)

type persistedLedger struct {
	LedgerSnapshot
	Seq      uint64 `json:"seq,omitempty"`
	Checksum string `json:"checksum,omitempty"`
}

// Keep the version-one fields readable by previous releases. The checksum
// covers the counters, day and sequence, including otherwise valid JSON edits.
func (p persistedLedger) checksum() (string, error) {
	p.Checksum = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func decodeLedger(raw []byte) (persistedLedger, error) {
	var p persistedLedger
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if p.Version != 1 || p.Clients == nil || p.RecoveredReservations < 0 || p.Seq > math.MaxInt64 {
		return p, errors.New("invalid ledger metadata")
	}
	if _, err := time.Parse(time.DateOnly, p.Day); err != nil {
		return p, errors.New("invalid ledger day")
	}
	if _, err := time.Parse(time.RFC3339, p.UpdatedAt); err != nil {
		return p, errors.New("invalid ledger timestamp")
	}
	for _, c := range p.Clients {
		if c.Requests < 0 || c.Tokens < 0 || c.Active < 0 || c.ReservedTokens < 0 ||
			(c.ReservedTokens > 0 && c.Active == 0) {
			return p, errors.New("invalid client counters")
		}
	}
	if p.Checksum != "" {
		want, err := p.checksum()
		if err != nil || p.Checksum != want {
			return p, errors.New("ledger checksum mismatch")
		}
	} else {
		// Older writers emitted every counter, even zeroes, in canonical Go
		// field order. Do not silently replace missing or null fields with 0.
		var compact bytes.Buffer
		canonical, err := json.Marshal(p)
		if err != nil || json.Compact(&compact, raw) != nil || !bytes.Equal(compact.Bytes(), canonical) {
			return p, errors.New("invalid legacy ledger record")
		}
	}
	return p, nil
}

// loadLedger runs only during construction. Missing files mean fresh state.
// An unreadable file or invalid committed record must never reset a budget.
func (m *Manager) loadLedger() error {
	var latest persistedLedger
	base, err := statefile.Read(m.ledgerPath, 0)
	if err == nil {
		latest, err = decodeLedger(base)
		if err != nil {
			return fmt.Errorf("checkpoint: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	journal, err := statefile.Read(m.ledgerJournalPath, 0)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	repairTail := false
	if err == nil {
		if len(journal) == 0 {
			return errors.New("empty accounting journal")
		}
		var previous uint64
		for len(journal) > 0 {
			line, rest, complete := bytes.Cut(journal, []byte{'\n'})
			journal = rest
			entry, err := decodeLedger(line)
			if err != nil {
				// A power loss can interrupt the final append. Only tolerate an
				// incomplete JSON value after a known-good snapshot, and remove
				// that suffix before any new data can be appended.
				if !complete && latest.Clients != nil && bytes.HasPrefix(line, []byte(`{"version":1,`)) &&
					errors.Is(json.NewDecoder(bytes.NewReader(line)).Decode(new(json.RawMessage)), io.ErrUnexpectedEOF) {
					repairTail = true
					break
				}
				return fmt.Errorf("journal record %d: %w", m.ledgerJCount+1, err)
			}
			if entry.Seq <= previous {
				return errors.New("out-of-order accounting journal")
			}
			previous = entry.Seq
			m.ledgerJCount++
			if entry.Seq > latest.Seq {
				latest = entry
			}
			repairTail = !complete
		}
	}
	if latest.Clients == nil {
		return nil
	}
	if latest.Day > m.ledger.Day {
		return errors.New("accounting ledger is ahead of the current UTC day")
	}
	m.ledgerGen = latest.Seq
	m.ledgerPersisted = latest.Seq

	recovered := false
	if latest.Day < m.ledger.Day {
		// A subsequent Flush can checkpoint the new day even if no request
		// has been admitted since startup.
		m.ledger.UpdatedAt = m.formatUpdatedAtLocked(m.nowFn())
		m.ledgerGen++
	} else {
		m.ledger = latest.LedgerSnapshot
		for name, c := range m.ledger.Clients {
			if c.Active == 0 {
				continue
			}
			if c.Active > math.MaxInt-m.ledger.RecoveredReservations {
				return errors.New("invalid recovered reservation count")
			}
			m.ledger.RecoveredReservations += c.Active
			c.Tokens = addTokens(c.Tokens, c.ReservedTokens)
			c.Active, c.ReservedTokens = 0, 0
			m.ledger.Clients[name] = c
			recovered = true
		}
		for name := range m.clients {
			if _, ok := m.ledger.Clients[name]; !ok {
				m.ledger.Clients[name] = ClientCounter{}
			}
		}
	}
	if recovered || repairTail {
		m.ledger.UpdatedAt = m.formatUpdatedAtLocked(m.nowFn())
		m.ledgerGen++
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.flushLedgerLocked(true)
	}
	return nil
}

// Flush checkpoints pending journal entries. A failed flush leaves the journal
// intact and blocks dispatch until a checkpoint succeeds.
func (m *Manager) Flush() {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = m.flushLedgerLocked(true)
}

// flushLedgerLocked groups concurrent mutations into a single durable snapshot.
// Called with mu held, it drops the lock during I/O. Only the writer can advance
// ledgerPersisted. After a failure only a full checkpoint may resume writes,
// since a failed append may have left a partial record.
func (m *Manager) flushLedgerLocked(checkpoint bool) error {
	if m.ledgerPath == "" {
		return nil
	}
	const compactEvery = 128
	target := m.ledgerGen
	for m.ledgerFlushing {
		if !checkpoint && m.ledgerPersisted >= target {
			return m.ledgerErr
		}
		m.ledgerFlushCond.Wait()
	}
	if !checkpoint && m.ledgerErr != nil {
		return m.ledgerErr
	}
	if m.ledgerPersisted >= target && (!checkpoint || (m.ledgerJCount == 0 && m.ledgerErr == nil)) {
		return nil
	}

	m.ledgerFlushing = true
	entry := persistedLedger{LedgerSnapshot: m.copyLedgerLocked(), Seq: m.ledgerGen}
	compact := checkpoint || m.ledgerJCount >= compactEvery-1
	create := m.ledgerJCount == 0
	m.mu.Unlock()

	err := m.writeLedger(entry, compact, create)

	m.mu.Lock()
	m.ledgerFlushing = false
	m.ledgerFlushCond.Broadcast()
	m.ledgerErr = err
	if err == nil {
		m.ledgerPersisted = entry.Seq
		if compact {
			m.ledgerJCount = 0
		} else {
			m.ledgerJCount++
		}
	}
	return err
}

func (m *Manager) writeLedger(entry persistedLedger, checkpoint, create bool) error {
	checksum, err := entry.checksum()
	if err != nil {
		return err
	}
	entry.Checksum = checksum
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if !checkpoint {
		var f *os.File
		if create {
			f, err = os.OpenFile(m.ledgerJournalPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, 0o600)
		} else {
			f, err = statefile.Append(m.ledgerJournalPath)
		}
		if err != nil {
			return err
		}
		if err := writeSyncClose(f, append(data, '\n')); err != nil {
			return err
		}
		if create {
			return syncDirectory(filepath.Dir(m.ledgerJournalPath))
		}
		return nil
	}

	// Persist the replacement and its directory entry before retiring the
	// journal. A crash between these steps is resolved by the sequence number.
	dir := filepath.Dir(m.ledgerPath)
	f, err := os.CreateTemp(dir, ".ledger-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := writeSyncClose(f, data); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), m.ledgerPath); err != nil {
		return err
	}
	if err := syncDirectory(dir); err != nil {
		return err
	}
	if err := os.Remove(m.ledgerJournalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDirectory(dir)
}

func writeSyncClose(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func syncDirectory(dir string) error {
	// Windows has no directory fsync via os.File. File data is synced on
	// every platform before a journal append or rename is acknowledged.
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
