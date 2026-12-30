package pool

import (
	"slices"
	"strings"
	"time"
)

// A reset passing is not evidence of a refill. A fresh provider response is
// needed before the previous cycle can be used for routing again.
func resetPassed(reset *int64, nowMs int64) bool {
	return reset != nil && *reset <= nowMs
}

func expiredUsage(u *Usage, nowMs int64) bool {
	if u == nil {
		return true
	}
	if u.Provider == ProviderAntigravity {
		// Each Gemini model can reset independently.
		for _, s := range u.Scoped {
			if !resetPassed(s.ResetsAt, nowMs) {
				return false
			}
		}
		return true
	}
	if u.Provider == ProviderXAI {
		if len(u.Windows) != 1 {
			return true
		}
		w := u.Windows[0]
		return w.StartsAt != nil && *w.StartsAt > nowMs || w.ResetsAt == nil || resetPassed(w.ResetsAt, nowMs)
	}
	return u.Session != nil && resetPassed(u.Session.ResetsAt, nowMs) ||
		u.Weekly != nil && resetPassed(u.Weekly.ResetsAt, nowMs)
}

// nextReset is the first window of this reading to end after a moment, over every model.
func nextReset(u *Usage, afterMs int64) *int64 {
	if u == nil {
		return nil
	}
	var next *int64
	add := func(reset *int64) {
		if reset != nil && *reset > afterMs {
			next = earlierReset(next, reset)
		}
	}
	for _, w := range []*UsageWindow{u.Session, u.Weekly} {
		if w != nil {
			add(w.ResetsAt)
		}
	}
	for i := range u.Windows {
		add(u.Windows[i].ResetsAt)
	}
	for i := range u.Scoped {
		add(u.Scoped[i].ResetsAt)
	}
	return next
}

func freshReading(at *time.Time, now time.Time) bool {
	return at != nil && !at.After(now) && now.Sub(*at) <= StaleUsageMaxAge
}

func earlierReset(a, b *int64) *int64 {
	if a == nil || b != nil && *b < *a {
		return b
	}
	return a
}

// Keep the reset belonging to the most-used bucket when collapsing several
// families for the single session/weekly history fields.
func sharedWindow(u *Usage, kind string) *UsageWindow {
	if u == nil {
		return nil
	}
	if u.Provider != ProviderAntigravity && u.Provider != ProviderXAI {
		if kind == "session" {
			return u.Session
		}
		return u.Weekly
	}
	var worst *SubscriptionWindow
	for i := range u.Windows {
		w := &u.Windows[i]
		if w.Kind == kind && (worst == nil || w.UsedPercent > worst.UsedPercent) {
			worst = w
		}
	}
	if worst == nil {
		return nil
	}
	return &UsageWindow{UsedPercent: worst.UsedPercent, ResetsAt: worst.ResetsAt}
}

func matchesGeminiBucket(id, model string) bool {
	switch {
	case strings.HasPrefix(id, "gemini-argon-"):
		return strings.Contains(model, "-argon-")
	case strings.HasPrefix(id, "gemini-carbon-"):
		return strings.Contains(model, "-carbon-")
	default:
		return true
	}
}

// A shared allowance cannot grant an unsupported model. An exhausted bucket
// only restricts models in its own family, and contributes its own deadline.
func geminiAllowance(u *Usage, model string, nowMs int64) (bool, *int64) {
	if !geminiModel(model) || u.SupportedModels != nil && !slices.Contains(u.SupportedModels, model) {
		return false, nil
	}
	var reset *int64
	found := false
	for _, scope := range u.Scoped {
		if scope.Model == model {
			if !(scope.UsedPercent >= 0 && scope.UsedPercent < FullPercent) || resetPassed(scope.ResetsAt, nowMs) {
				return false, scope.ResetsAt
			}
			reset = scope.ResetsAt
			found = true
			break
		}
	}
	if !found {
		return false, nil
	}
	for _, w := range u.Windows {
		if w.Kind != "model" && matchesGeminiBucket(w.ID, model) {
			if w.UsedPercent >= FullPercent || resetPassed(w.ResetsAt, nowMs) {
				return false, w.ResetsAt
			}
			reset = earlierReset(reset, w.ResetsAt)
		}
	}
	return true, reset
}

func claudeScopeMatches(model, scope string) bool {
	norm := normalizeScopeToken(scope)
	return norm != "" && strings.Contains("-"+normalizeScopeToken(model)+"-", "-"+norm+"-")
}
