package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kylebegeman/conduit/internal/statefile"
)

// Whether requests can be counted, in the words health reports use. Conduit refuses every
// request in any state but the first.
const (
	AccountingOK          = "ok"
	AccountingUnsaved     = "unsaved"      // the last write to the state directory failed
	AccountingClockBehind = "clock_behind" // the clock is before the last day that was counted
)

const (
	// A failed write is tried again by the first request after ledgerRetryEvery, and every
	// ledgerRetryTick without one.
	ledgerRetryEvery = time.Second
	ledgerRetryTick  = 3 * time.Second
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
	source := m.ledgerPath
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
				latest, source = entry, m.ledgerJournalPath
			}
			repairTail = !complete
		}
	}
	if latest.Clients == nil {
		return nil
	}
	if latest.Day > m.ledger.Day {
		// A clock rollback must not grant another copy of a daily budget. Without one there
		// is nothing to protect, and requests count for the recorded day until it is over.
		if m.hasDailyLimitLocked() {
			return fmt.Errorf("%s has counts for %s, but this computer's clock says %s (UTC). Conduit does not start, because a client with a daily limit could get its budget a second time. If the clock is wrong, correct it. If it is right, move %s and %s out of %s and start again. The counts then start from zero",
				source, latest.Day, m.ledger.Day, filepath.Base(m.ledgerPath), filepath.Base(m.ledgerJournalPath), filepath.Dir(m.ledgerPath))
		}
		day, err := time.Parse(time.DateOnly, latest.Day)
		if err != nil {
			return err
		}
		m.ledgerDayNum = utcDayNumber(day)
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

// LogTo sets where the manager reports trouble with the saved counts. It says at once when
// they are from a day this computer's clock has not reached.
func (m *Manager) LogTo(log *slog.Logger) {
	m.mu.Lock()
	m.log = log
	today, day, dir := m.nowFn(), m.ledger.Day, filepath.Dir(m.ledgerPath)
	ahead := m.ledgerPath != "" && utcDayNumber(today) < m.ledgerDayNum
	m.mu.Unlock()
	if ahead {
		log.Warn(fmt.Sprintf("The saved request counts are for %s, but this computer's clock says %s (UTC). If the clock is wrong, correct it. If it is right, requests count for %s until that day is over. To count from zero instead, stop Conduit and move ledger.json and ledger.journal out of %s.",
			day, today.UTC().Format(time.DateOnly), day, dir), "path", m.ledgerPath)
	}
}

// Run tries again to save the counts for as long as they cannot be saved, so Conduit recovers
// even while no request comes in. It returns when ctx ends.
func (m *Manager) Run(ctx context.Context) {
	tick := time.NewTicker(ledgerRetryTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.mu.Lock()
			m.recoverLedgerLocked()
			m.mu.Unlock()
		}
	}
}

// AccountingState reports one of the Accounting constants.
func (m *Manager) AccountingState() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.ledgerErr != nil:
		return AccountingUnsaved
	case m.clockBehindLocked(m.nowFn()):
		return AccountingClockBehind
	}
	return AccountingOK
}

// clockBehindLocked reports a clock before the last day that was counted, while a client has a
// daily limit that it could give out twice.
func (m *Manager) clockBehindLocked(now time.Time) bool {
	return utcDayNumber(now) < m.ledgerDayNum && m.hasDailyLimitLocked()
}

func (m *Manager) hasDailyLimitLocked() bool {
	for _, client := range m.clients {
		if client.RequestsPerDay > 0 || client.TokensPerDay > 0 {
			return true
		}
	}
	return false
}

// recoverLedgerLocked tries a full checkpoint after a failed write, however many requests are
// waiting for one. Memory still holds every count, so one that succeeds makes the saved state
// right again. Called with mu held, it drops the lock during I/O.
func (m *Manager) recoverLedgerLocked() {
	for m.ledgerErr != nil && m.ledgerFlushing {
		m.ledgerFlushCond.Wait()
	}
	if m.ledgerErr == nil {
		return
	}
	if since := m.nowFn().Sub(m.ledgerFailedAt); since >= 0 && since < ledgerRetryEvery {
		return
	}
	_ = m.flushLedgerLocked(true)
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
	failing, log := m.ledgerErr != nil, m.log
	m.mu.Unlock()

	err := m.writeLedger(entry, compact, create)
	if err != nil && !failing {
		log.Error("cannot save the request counts, so new requests are refused. Conduit keeps trying", "path", m.ledgerPath, "err", err)
	} else if err == nil && failing {
		log.Info("the request counts are saved again, so requests are accepted", "path", m.ledgerPath)
	}

	m.mu.Lock()
	m.ledgerFlushing = false
	m.ledgerFlushCond.Broadcast()
	m.ledgerErr = err
	if err != nil {
		m.ledgerFailedAt = m.nowFn()
	} else {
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
		if err := m.writeRecord(f, append(data, '\n')); err != nil {
			if create {
				_ = os.Remove(m.ledgerJournalPath) // An empty journal would stop the next start.
			}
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
	if err := m.writeRecord(f, data); err != nil {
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

// writeRecord adds one record to f and closes it. Nothing in a record that failed was
// acknowledged, so it takes back what a full disk let through: a scrap could stop the next start.
func (m *Manager) writeRecord(f *os.File, data []byte) error {
	info, err := f.Stat()
	if err != nil {
		return errors.Join(err, f.Close())
	}
	if _, err = m.ledgerWrite(f, data); err == nil {
		err = f.Sync()
	}
	if err != nil && f.Truncate(info.Size()) != nil {
		// Windows cannot shorten a file through a handle opened for appending.
		_ = os.Truncate(f.Name(), info.Size())
	}
	return errors.Join(err, f.Close())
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
