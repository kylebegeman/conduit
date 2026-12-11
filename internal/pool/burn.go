package pool

import (
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
	"time"
)

// Priority bands (higher burns first; bands never overlap for up to 40 accounts).
const (
	priorityReady          = 100
	priorityUnknown        = 50
	prioritySessionLimited = 40
	priorityCredits        = -10
	priorityExhausted      = -100
	prioritySignedOut      = -200
)

// AccountInput is the pure input snapshot for burn-order ranking.
type AccountInput struct {
	Name          string
	DisplayName   string
	Provider      Provider
	Email         string
	Models        []string
	ModelsError   string
	Usage         *Usage
	UsageAt       *time.Time
	Error         string
	LoginRejected bool
}

// ClassifyState determines an account's operational routing band from its latest usage.
func ClassifyState(a AccountInput) AccountState {
	if a.LoginRejected {
		return StateSignedOut
	}
	if a.Usage == nil {
		return StateUnknown
	}
	u := a.Usage
	switch u.Provider {
	case ProviderAntigravity:
		if len(u.Scoped) == 0 {
			return StateUnknown
		}
		for _, sc := range u.Scoped {
			if sc.UsedPercent < FullPercent {
				return StateReady
			}
		}
		return StateExhausted
	case ProviderXAI:
		if len(u.Windows) == 0 {
			return StateUnknown
		}
		for _, w := range u.Windows {
			if w.UsedPercent < FullPercent {
				return StateReady
			}
		}
		return StateExhausted
	case ProviderClaude:
		if isFull(u.Weekly) {
			return StateExhausted
		}
		if isFull(u.Session) {
			return StateSessionLimited
		}
		return StateReady
	case ProviderCodex:
		if isFull(u.Weekly) || (u.LimitReached && !isFull(u.Session)) {
			if canSpendCodexCredits(u.Credits) {
				return StateCredits
			}
			return StateExhausted
		}
		if isFull(u.Session) || u.LimitReached {
			return StateSessionLimited
		}
		return StateReady
	default:
		return StateUnknown
	}
}

func isFull(w *UsageWindow) bool {
	return w != nil && w.UsedPercent >= FullPercent
}

func canSpendCodexCredits(c *CreditInfo) bool {
	if c == nil || c.OverageLimitReached {
		return false
	}
	if c.Unlimited {
		return true
	}
	if !c.HasCredits {
		return false
	}
	if c.Balance != nil && *c.Balance <= 0 {
		return false
	}
	return true
}

