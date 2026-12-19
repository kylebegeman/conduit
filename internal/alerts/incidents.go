package alerts

import (
	"crypto/rand"
	"slices"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func clockTime(s string) bool {
	_, err := time.Parse("15:04", s)
	return err == nil && len(s) == 5
}

// Use the gateway's local civil time, including overnight ranges and DST.
// Quiet hours affect outbound delivery only. Events still appear in history.
func (r Rule) quiet(now time.Time) bool {
	if r.QuietStart == "" {
		return false
	}
	at := now.Local().Format("15:04")
	if r.QuietStart < r.QuietEnd {
		return at >= r.QuietStart && at < r.QuietEnd
	}
	return at >= r.QuietStart || at < r.QuietEnd
}

func (d Delivery) pending() bool { return d.Status == "pending" || d.Status == "retrying" }

// Conditions are per subject. A pin moving to another account cannot resolve
// the previous account's incident or inherit its cooldown.
func subject(ruleID, provider, account string) string {
	return ruleID + "\x00" + provider + "\x00" + account
}

func (s *state) replaceConfig(c Config) {
	kept := map[string]Rule{}
	for _, r := range c.Rules {
		if !r.Enabled {
			continue
		}
		for _, old := range s.Rules {
			if old.Enabled && old.ID == r.ID && old.Kind == r.Kind && old.Threshold == r.Threshold &&
				old.Provider == r.Provider && old.Pinned == r.Pinned && old.Account == r.Account {
				kept[r.ID] = r
				break
			}
		}
	}
	for key, i := range s.Incidents {
		if _, ok := kept[i.Event.RuleID]; !ok {
			delete(s.Incidents, key)
		}
	}
	for j, e := range s.History {
		r, ok := kept[e.RuleID]
		for k, d := range e.Deliveries {
			if !d.pending() {
				continue
			}
			keep := ok && (e.Phase != "recovered" || r.Recovery)
			if d.WebhookID == "" {
				keep = keep && r.Desktop
			} else {
				prev, h := findHook(s.Webhooks, d.WebhookID), findHook(c.Webhooks, d.WebhookID)
				keep = (e.Phase == "test" || keep && slices.Contains(r.Webhooks, d.WebhookID)) &&
					h.ID != "" && prev.URL == h.URL && prev.Secret == h.Secret
			}
			if !keep {
				s.cancel(j, k)
			}
		}
	}
	s.Config = c
}

func (s *state) updateDelivery(j, k int, d Delivery) {
	e := &s.History[j]
	e.Deliveries = slices.Clone(e.Deliveries)
	e.Deliveries[k] = d
	key := subject(e.RuleID, e.Provider, e.Account)
	if i, ok := s.Incidents[key]; ok && i.Event.ID == e.ID {
		i.Event.Deliveries = e.Deliveries
		s.Incidents[key] = i
	}
}

func (s *state) cancel(j, k int) {
	d := s.History[j].Deliveries[k]
	d.Status = "canceled"
	d.NextAttemptAt = nil
	s.updateDelivery(j, k, d)
}

func (s *state) cancelEvent(id string) {
	for j, e := range s.History {
		if e.ID == id {
			for k, d := range e.Deliveries {
				if d.pending() {
					s.cancel(j, k)
				}
			}
			break
		}
	}
}

func (s *state) record(r Rule, o Observation, phase string, now time.Time, simulated bool) Event {
	e := Event{ID: rand.Text(), At: now.UTC(), RuleID: r.ID, Name: r.Name, Kind: r.Kind, Phase: phase, Provider: o.Provider, Account: o.Account, Value: o.Value, Threshold: r.Threshold, Deliveries: []Delivery{}}
	switch phase {
	case "firing":
		e.IncidentID = e.ID
	case "recovered":
		e.IncidentID = s.Incidents[subject(r.ID, o.Provider, o.Account)].Event.ID
	}
	status := "pending"
	if r.quiet(now) {
		status = "muted"
	} else if simulated {
		status = "simulated"
	}
	if phase != "recovered" || r.Recovery {
		if r.Desktop {
			e.Deliveries = append(e.Deliveries, Delivery{Destination: "Desktop", Status: status})
		}
		for _, id := range r.Webhooks {
			h := findHook(s.Webhooks, id)
			e.Deliveries = append(e.Deliveries, Delivery{Destination: h.Name, WebhookID: id, Status: status})
		}
	}
	// Preserve pending work ahead of completed records when the ring fills.
	if len(s.History) >= historyLimit {
		drop := len(s.History) - 1
		for j := drop; j >= 0; j-- {
			if !slices.ContainsFunc(s.History[j].Deliveries, Delivery.pending) {
				drop = j
				break
			}
		}
		s.cancelEvent(s.History[drop].ID)
		s.History = slices.Delete(s.History, drop, drop+1)
	}
	s.History = slices.Insert(s.History, 0, e)
	return e
}

type evaluation struct {
	rule         Rule
	observations []Observation
}

func hasPendingRecovery(history []Event) bool {
	for _, e := range history {
		if e.Phase == "recovered" && slices.ContainsFunc(e.Deliveries, Delivery.pending) {
			return true
		}
	}
	return false
}

// Observe consumes only the cached pool, usage history and completed traffic.
// Unknown readings leave an open incident intact and cannot report recovery.
func (m *Manager) Observe(snap pool.PoolSnapshot, history []pool.HistoryPoint, traffic []telemetry.RequestRecord, now time.Time) error {
	m.mu.Lock()
	c := m.state.Config
	m.mu.Unlock()
	if len(c.Rules) == 0 {
		return nil
	}
	evalCtx := newEvalContext(snap, history, traffic, now)
	results := make([]evaluation, 0, len(c.Rules))
	totalObs := 0
	for _, r := range c.Rules {
		if r.Enabled {
			obs := evalCtx.evaluate(r)
			totalObs += len(obs)
			results = append(results, evaluation{r, obs})
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.Revision != m.state.Revision || len(results) == 0 {
		return nil
	}
	// A controller restart can temporarily expose an empty snapshot. Only a
	// completed healthy pass can remove subjects that are no longer in scope.
	healthy := snap.Health.Enabled && !snap.Health.Stale && snap.Health.Error == "" && snap.Health.ConsecutiveFailures == 0 && snap.UpdatedAt != ""
	hadPreexistingIncidents := len(m.state.Incidents) > 0
	hadPendingRecovery := hasPendingRecovery(m.state.History)
	needSeen := (healthy && hadPreexistingIncidents) || hadPendingRecovery
	var seen map[string]Observation
	if needSeen {
		seen = make(map[string]Observation, totalObs)
	}

	var next state
	cur := &m.state
	changed := false
	ensureCloned := func() {
		if !changed {
			next = m.state.clone()
			cur = &next
			changed = true
		}
	}

	for _, result := range results {
		r := result.rule
		for _, o := range result.observations {
			// Steady-state fast path: no preexisting incidents, inactive reading,
			// and no cleanup/recovery scan needs a subject key allocation.
			if !needSeen && len(cur.Incidents) == 0 && (!o.Known || !o.Active) {
				continue
			}
			key := subject(r.ID, o.Provider, o.Account)
			if needSeen {
				seen[key] = o
			}
			if !o.Known {
				continue
			}
			i, present := cur.Incidents[key]
			if i.Active && o.Active {
				continue
			}
			if i.Active {
				ensureCloned()
				if r.Kind != "reset_confirmed" {
					cur.cancelEvent(i.Event.ID)
					cur.record(r, o, "recovered", now, m.demo)
				}
				i.Active = false
				cur.Incidents[key] = i
			}
			if present && now.Before(i.Event.At.Add(time.Duration(r.CooldownMinutes)*time.Minute)) {
				continue
			}
			if o.Active {
				if !present && len(cur.Incidents) >= maxIncidents {
					continue
				}
				ensureCloned()
				event := cur.record(r, o, "firing", now, m.demo)
				cur.Incidents[key] = incident{Event: event, Active: true}
			} else if present {
				ensureCloned()
				delete(cur.Incidents, key)
			}
		}
	}
	// A delayed all-clear is misleading after a new breach, even during cooldown.
	if hadPendingRecovery {
		for _, e := range m.state.History {
			if e.Phase != "recovered" || !slices.ContainsFunc(e.Deliveries, Delivery.pending) {
				continue
			}
			o, ok := seen[subject(e.RuleID, e.Provider, e.Account)]
			if (!ok && healthy) || (o.Known && o.Active) {
				ensureCloned()
				cur.cancelEvent(e.ID)
			}
		}
	}
	if healthy && hadPreexistingIncidents {
		for key, i := range m.state.Incidents {
			if _, ok := seen[key]; !ok {
				ensureCloned()
				cur.cancelEvent(i.Event.ID)
				delete(cur.Incidents, key)
			}
		}
	}
	if !changed {
		return nil
	}
	if err := m.commit(next); err != nil {
		return err
	}
	signal(m.wake)
	return nil
}
