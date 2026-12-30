package policy

import (
	"fmt"
	"math"
	"net/http"
	"time"
)

// Keyless is who a request without a client key counts for, in the counters and in the
// request records. Configuration never accepts a space in a client's name, so no client can
// share it, as one could with a plain word like "anonymous".
const Keyless = "no key"

// Lease represents one logical turn, including any refreshes or internal retries.
// Its state, like the counters it owns, is protected by mgr.mu.
type Lease struct {
	*leaseState // All copies of the handle share a single settlement.
}

type leaseState struct {
	mgr             *Manager
	clientName      string
	identity        *Client
	anonymous       bool
	interactive     bool
	day             string
	reservedTokens  int64
	maxOutputTokens int
	preserve        bool
	settled         bool
}

func accountingUnavailable() *RefusalError {
	return &RefusalError{
		HTTPStatus: http.StatusServiceUnavailable,
		Reason:     "maintenance",
		Type:       "accounting_unavailable",
		Message:    "Resource accounting is unavailable. Retry shortly.",
	}
}

func (m *Manager) checkAvailabilityLocked() *RefusalError {
	if m.draining.Load() {
		return &RefusalError{
			HTTPStatus: http.StatusServiceUnavailable,
			Reason:     "maintenance",
			Type:       "maintenance_drain",
			Message:    "Conduit is draining active requests for maintenance. Retry shortly.",
		}
	}
	m.recoverLedgerLocked()
	if m.ledgerErr != nil || m.ledgerGen >= math.MaxInt64 {
		return accountingUnavailable()
	}
	now := m.nowFn() // Recovery can take a while, even past midnight.
	if m.clockBehindLocked(now) {
		refusal := accountingUnavailable()
		refusal.Message = fmt.Sprintf("The clock where Conduit runs is behind %s, the last day it counted, so daily budgets cannot be checked. Correct that clock.", m.ledger.Day)
		return refusal
	}
	m.rolloverDayLocked(now)
	return nil
}

// checkLimitsLocked counts a new admission once. A dispatch check already
// owns its slot, daily request, and hold, so equality is permitted there.
func (m *Manager) checkLimitsLocked(client *Client, counter ClientCounter, reserve int64, admitted bool) *RefusalError {
	over := func(used, limit int) bool {
		return limit > 0 && (used > limit || (!admitted && used == limit))
	}
	if over(m.activeTotal, m.maxConcurrent) {
		return &RefusalError{
			HTTPStatus: http.StatusTooManyRequests,
			Reason:     "concurrency",
			Type:       "concurrency_limit",
			Message:    "Gateway concurrency ceiling reached.",
		}
	}
	if client == nil {
		return nil
	}
	if !client.Interactive && m.interactiveReserved > 0 {
		slots := m.maxConcurrent - m.interactiveReserved
		if slots <= 0 || over(m.activeTotal-m.activeInteractive, slots) {
			return &RefusalError{
				HTTPStatus: http.StatusTooManyRequests,
				Reason:     "concurrency",
				Type:       "interactive_slots_reserved",
				Message:    "Remaining concurrency slots are reserved for interactive clients.",
			}
		}
	}
	if over(counter.Active, client.MaxConcurrent) {
		return &RefusalError{
			HTTPStatus: http.StatusTooManyRequests,
			Reason:     "concurrency",
			Type:       "client_concurrency_limit",
			Message:    fmt.Sprintf("Concurrency limit reached for client %q.", client.Name),
		}
	}
	if over(counter.Requests, client.RequestsPerDay) {
		return &RefusalError{
			HTTPStatus: http.StatusTooManyRequests,
			Reason:     "requests",
			Type:       "daily_request_budget",
			Message:    fmt.Sprintf("Daily UTC request budget exhausted for client %q.", client.Name),
		}
	}
	if budget := client.TokensPerDay; budget > 0 {
		// Subtract only after establishing each operand fits. Neither an
		// overflowing estimate nor a zero hold may bypass a live token cap.
		remaining := budget - counter.Tokens
		if reserve <= 0 || counter.ReservedTokens > remaining || (!admitted && reserve > remaining-counter.ReservedTokens) {
			return &RefusalError{
				HTTPStatus: http.StatusTooManyRequests,
				Reason:     "tokens",
				Type:       "daily_token_budget",
				Message:    fmt.Sprintf("Daily UTC token budget exhausted for client %q.", client.Name),
			}
		}
	}
	return nil
}

func clientUnavailable() *RefusalError {
	return &RefusalError{
		HTTPStatus: http.StatusForbidden,
		Reason:     "policy",
		Type:       "client_unavailable",
		Message:    "Client policy is no longer available.",
	}
}