// Decide computes burn-order priorities and model exclusions across all pooled
// accounts, grouped independently by provider.
func Decide(accounts []AccountInput, settings PolicySettings, now time.Time) []Decision {
	nowMs := now.UnixMilli()
	byProvider := make(map[Provider][]AccountInput)
	var providers []Provider
	for _, a := range accounts {
		if _, ok := byProvider[a.Provider]; !ok {
			providers = append(providers, a.Provider)
		}
		byProvider[a.Provider] = append(byProvider[a.Provider], a)
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i] < providers[j] })

	byName := make(map[string]AccountInput, len(accounts))
	for _, a := range accounts {
		byName[a.Name] = a
	}

	var out []Decision
	for _, prov := range providers {
		group := byProvider[prov]
		filter := func(state AccountState) []AccountInput {
			var res []AccountInput
			for _, a := range group {
				if ClassifyState(a) == state {
					res = append(res, a)
				}
			}
			return res
		}

		// 1. READY: spend weekly allowance expiring soonest first, keeping accounts
		// whose 5-hour window is >= 90% behind accounts with headroom to avoid
		// mid-thread prompt-cache rewrites.
		ready := filter(StateReady)
		sort.Slice(ready, func(i, j int) bool {
			ni, nj := boolRank(isSessionNearlyFull(ready[i])), boolRank(isSessionNearlyFull(ready[j]))
			if ni != nj {
				return ni < nj
			}
			ri, rj := primaryResetMs(ready[i]), primaryResetMs(ready[j])
			if ri != rj {
				return ri < rj
			}
			return ready[i].Name < ready[j].Name
		})
		for idx, a := range ready {
			prefix := ""
			if sw := sessionWindow(a); sw != nil && sw.UsedPercent >= SessionNearlyFull {
				prefix = fmt.Sprintf("5-hour window %d%% used, %s; ", int(math.Floor(sw.UsedPercent)), formatResetDelta(sessionResetMs(a), nowMs))
			}
			label := "allowance"
			if a.Provider == ProviderClaude || a.Provider == ProviderCodex {
				label = "weekly"
			}
			reason := fmt.Sprintf("%s%s %s", prefix, label, formatResetDelta(primaryResetMs(a), nowMs))
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateReady,
				Priority:       priorityReady - min(idx, 49),
				ExcludedModels: []string{},
				Reason:         reason,
			})
		}

		// 2. UNKNOWN: conservatively apply Codex credit allowlist restrictions.
		unknown := filter(StateUnknown)
		sort.Slice(unknown, func(i, j int) bool { return unknown[i].Name < unknown[j].Name })
		for _, a := range unknown {
			var excluded []string
			if a.Provider == ProviderCodex {
				excluded = CreditExclusions(effectiveCatalog(a), settings.CodexCreditModels)
			} else {
				excluded = []string{}
			}
			reason := a.Error
			if reason == "" {
				reason = "usage unavailable"
			}
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateUnknown,
				Priority:       priorityUnknown,
				ExcludedModels: excluded,
				Reason:         reason,
			})
		}

		// 3. SESSION-LIMITED: soonest 5-hour reset first.
		sessLim := filter(StateSessionLimited)
		sort.Slice(sessLim, func(i, j int) bool {
			ri, rj := sessionResetMs(sessLim[i]), sessionResetMs(sessLim[j])
			if ri != rj {
				return ri < rj
			}
			return sessLim[i].Name < sessLim[j].Name
		})
		for idx, a := range sessLim {
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateSessionLimited,
				Priority:       prioritySessionLimited - min(idx, 49),
				ExcludedModels: []string{},
				Reason:         fmt.Sprintf("5-hour window %s", formatResetDelta(sessionResetMs(a), nowMs)),
			})
		}

		// 4. CREDITS: largest balance first, restricted to configured Codex credit models.
		credits := filter(StateCredits)
		sort.Slice(credits, func(i, j int) bool {
			bi, bj := creditBalance(credits[i]), creditBalance(credits[j])
			if bi != bj {
				return bi > bj
			}
			return credits[i].Name < credits[j].Name
		})
		for idx, a := range credits {
			excluded := CreditExclusions(effectiveCatalog(a), settings.CodexCreditModels)
			allowedLabel := "none"
			if len(settings.CodexCreditModels) > 0 {
				allowedLabel = strings.Join(settings.CodexCreditModels, ", ")
			}
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateCredits,
				Priority:       priorityCredits - min(idx, 89),
				ExcludedModels: excluded,
				Reason:         fmt.Sprintf("on credits, models allowed: %s; weekly %s", allowedLabel, formatResetDelta(primaryResetMs(a), nowMs)),
			})
		}

		// 5. EXHAUSTED: soonest weekly reset first.
		exhausted := filter(StateExhausted)
		sort.Slice(exhausted, func(i, j int) bool {
			ri, rj := primaryResetMs(exhausted[i]), primaryResetMs(exhausted[j])
			if ri != rj {
				return ri < rj
			}
			return exhausted[i].Name < exhausted[j].Name
		})
		for _, a := range exhausted {
			label := "allowance"
			if a.Provider == ProviderClaude || a.Provider == ProviderCodex {
				label = "weekly"
			}
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateExhausted,
				Priority:       priorityExhausted,
				ExcludedModels: []string{},
				Reason:         fmt.Sprintf("%s %s", label, formatResetDelta(primaryResetMs(a), nowMs)),
			})
		}

		// 6. SIGNED-OUT: lowest priority, needs re-login.
		signedOut := filter(StateSignedOut)
		sort.Slice(signedOut, func(i, j int) bool { return signedOut[i].Name < signedOut[j].Name })
		for _, a := range signedOut {
			reason := a.Error
			if reason == "" {
				reason = "login rejected"
			}
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateSignedOut,
				Priority:       prioritySignedOut,
				ExcludedModels: []string{},
				Reason:         reason,
			})
		}
	}

	// Post-pass: provider-specific safety guards (Antigravity per-model quotas & Claude paid extra usage / scoped limits).
	for i := range out {
		d := &out[i]
		a := byName[d.Name]
		if a.Provider == ProviderAntigravity && d.State != StateSignedOut {
			applyAntigravityGuard(a, d)
		} else if a.Provider == ProviderClaude && d.State != StateSignedOut {
			applyClaudeGuard(a, d, settings, now)
		}
	}

	return out
}

