package ops

import (
	"net/http"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// The legacy operational API is consumed outside the dashboard. Keep the
// availability projection independent of credential names and raw failures.
func (s *Server) compatPool(w http.ResponseWriter, r *http.Request, availability bool) {
	now := s.nowFn()
	var snap pool.PoolSnapshot
	if s.demo {
		snap = s.demoFor(r).Pool
	} else if s.pool != nil {
		snap = s.pool.Snapshot()
	}
	h := snap.Health
	health := map[string]any{"stale": !h.Enabled || h.Stale, "error": nil}
	if h.Error != "" || h.ConsecutiveFailures > 0 {
		health["error"] = "controller-pass-failed"
	}
	reply := map[string]any{"service": s.serviceName, "version": 1, "evaluatedAt": now.UTC().Format(time.RFC3339), "health": health}
	if availability {
		models := make([]map[string]any, 0)
		for _, m := range pool.ComputeAvailability(snap.Accounts, now) {
			models = append(models, map[string]any{"id": m.ID, "provider": m.Provider, "state": m.State, "reason": m.Reason, "reasonCode": m.ReasonCode, "resetAt": m.NextResetAt, "nextResetAt": m.NextResetAt, "eligibleCount": m.EligibleCount, "creditCount": m.CreditCount})
		}
		reply["models"] = models
	} else {
		accounts := make([]map[string]any, 0, len(snap.Accounts))
		for _, a := range snap.Accounts {
			var at time.Time
			if a.UsageAt != nil {
				at, _ = time.Parse(time.RFC3339, *a.UsageAt)
			}
			stale := a.Stale || a.Usage == nil || at.IsZero() || now.Sub(at) > pool.StaleUsageMaxAge || at.After(now)
			failed := a.Error != "" || a.CheckError != ""
			reading := map[string]any{"id": a.ID, "email": a.Email, "provider": a.Provider, "usage": a.Usage, "usageAt": a.UsageAt, "stale": stale, "reused": a.Reused && failed, "resetCredits": a.ResetCredits}
			if failed {
				reading["error"] = "usage-unavailable"
			}
			accounts = append(accounts, reading)
		}
		reply["accounts"] = accounts
	}
	writeJSONCompressed(w, r, http.StatusOK, reply)
}