// Admit reserves one request, one concurrency slot and (for token-limited
// clients) a positive token estimate before any upstream work can start.
func (m *Manager) Admit(client *Client, reserveTokens int64) (*Lease, *RefusalError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if refusal := m.checkAvailabilityLocked(); refusal != nil {
		return nil, refusal
	}
	now := m.nowFn()

	if client == nil && !m.AllowsAnonymous() {
		return nil, clientUnavailable()
	}
	l := &Lease{&leaseState{
		mgr: m, clientName: Keyless, anonymous: client == nil, interactive: true, day: m.ledger.Day,
	}}
	if client != nil {
		l.clientName = client.Name
		l.identity = client
		l.maxOutputTokens = client.MaxOutputTokens
		l.preserve = client.Credits == "preserve"
		client = m.clients[l.clientName]
		if !m.clientSnap.Load().sameIdentity(l.identity, client) {
			return nil, clientUnavailable()
		}
		l.interactive = client.Interactive
		if client.TokensPerDay > 0 {
			l.reservedTokens = reserveTokens
		}
	}
	counter := m.ledger.Clients[l.clientName]
	if refusal := m.checkLimitsLocked(client, counter, l.reservedTokens, false); refusal != nil {
		return nil, refusal
	}
	if counter.Requests == math.MaxInt {
		return nil, accountingUnavailable()
	}
	m.activeTotal++
	m.activeTotalAtomic.Store(int64(m.activeTotal))
	if l.interactive {
		m.activeInteractive++
	}
	counter.Active++
	counter.Requests++
	counter.ReservedTokens += l.reservedTokens
	m.ledger.Clients[l.clientName] = counter
	m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
	m.ledgerGen++

	if err := m.flushLedgerLocked(false); err != nil {
		// No lease escapes a failed group commit. Unwind only this turn,
		// leaving the other pending admissions to unwind their own holds.
		l.releaseLocked(m.nowFn(), 0, true)
		return nil, accountingUnavailable()
	}
	return l, nil
}

// Revalidate checks the public model and current policy before each dispatch.
// It does not change the outgoing model or charge a second request. The caller
// must still settle the lease if this check refuses a retry.
func (l *Lease) Revalidate(model string) *RefusalError {
	if l == nil || l.leaseState == nil {
		return accountingUnavailable()
	}
	m := l.mgr
	m.mu.Lock()
	defer m.mu.Unlock()
	if refusal := m.checkAvailabilityLocked(); refusal != nil {
		return refusal
	}
	if l.settled || l.day != m.ledger.Day {
		return &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "lease_expired",
			Message:    "This request no longer has a valid reservation.",
		}
	}
	if l.anonymous && !m.AllowsAnonymous() {
		return clientUnavailable()
	}
	var client *Client
	if !l.anonymous {
		client = m.clients[l.clientName]
		if !m.clientSnap.Load().sameIdentity(l.identity, client) {
			return clientUnavailable()
		}
		if _, refusal := client.ValidateModel(model); refusal != nil {
			return refusal
		}
		if client.Credits == "preserve" && !l.preserve {
			return &RefusalError{HTTPStatus: http.StatusForbidden, Reason: "policy", Type: "credits_policy_changed", Message: "The credit policy changed. Submit a new request."}
		}
		// A body prepared under a looser cap cannot safely be replayed.
		if limit := client.MaxOutputTokens; limit > 0 && (l.maxOutputTokens == 0 || limit < l.maxOutputTokens) {
			return &RefusalError{
				HTTPStatus: http.StatusForbidden,
				Reason:     "policy",
				Type:       "output_limit_changed",
				Message:    "The output token limit changed. Submit a new request.",
			}
		}
	}
	return m.checkLimitsLocked(client, m.ledger.Clients[l.clientName], l.reservedTokens, true)
}

// Settle releases a turn once. Only a successful, known usage total can refund
// the estimate. On failure or cancellation retain at least the reservation,
// including when partial usage already exceeds it. Pass nil for missing usage.
func (l *Lease) Settle(actualTokens *int64, succeeded bool) {
	if l == nil || l.leaseState == nil {
		return
	}
	m := l.mgr
	m.mu.Lock()
	defer m.mu.Unlock()
	if l.settled {
		return
	}
	charge := l.reservedTokens
	if actualTokens != nil && *actualTokens >= 0 && (succeeded || *actualTokens > charge) {
		charge = *actualTokens
	}
	l.releaseLocked(m.nowFn(), charge, false)
	// A failed write blocks dispatch and leaves the durable hold intact.
	// If that hold does not cover usage, try to save the overage through
	// the independent checkpoint path before returning.
	if err := m.flushLedgerLocked(false); err != nil && charge > l.reservedTokens {
		_ = m.flushLedgerLocked(true)
	}
}

func (l *Lease) releaseLocked(now time.Time, charge int64, rollback bool) {
	m := l.mgr
	l.settled = true
	m.activeTotal--
	m.activeTotalAtomic.Store(int64(m.activeTotal))
	if l.interactive {
		m.activeInteractive--
	}
	m.rolloverDayLocked(now)
	counter := m.ledger.Clients[l.clientName]
	counter.Active--
	if l.day == m.ledger.Day {
		counter.ReservedTokens -= l.reservedTokens
		counter.Tokens = addTokens(counter.Tokens, charge)
		if rollback {
			counter.Requests--
		}
	}
	m.ledger.Clients[l.clientName] = counter
	m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
	m.ledgerGen++
}

func addTokens(spent, charge int64) int64 {
	if charge > math.MaxInt64-spent {
		return math.MaxInt64
	}
	return spent + charge
}