func applyAntigravityGuard(a AccountInput, d *Decision) {
	if a.Usage == nil || a.Usage.Provider != ProviderAntigravity || len(a.Models) == 0 || a.ModelsError != "" {
		d.ExcludedModels = []string{"*"}
		d.Reason += "; Google model quota or catalog unconfirmed; routing blocked"
		return
	}
	supported := make(map[string]struct{})
	if len(a.Usage.SupportedModels) > 0 {
		for _, m := range a.Usage.SupportedModels {
			supported[m] = struct{}{}
		}
	} else {
		for _, sc := range a.Usage.Scoped {
			supported[sc.Model] = struct{}{}
		}
	}
	if len(supported) == 0 {
		d.ExcludedModels = []string{"*"}
		d.Reason += "; Google supported model list empty; routing blocked"
		return
	}
	exhausted := make(map[string]struct{})
	for _, sc := range a.Usage.Scoped {
		if sc.UsedPercent >= FullPercent {
			exhausted[sc.Model] = struct{}{}
		}
	}
	excluded := []string{}
	for _, m := range a.Models {
		_, isSup := supported[m]
		_, isExh := exhausted[m]
		if !isSup || isExh {
			excluded = append(excluded, m)
		}
	}
	sort.Strings(excluded)
	d.ExcludedModels = excluded
}

func applyClaudeGuard(a AccountInput, d *Decision, settings PolicySettings, now time.Time) {
	if settings.ClaudeRequireExtraUsageDisabled {
		fresh := a.Usage != nil && a.Error == "" && a.UsageAt != nil &&
			now.Sub(*a.UsageAt) <= StaleUsageMaxAge && a.UsageAt.Sub(now) <= FutureClockSkewMax
		if !fresh || a.Usage.ExtraUsageEnabled == nil || *a.Usage.ExtraUsageEnabled {
			state := "unconfirmed"
			if a.Usage != nil && a.Usage.ExtraUsageEnabled != nil && *a.Usage.ExtraUsageEnabled {
				state = "enabled"
			}
			d.ExcludedModels = []string{"*"}
			d.Reason += fmt.Sprintf("; Claude paid extra usage %s; routing blocked until confirmed disabled", state)
			return
		}
	}
	if a.Usage == nil || len(a.Usage.Scoped) == 0 {
		return
	}
	var exhaustedScopes []ScopedLimit
	for _, sc := range a.Usage.Scoped {
		if sc.UsedPercent >= FullPercent {
			exhaustedScopes = append(exhaustedScopes, sc)
		}
	}
	if len(exhaustedScopes) == 0 {
		return
	}
	if len(a.Models) == 0 || a.ModelsError != "" {
		d.ExcludedModels = []string{"*"}
		d.Reason += "; scoped allowance exhausted with unknown catalog"
		return
	}
	var excluded []string
	var scopeNames []string
	for _, sc := range exhaustedScopes {
		scopeNames = append(scopeNames, sc.Model)
	}
	for _, m := range a.Models {
		ml := "-" + normalizeScopeToken(m) + "-"
		for _, sc := range exhaustedScopes {
			norm := normalizeScopeToken(sc.Model)
			if norm != "" && strings.Contains(ml, "-"+norm+"-") {
				excluded = append(excluded, m)
				break
			}
		}
	}
	sort.Strings(excluded)
	d.ExcludedModels = excluded
	d.Reason += "; scoped allowance exhausted: " + strings.Join(scopeNames, ", ")
}

