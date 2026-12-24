package alerts

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/notify"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// accountMessages end a sentence that begins with "A Codex account": what is so, and what is
// so once it is over. A lock screen shows them, so no user-entered names, balances, model
// identifiers or raw provider responses may appear, only the provider's own name.
var accountMessages = map[string][2]string{
	"low_credits":         {" is low on credits.", " is no longer low on credits."},
	"depletion":           {" will run out of credits soon at this pace.", " is no longer about to run out of credits."},
	"weekly_usage":        {" has used its week up to your alert level.", " is back below your alert level for its week."},
	"session_usage":       {" has used its 5-hour window up to your alert level.", " is back below your alert level for its 5-hour window."},
	"reset_available":     {" has a banked reset you could use.", " has no banked reset left."},
	"reset_expiring":      {" has a banked reset that expires soon.", " no longer has a banked reset that expires soon."},
	"reset_confirmed":     {"'s week was reset.", "'s week was reset."}, // Happens once. It is never over.
	"account_unavailable": {" cannot be used right now.", " can be used again."},
	"credit_spend":        {" is spending credits.", " is no longer spending credits."},
}

// desktopMessage is empty for a kind that is never shown on this computer.
func desktopMessage(e Event) string {
	provider := pool.Provider(e.Provider)
	messages := [2]string{}
	switch e.Kind {
	case "pool_exhausted":
		messages = [2]string{notify.NobodyLeft(provider), notify.RunningAgain(provider)}
	case "stale_pool":
		messages = [2]string{notify.CannotCheck, notify.CanCheck}
	case "error_rate":
		messages = [2]string{"Too many requests are failing.", "Requests are no longer failing too often."}
	default:
		if ends, ok := accountMessages[e.Kind]; ok {
			account := notify.Account(provider)
			messages = [2]string{account + ends[0], account + ends[1]}
		}
	}
	if e.Phase == "recovered" {
		return messages[1]
	}
	return messages[0]
}

// An explicit allowlist keeps local account IDs, rule names, destinations,
// access tokens and request metadata out of webhook payloads.
func payload(e Event) []byte {
	body, _ := json.Marshal(struct {
		Version    int       `json:"version"`
		IncidentID string    `json:"incidentId,omitempty"`
		ID         string    `json:"id"`
		At         time.Time `json:"at"`
		RuleID     string    `json:"ruleId,omitempty"`
		Kind       string    `json:"kind"`
		Phase      string    `json:"phase"`
		Provider   string    `json:"provider,omitempty"`
		Threshold  float64   `json:"threshold,omitempty"`
		Value      *float64  `json:"value,omitempty"`
	}{
		Version: 1, IncidentID: e.IncidentID, ID: e.ID, At: e.At, RuleID: e.RuleID,
		Kind: e.Kind, Phase: e.Phase, Provider: e.Provider, Threshold: e.Threshold, Value: e.Value,
	})
	return body
}

type job struct {
	event Event
	hook  Webhook // empty ID is the desktop
	muted bool
}
type result struct {
	id         string
	hookID     string
	code       int
	success    bool
	muted      bool
	retry      bool
	retryAfter time.Duration
}

func (j job) send(ctx context.Context, transport http.RoundTripper) result {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r := result{id: j.event.ID, hookID: j.hook.ID}
	if j.hook.ID == "" {
		r.success = notify.SendDesktop(ctx, desktopMessage(j.event)) == nil
		r.retry = !r.success
	} else {
		status, retry, delay, err := postWebhook(ctx, transport, j.hook.URL, j.hook.Secret, j.event.ID, payload(j.event), time.Now())
		r.code, r.retry, r.retryAfter, r.success = status, retry, delay, err == nil
	}
	return r
}

const deliveryTTL = 30 * time.Minute