func normalizeScopeToken(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// CreditExclusions returns the models that a Codex account on credits (or with
// unknown usage) must exclude. Fail-closed: empty allowlist or unknown catalog
// excludes everything ("*").
func CreditExclusions(models []string, allowed []string) []string {
	if len(allowed) == 0 || len(models) == 0 {
		return []string{"*"}
	}
	for _, a := range allowed {
		if strings.TrimSpace(a) == "*" {
			return []string{}
		}
	}
	excluded := []string{}
	for _, m := range models {
		ml := strings.ToLower(m)
		matched := false
		for _, pat := range allowed {
			ok, err := path.Match(strings.ToLower(strings.TrimSpace(pat)), ml)
			if err == nil && ok {
				matched = true
				break
			}
		}
		if !matched {
			excluded = append(excluded, m)
		}
	}
	sort.Strings(excluded)
	return excluded
}

func effectiveCatalog(a AccountInput) []string {
	if a.ModelsError != "" {
		return nil
	}
	return a.Models
}

// ComputeAvailability derives pool-wide model eligibility and per-account
// explanations from cached AccountStatus readings (no network calls).
func ComputeAvailability(accounts []AccountStatus, now time.Time) []ModelAvailability {
	nowMs := now.UnixMilli()
	modelProviders := make(map[string]map[Provider]struct{})
	byProvider := make(map[Provider][]AccountStatus)

	for _, a := range accounts {
		byProvider[a.Provider] = append(byProvider[a.Provider], a)
		for _, m := range a.Models {
			if modelProviders[m] == nil {
				modelProviders[m] = make(map[Provider]struct{})
			}
			modelProviders[m][a.Provider] = struct{}{}
		}
	}

	var modelIDs []string
	for id := range modelProviders {
		modelIDs = append(modelIDs, id)
	}
	sort.Strings(modelIDs)

	results := make([]ModelAvailability, 0, len(modelIDs))
	for _, id := range modelIDs {
		provs := modelProviders[id]
		if len(provs) > 1 {
			results = append(results, ModelAvailability{
				ID:         id,
				State:      "unknown",
				ReasonCode: "provider-ambiguous",
				Reason:     "Model ID appears across multiple providers",
				Accounts:   []ModelAccountDecision{},
			})
			continue
		}
		var prov Provider
		for p := range provs {
			prov = p
		}
		accts := append([]AccountStatus(nil), byProvider[prov]...)
		sort.Slice(accts, func(i, j int) bool {
			if accts[i].Priority != accts[j].Priority {
				return accts[i].Priority > accts[j].Priority
			}
			return accts[i].Name < accts[j].Name
		})

		avail := ModelAvailability{
			ID:       id,
			Provider: prov,
			Accounts: make([]ModelAccountDecision, 0, len(accts)),
		}
		var readyCount, creditCount, unknownCount int
		var earliestReset *int64

		for _, a := range accts {
			dec := evaluateAccountForModel(a, id, nowMs)
			avail.Accounts = append(avail.Accounts, dec)
			if dec.Eligible {
				if dec.CreditOnly {
					creditCount++
				} else {
					readyCount++
					if avail.PrimaryAccount == "" {
						avail.PrimaryAccount = a.Name
					}
				}
			} else if dec.ReasonCode == "usage-reading-stale" || dec.ReasonCode == "usage-read-failed" || dec.ReasonCode == "route-unknown" {
				unknownCount++
			}
			if dec.ResetsAt != nil && *dec.ResetsAt > nowMs {
				if earliestReset == nil || *dec.ResetsAt < *earliestReset {
					v := *dec.ResetsAt
					earliestReset = &v
				}
			}
		}

		avail.EligibleCount = readyCount
		avail.CreditCount = creditCount
		avail.NextResetAt = earliestReset

		switch {
		case readyCount > 0:
			avail.State = "available"
			avail.ReasonCode = "ready"
			avail.Reason = fmt.Sprintf("%s can serve this model", countNoun(readyCount, "ready account"))
		case creditCount > 0:
			avail.State = "restricted"
			avail.ReasonCode = "credits"
			avail.Reason = fmt.Sprintf("Only %s can serve this model", countNoun(creditCount, "credit-backed account"))
			if avail.PrimaryAccount == "" {
				for _, d := range avail.Accounts {
					if d.Eligible {
						avail.PrimaryAccount = d.Account
						break
					}
				}
			}
		case unknownCount > 0:
			avail.State = "unknown"
			avail.ReasonCode = "usage-reading-stale"
			avail.Reason = "Account readings are missing or stale"
		default:
			avail.State = "unavailable"
			avail.ReasonCode = "allowance-exhausted"
			avail.Reason = "No account currently has allowance or permission for this model"
		}
		results = append(results, avail)
	}

	// Fill same-provider eligible alternatives for unavailable/restricted models.
	eligibleByProv := make(map[Provider][]string)
	for _, r := range results {
		if r.State == "available" {
			eligibleByProv[r.Provider] = append(eligibleByProv[r.Provider], r.ID)
		}
	}
	for i := range results {
		if results[i].State != "available" {
			for _, alt := range eligibleByProv[results[i].Provider] {
				if alt != results[i].ID {
					results[i].Alternatives = append(results[i].Alternatives, alt)
				}
			}
		}
	}

	return results
}

func evaluateAccountForModel(a AccountStatus, modelID string, nowMs int64) ModelAccountDecision {
	dec := ModelAccountDecision{
		Account:     a.Name,
		DisplayName: a.DisplayName,
		Provider:    a.Provider,
		State:       a.State,
		Priority:    a.Priority,
	}
	if a.UsageAt != nil {
		if t, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
			age := nowMs - t.UnixMilli()
			if age < 0 {
				age = 0
			}
			dec.ReadingAgeMs = &age
		}
	}

	// Check proxy cooldowns first.
	for _, cd := range a.Cooldowns {
		if cd.RetryAt > nowMs && (cd.Scope == "credential" || (cd.Scope == "model" && cd.Model == modelID)) {
			v := cd.RetryAt
			dec.ResetsAt = &v
			dec.ReasonCode = "proxy-cooldown"
			dec.Explanation = fmt.Sprintf("Proxy cooling down (%s)", cd.Reason)
			return dec
		}
	}

	if a.State == StateSignedOut {
		dec.ReasonCode = "login-required"
		dec.Explanation = "Account sign-in was rejected and needs reauthentication"
		return dec
	}
	if a.Stale {
		dec.ReasonCode = "usage-reading-stale"
		dec.Explanation = "Usage reading is stale"
		return dec
	}
	if a.Error != "" && a.Usage == nil {
		dec.ReasonCode = "usage-read-failed"
		dec.Explanation = a.Error
		return dec
	}

	if len(a.Models) > 0 {
		supported := false
		for _, m := range a.Models {
			if m == modelID {
				supported = true
				break
			}
		}
		if !supported {
			dec.ReasonCode = "model-unsupported"
			dec.Explanation = "Account does not expose this model"
			return dec
		}
	}

	// Check both current decision exclusions (including manual pauses/sidelines) and
	// last-applied upstream exclusions so neither a pending pause nor a failed
	// un-exclude patch can falsely mark a model eligible.
	isExcluded := func(list []string) bool {
		for _, ex := range list {
			if ex == "*" || ex == modelID {
				return true
			}
		}
		return false
	}
	excludedNow := isExcluded(a.ExcludedModels)
	excludedApplied := a.Applied != nil && isExcluded(a.Applied.ExcludedModels)
	if excludedNow || excludedApplied {
		dec.ReasonCode = "model-excluded"
		if excludedNow && a.Reason != "" {
			dec.Explanation = a.Reason
		} else {
			dec.Explanation = "Excluded by last applied upstream policy"
		}
		if a.Usage != nil && a.Usage.Weekly != nil && a.Usage.Weekly.ResetsAt != nil {
			v := *a.Usage.Weekly.ResetsAt
			dec.ResetsAt = &v
		}
		return dec
	}

	switch a.State {
	case StateReady:
		dec.Eligible = true
		dec.ReasonCode = "ready"
		dec.Explanation = a.Reason
	case StateCredits:
		dec.Eligible = true
		dec.CreditOnly = true
		dec.ReasonCode = "credits"
		dec.Explanation = a.Reason
		if a.Usage != nil && a.Usage.Weekly != nil && a.Usage.Weekly.ResetsAt != nil {
			v := *a.Usage.Weekly.ResetsAt
			dec.ResetsAt = &v
		}
	case StateSessionLimited:
		dec.ReasonCode = "session-limit"
		dec.Explanation = a.Reason
		if a.Usage != nil && a.Usage.Session != nil && a.Usage.Session.ResetsAt != nil {
			v := *a.Usage.Session.ResetsAt
			dec.ResetsAt = &v
		}
	case StateExhausted:
		dec.ReasonCode = "allowance-exhausted"
		dec.Explanation = a.Reason
		if a.Usage != nil && a.Usage.Weekly != nil && a.Usage.Weekly.ResetsAt != nil {
			v := *a.Usage.Weekly.ResetsAt
			dec.ResetsAt = &v
		}
	default:
		dec.ReasonCode = "route-unknown"
		dec.Explanation = a.Reason
	}
	return dec
}

// ComputeResetWindows finds "Use it or lose it" allowance windows with >= minRemaining%
// left resetting within leadMinutes.
func ComputeResetWindows(accounts []AccountStatus, settings PolicySettings, now time.Time) []ResetWindowNotice {
	nowMs := now.UnixMilli()
	leadMs := int64(settings.ResetWindowMinutes) * 60_000
	if leadMs <= 0 {
		leadMs = 120 * 60_000
	}
	minRem := float64(settings.ResetMinRemainingPercent)
	if minRem <= 0 {
		minRem = 20
	}

	out := []ResetWindowNotice{}
	check := func(a AccountStatus, winKind, label string, w *UsageWindow) {
		if w == nil || w.ResetsAt == nil {
			return
		}
		delta := *w.ResetsAt - nowMs
		if delta <= 0 || delta > leadMs {
			return
		}
		rem := math.Max(0, 100-w.UsedPercent)
		if rem < minRem {
			return
		}
		out = append(out, ResetWindowNotice{
			Account:          a.Name,
			DisplayName:      a.DisplayName,
			Provider:         a.Provider,
			Window:           winKind,
			Label:            label,
			RemainingPercent: math.Round(rem*10) / 10,
			UsedPercent:      math.Round(w.UsedPercent*10) / 10,
			ResetsAt:         *w.ResetsAt,
			MinutesUntil:     int(math.Ceil(float64(delta) / 60_000)),
		})
	}

	for _, a := range accounts {
		if a.Stale || a.Usage == nil || a.State == StateSignedOut {
			continue
		}
		check(a, "session", "Five-hour", a.Usage.Session)
		// Antigravity's Weekly summary is derived from its per-model Scoped quotas;
		// emit the individual scoped windows without double-counting a synthetic Weekly notice.
		if a.Provider != ProviderAntigravity || len(a.Usage.Scoped) == 0 {
			check(a, "weekly", "Weekly", a.Usage.Weekly)
		}
		for _, sc := range a.Usage.Scoped {
			w := UsageWindow{UsedPercent: sc.UsedPercent, ResetsAt: sc.ResetsAt}
			check(a, "scoped", sc.Model, &w)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ResetsAt != out[j].ResetsAt {
			return out[i].ResetsAt < out[j].ResetsAt
		}
		return out[i].RemainingPercent > out[j].RemainingPercent
	})
	return out
}