// One in-flight attempt per destination. The history doubles as the bounded
// retry queue, so a restart cannot silently discard scheduled attempts.
func (m *Manager) nextJob(now time.Time, busy map[string]bool) (job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.demo {
		return job{}, false
	}
	for j := len(m.state.History) - 1; j >= 0; j-- {
		e := m.state.History[j]
		for _, d := range e.Deliveries {
			if !d.pending() || busy[d.WebhookID] || d.NextAttemptAt != nil && d.NextAttemptAt.After(now) {
				continue
			}
			h := findHook(m.state.Webhooks, d.WebhookID)
			if h.ID != d.WebhookID {
				continue
			}
			for _, r := range m.state.Rules {
				if r.ID == e.RuleID && r.quiet(now) {
					return job{event: e, hook: h, muted: true}, true
				}
			}
			return job{event: e, hook: h}, true
		}
	}
	return job{}, false
}

func (m *Manager) finish(r result, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for j, e := range m.state.History {
		if e.ID != r.id {
			continue
		}
		for k, d := range e.Deliveries {
			if d.WebhookID != r.hookID || !d.pending() {
				continue
			}
			d.Attempts++
			d.HTTPStatus = r.code
			d.NextAttemptAt = nil
			d.Status = "failed"
			delays := [...]time.Duration{15 * time.Second, time.Minute, 5 * time.Minute}
			if r.muted {
				d.Attempts--
				d.Status = "muted"
			} else if r.success {
				d.Status = "delivered"
			} else if r.retry && d.Attempts <= len(delays) {
				at := now.UTC().Add(max(delays[d.Attempts-1], r.retryAfter))
				if at.Before(e.At.Add(deliveryTTL)) {
					d.Status = "retrying"
					d.NextAttemptAt = &at
				}
			}
			next := m.state.clone()
			next.updateDelivery(j, k, d)
			return m.commit(next)
		}
	}
	return nil // Canceled, changed or evicted while an attempt was in flight.
}

func (m *Manager) poll(ctrl *pool.Controller, tel *telemetry.Store) error {
	m.mu.Lock()
	rules := m.state.Rules
	m.mu.Unlock()
	var enabled, needTraffic, needHistory bool
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		enabled = true
		switch r.Kind {
		case "credit_spend", "depletion", "reset_confirmed":
			needHistory = true
		case "error_rate":
			needTraffic = true
		}
	}
	if !enabled {
		return nil
	}
	var snap pool.PoolSnapshot
	var history []pool.HistoryPoint
	var traffic []telemetry.RequestRecord
	if ctrl != nil {
		snap = ctrl.Snapshot()
		if needHistory {
			history = ctrl.History("", 1)
		}
	}
	if needTraffic && tel != nil {
		traffic = tel.Records()
	}
	return m.Observe(snap, history, traffic, time.Now())
}

// Run is shared by all control listeners. A slow receiver never blocks
// inference, rule evaluation, or delivery to another destination.
func (m *Manager) Run(ctx context.Context, ctrl *pool.Controller, tel *telemetry.Store, logger *slog.Logger) {
	if m.demo {
		return
	}
	const concurrency = 4
	poll := time.NewTicker(15 * time.Second)
	defer poll.Stop()
	retry := time.NewTicker(5 * time.Second)
	defer retry.Stop()
	completed := make(chan result, concurrency)
	busy := map[string]bool{}
	var workers sync.WaitGroup
	defer workers.Wait()
	signal(m.changed)
	var blockedUntil time.Time
	for ctx.Err() == nil {
		var err error
		select {
		case <-ctx.Done():
			return
		case <-m.changed:
			err = m.poll(ctrl, tel)
		case <-poll.C:
			err = m.poll(ctrl, tel)
		case <-retry.C:
		case <-m.wake:
		case r := <-completed:
			delete(busy, r.hookID)
			err = m.finish(r, time.Now())
		}
		if err != nil {
			logger.Warn("Alert state could not be saved. Retrying later.")
			blockedUntil = time.Now().Add(time.Minute)
		}
		for ctx.Err() == nil && len(busy) < concurrency && !time.Now().Before(blockedUntil) {
			j, ok := m.nextJob(time.Now(), busy)
			if !ok {
				break
			}
			busy[j.hook.ID] = true
			workers.Go(func() {
				var r result
				if j.muted || time.Since(j.event.At) > deliveryTTL {
					r = result{id: j.event.ID, hookID: j.hook.ID, muted: j.muted}
				} else {
					r = j.send(ctx, m.transport)
				}
				select {
				case completed <- r:
				case <-ctx.Done():
				}
			})
		}
	}
}