const neverReset = int64(math.MaxInt64)

func primaryResetMs(a AccountInput) int64 {
	if a.Usage == nil {
		return neverReset
	}
	if a.Usage.Weekly != nil && a.Usage.Weekly.ResetsAt != nil {
		return *a.Usage.Weekly.ResetsAt
	}
	best := neverReset
	for _, w := range a.Usage.Windows {
		if w.UsedPercent < FullPercent && w.ResetsAt != nil && *w.ResetsAt < best {
			best = *w.ResetsAt
		}
	}
	if best != neverReset {
		return best
	}
	for _, sc := range a.Usage.Scoped {
		if sc.ResetsAt != nil && *sc.ResetsAt < best {
			best = *sc.ResetsAt
		}
	}
	return best
}

func sessionWindow(a AccountInput) *UsageWindow {
	if a.Usage == nil {
		return nil
	}
	if a.Usage.Session != nil {
		return a.Usage.Session
	}
	var worst *UsageWindow
	for i := range a.Usage.Windows {
		w := a.Usage.Windows[i]
		if w.Kind == "session" {
			cand := &UsageWindow{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt}
			if worst == nil || cand.UsedPercent > worst.UsedPercent {
				worst = cand
			}
		}
	}
	return worst
}

func sessionResetMs(a AccountInput) int64 {
	if sw := sessionWindow(a); sw != nil && sw.ResetsAt != nil {
		return *sw.ResetsAt
	}
	return neverReset
}

func isSessionNearlyFull(a AccountInput) bool {
	sw := sessionWindow(a)
	return sw != nil && sw.UsedPercent >= SessionNearlyFull
}

func creditBalance(a AccountInput) float64 {
	if a.Usage != nil && a.Usage.Provider == ProviderCodex && a.Usage.Credits != nil && a.Usage.Credits.Balance != nil {
		return *a.Usage.Credits.Balance
	}
	return 0
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func formatResetDelta(resetMs, nowMs int64) string {
	if resetMs == neverReset {
		return "no reset scheduled"
	}
	hours := float64(resetMs-nowMs) / 3_600_000.0
	if hours < 1 {
		mins := int(math.Max(0, math.Round(hours*60)))
		return fmt.Sprintf("resets in %dm", mins)
	}
	if hours < 48 {
		return fmt.Sprintf("resets in %dh", int(math.Round(hours)))
	}
	return fmt.Sprintf("resets in %dd", int(math.Round(hours/24)))
}

// countNoun writes a count with its noun in the singular or plural: "1 ready account",
// "2 ready accounts".
func countNoun(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
