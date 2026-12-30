package pool

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"slices"
	"sort"
	"strconv"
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
	Applied       *AppliedPolicy
	Usage         *Usage
	UsageAt       *time.Time
	ResetCredits  *ResetCreditsInfo
	Error         string
	CheckError    string // a failed check that leaves the reading in use
	LoginRejected bool
}

// ClassifyState determines an account's operational routing band from its latest usage.
func ClassifyState(a AccountInput) AccountState {
	if a.LoginRejected {
		return StateSignedOut
	}
	if a.Usage == nil || a.Error != "" || a.Provider != "" && a.Usage.Provider != a.Provider {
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
	if c == nil || c.OverageLimitReached || c.Balance != nil && (*c.Balance < 0 || math.IsNaN(*c.Balance) || math.IsInf(*c.Balance, 0)) {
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

// drawsCredits reports whether work goes on with paid credits once the allowance is used up.
func drawsCredits(u *Usage) bool {
	switch {
	case u == nil:
		return false
	case u.Provider == ProviderCodex:
		return canSpendCodexCredits(u.Credits)
	case u.Provider == ProviderClaude:
		return u.ExtraUsageEnabled == nil || *u.ExtraUsageEnabled
	}
	return false
}

// nearlyUsed reports whether a limit over this model, or over any without one, has reached
// a percentage and has something left.
func nearlyUsed(u *Usage, model string, from float64) bool {
	near := func(used float64) bool { return used >= from && used < FullPercent }
	if u.Session != nil && near(u.Session.UsedPercent) || u.Weekly != nil && near(u.Weekly.UsedPercent) {
		return true
	}
	return u.Provider == ProviderClaude && slices.ContainsFunc(u.Scoped, func(s ScopedLimit) bool {
		return near(s.UsedPercent) && (model == "" || claudeScopeMatches(model, s.Model))
	})
}

// nearCredits reports whether an account could be spending credits before the next check.
func nearCredits(u *Usage) bool {
	return drawsCredits(u) && nearlyUsed(u, "", CreditWatchPercent)
}

// watchLapsed reports whether an account that is watched for credits has not been read for so
// long that its reading says nothing about credits any more. A provider that hangs does that.
func (p *preparedAccount) watchLapsed(nowMs int64) bool {
	return nearCredits(p.acct.Usage) && nowMs-p.usageAtMs > 2*CreditWatchMaxAge.Milliseconds()
}

// creditRisk reports whether an account with allowance left could spend credits before
// Conduit notices: it is about to use the allowance up, or the last check failed and nobody
// knows how much is left. Work that may not spend credits stays off it until then.
func creditRisk(u *Usage, checkFailed bool, model string) bool {
	return drawsCredits(u) && (checkFailed || nearlyUsed(u, model, CreditStopPercent))
}

// Decide computes burn-order priorities and model exclusions across all pooled
// accounts, grouped independently by provider.
func Decide(accounts []AccountInput, settings PolicySettings, now time.Time) []Decision {
	nowMs := now.UnixMilli()
	byProvider := make(map[Provider][]AccountInput)
	var providers []Provider
	byName := make(map[string]AccountInput, len(accounts))
	plans := make(map[string]*ResetPlan)
	for _, a := range accounts {
		if a.Usage != nil && (a.UsageAt != nil && !freshReading(a.UsageAt, now) || expiredUsage(a.Usage, nowMs)) {
			a.Usage = nil
			if a.Error == "" {
				a.Error = cmp.Or(a.CheckError, "usage reading stale")
			}
		}
		byName[a.Name] = a
		if plan := PlanReset(countStop(a.Usage, effectiveCatalog(a), false, settings), a.ResetCredits, settings, now); plan != nil {
			plans[a.Name] = plan
		}
		if _, ok := byProvider[a.Provider]; !ok {
			providers = append(providers, a.Provider)
		}
		byProvider[a.Provider] = append(byProvider[a.Provider], a)
	}
	sort.Slice(providers, func(i, j int) bool { return providers[i] < providers[j] })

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

		// 1. READY: spend weekly allowance expiring soonest first, by its own date or by a
		// banked reset that will refill it before that, keeping accounts
		// whose 5-hour window is >= 90% behind accounts with headroom to avoid
		// mid-thread prompt-cache rewrites.
		ready := filter(StateReady)
		sort.Slice(ready, func(i, j int) bool {
			ni, nj := boolRank(isSessionNearlyFull(ready[i])), boolRank(isSessionNearlyFull(ready[j]))
			if ni != nj {
				return ni < nj
			}
			ri, _ := lostAtMs(ready[i], plans[ready[i].Name])
			rj, _ := lostAtMs(ready[j], plans[ready[j].Name])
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
			if at, banked := lostAtMs(a, plans[a.Name]); banked {
				prefix += "banked reset " + strings.TrimPrefix(formatResetDelta(at, nowMs), "resets ") + "; "
			}
			label := allowanceLabel(a.Usage)
			reason := fmt.Sprintf("%s%s %s", prefix, label, formatResetDelta(primaryResetMs(a), nowMs))
			// Between checks the allowance can end and credits take over. Models that may not
			// spend them stop before that.
			excluded := []string{}
			if a.Provider == ProviderCodex && creditRisk(a.Usage, a.CheckError != "", "") {
				excluded = CreditExclusions(effectiveCatalog(a), settings.CodexCreditModels)
			}
			if len(excluded) > 0 {
				why := "allowance nearly used up"
				if a.CheckError != "" {
					why = "last usage check failed"
				}
				reason = why + ", and this account has credits that not every model may spend; " + reason
			}
			out = append(out, Decision{
				Name:           a.Name,
				Provider:       a.Provider,
				Email:          a.Email,
				State:          StateReady,
				Priority:       priorityReady - min(idx, 49),
				ExcludedModels: excluded,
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
				if a.Applied != nil {
					excluded = mergeModelLists(excluded, a.Applied.ExcludedModels)
					if slices.Contains(excluded, "*") {
						excluded = []string{"*"}
					}
				}
			} else {
				excluded = []string{"*"}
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
				Reason:         fmt.Sprintf("on credits, models allowed: %s; %s %s", allowedLabel, allowanceLabel(a.Usage), formatResetDelta(primaryResetMs(a), nowMs)),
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
			label := allowanceLabel(a.Usage)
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
		d.ResetPlan = plans[d.Name]
		if a.Provider == ProviderAntigravity && d.State != StateSignedOut {
			applyAntigravityGuard(a, d, nowMs)
		} else if a.Provider == ProviderClaude && d.State != StateSignedOut {
			applyClaudeGuard(a, d, settings, now)
		}
	}

	return out
}

func applyAntigravityGuard(a AccountInput, d *Decision, nowMs int64) {
	if d.State == StateUnknown || len(effectiveCatalog(a)) == 0 || a.Usage.SupportedModels != nil && len(a.Usage.SupportedModels) == 0 {
		d.ExcludedModels = []string{"*"}
		d.Reason += "; Google model quota or catalog unconfirmed; routing blocked"
		return
	}
	for _, m := range a.Models {
		if allowed, _ := geminiAllowance(a.Usage, m, nowMs); !allowed {
			d.ExcludedModels = append(d.ExcludedModels, m)
		}
	}
	sort.Strings(d.ExcludedModels)
}

func applyClaudeGuard(a AccountInput, d *Decision, settings PolicySettings, now time.Time) {
	if settings.ClaudeRequireExtraUsageDisabled {
		fresh := d.State != StateUnknown && freshReading(a.UsageAt, now)
		if !fresh || a.Usage.ExtraUsageEnabled == nil || *a.Usage.ExtraUsageEnabled {
			state := "unconfirmed"
			if fresh && a.Usage.ExtraUsageEnabled != nil && *a.Usage.ExtraUsageEnabled {
				state = "enabled"
			}
			d.ExcludedModels = []string{"*"}
			d.Reason += fmt.Sprintf("; Claude paid extra usage %s; routing blocked until confirmed disabled", state)
			return
		}
	}
	if d.State == StateUnknown || a.Usage == nil || len(a.Usage.Scoped) == 0 {
		return
	}
	var exhaustedScopes []ScopedLimit
	for _, sc := range a.Usage.Scoped {
		if sc.UsedPercent >= FullPercent || resetPassed(sc.ResetsAt, now.UnixMilli()) {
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
		for _, sc := range exhaustedScopes {
			if claudeScopeMatches(m, sc.Model) {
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

func effectiveCatalog(a AccountInput) []string { return catalogOf(a.Models, a.ModelsError) }

func catalogOf(models []string, failed string) []string {
	if failed != "" {
		return nil
	}
	return models
}

const providerAmbiguous = Provider("\x00")

type preparedAccount struct {
	idx            int
	acct           AccountStatus
	usageAtMs      int64
	hasUsageAt     bool
	modelSet       map[string]struct{}
	exclAllNow     bool
	exclNowSet     map[string]struct{}
	exclAllApplied bool
	exclAppliedSet map[string]struct{}
}

func (p *preparedAccount) supportsModel(modelID string) bool {
	if len(p.acct.Models) == 0 {
		return false
	}
	if p.modelSet != nil {
		_, ok := p.modelSet[modelID]
		return ok
	}
	for _, m := range p.acct.Models {
		if m == modelID {
			return true
		}
	}
	return false
}

func (p *preparedAccount) isExcludedNow(modelID string) bool {
	if p.exclAllNow {
		return true
	}
	if p.exclNowSet != nil {
		_, ok := p.exclNowSet[modelID]
		return ok
	}
	for _, ex := range p.acct.ExcludedModels {
		if ex == modelID {
			return true
		}
	}
	return false
}

func (p *preparedAccount) isExcludedApplied(modelID string) bool {
	if p.exclAllApplied {
		return true
	}
	if p.acct.Applied == nil {
		return false
	}
	if p.exclAppliedSet != nil {
		_, ok := p.exclAppliedSet[modelID]
		return ok
	}
	for _, ex := range p.acct.Applied.ExcludedModels {
		if ex == modelID {
			return true
		}
	}
	return false
}

type dispatchKey struct {
	provider  Provider
	name      string
	authIndex string
}

type availabilityIndex struct {
	overrideEnd time.Time
	accounts    []preparedAccount
	byDispatch  map[dispatchKey]*preparedAccount
	modelProv   map[string]Provider
	modelIDs    []string
	byProvider  map[Provider][]*preparedAccount
}

func buildAvailabilityIndex(accounts []AccountStatus) *availabilityIndex {
	idx := &availabilityIndex{
		accounts:   make([]preparedAccount, len(accounts)),
		byDispatch: make(map[dispatchKey]*preparedAccount, len(accounts)),
		modelProv:  make(map[string]Provider, 32),
		byProvider: make(map[Provider][]*preparedAccount, 4),
	}

	var lastUsageAtStr string
	var lastUsageAtMs int64
	var lastUsageAtOK bool

	for i := range accounts {
		a := accounts[i]
		// Older snapshots may identify the provider only on the account.
		if a.Usage != nil && a.Usage.Provider == "" {
			u := *a.Usage
			u.Provider = a.Provider
			a.Usage = &u
		}
		p := &idx.accounts[i]
		p.idx = i
		p.acct = a
		dk := dispatchKey{provider: a.Provider, name: a.Name, authIndex: a.AuthIndex}
		if _, exists := idx.byDispatch[dk]; !exists {
			idx.byDispatch[dk] = p
		}
		if a.Manual != nil && a.Manual.Until != "" {
			if end, err := time.Parse(time.RFC3339, a.Manual.Until); err == nil && (idx.overrideEnd.IsZero() || end.Before(idx.overrideEnd)) {
				idx.overrideEnd = end
			}
		}
		if a.UsageAt != nil {
			s := *a.UsageAt
			if s == lastUsageAtStr && lastUsageAtOK {
				p.usageAtMs = lastUsageAtMs
				p.hasUsageAt = true
			} else if t, err := time.Parse(time.RFC3339, s); err == nil {
				ms := t.UnixMilli()
				p.usageAtMs = ms
				p.hasUsageAt = true
				lastUsageAtStr = s
				lastUsageAtMs = ms
				lastUsageAtOK = true
			}
		}
		if len(a.Models) > 24 {
			ms := make(map[string]struct{}, len(a.Models))
			for _, m := range a.Models {
				ms[m] = struct{}{}
			}
			p.modelSet = ms
		}
		if len(a.ExcludedModels) > 0 {
			for _, ex := range a.ExcludedModels {
				if ex == "*" {
					p.exclAllNow = true
					break
				}
			}
			if !p.exclAllNow && len(a.ExcludedModels) > 16 {
				es := make(map[string]struct{}, len(a.ExcludedModels))
				for _, ex := range a.ExcludedModels {
					es[ex] = struct{}{}
				}
				p.exclNowSet = es
			}
		}
		if a.Applied != nil && len(a.Applied.ExcludedModels) > 0 {
			for _, ex := range a.Applied.ExcludedModels {
				if ex == "*" {
					p.exclAllApplied = true
					break
				}
			}
			if !p.exclAllApplied && len(a.Applied.ExcludedModels) > 16 {
				es := make(map[string]struct{}, len(a.Applied.ExcludedModels))
				for _, ex := range a.Applied.ExcludedModels {
					es[ex] = struct{}{}
				}
				p.exclAppliedSet = es
			}
		}

		idx.byProvider[a.Provider] = append(idx.byProvider[a.Provider], p)
		for _, m := range a.Models {
			// The native Google catalog can also list third-party model IDs.
			// Those must not make a supported Claude or Codex ID ambiguous.
			if a.Provider == ProviderAntigravity && !geminiModel(m) {
				continue
			}
			if prev, exists := idx.modelProv[m]; !exists {
				idx.modelProv[m] = a.Provider
			} else if prev != a.Provider {
				idx.modelProv[m] = providerAmbiguous
			}
		}
	}

	for _, group := range idx.byProvider {
		slices.SortFunc(group, func(a, b *preparedAccount) int {
			if a.acct.Priority != b.acct.Priority {
				return cmp.Compare(b.acct.Priority, a.acct.Priority)
			}
			return cmp.Compare(a.acct.Name, b.acct.Name)
		})
	}

	idx.modelIDs = make([]string, 0, len(idx.modelProv))
	for id := range idx.modelProv {
		idx.modelIDs = append(idx.modelIDs, id)
	}
	slices.Sort(idx.modelIDs)
	return idx
}

// ComputeAvailability derives pool-wide model eligibility and per-account
// explanations from cached AccountStatus readings (no network calls).
func ComputeAvailability(accounts []AccountStatus, now time.Time) []ModelAvailability {
	if len(accounts) == 0 {
		return []ModelAvailability{}
	}
	return buildAvailabilityIndex(accounts).computeAll(now)
}

func (idx *availabilityIndex) computeOne(id string, now time.Time) (ModelAvailability, bool) {
	if idx == nil || len(idx.modelProv) == 0 {
		return ModelAvailability{}, false
	}
	prov, exists := idx.modelProv[id]
	if !exists {
		return ModelAvailability{}, false
	}
	if prov == providerAmbiguous {
		return ModelAvailability{
			ID:         id,
			State:      "unknown",
			ReasonCode: "provider-ambiguous",
			Reason:     "Model ID appears across multiple providers",
			Accounts:   []ModelAccountDecision{},
		}, true
	}
	nowMs := now.UnixMilli()
	accts := idx.byProvider[prov]
	decSlice := make([]ModelAccountDecision, len(accts))
	avail := idx.evaluateModel(id, prov, nowMs, nil, decSlice)
	if avail.State != "available" {
		var alts []string
		for _, otherID := range idx.modelIDs {
			if otherID == id || idx.modelProv[otherID] != prov {
				continue
			}
			for _, p := range accts {
				dec := evaluatePreparedAccount(p, otherID, nowMs, nil)
				if dec.Eligible && !dec.CreditOnly {
					alts = append(alts, otherID)
					break
				}
			}
		}
		if len(alts) > 0 {
			avail.Alternatives = alts
		}
	}
	return avail, true
}

func (idx *availabilityIndex) evaluateModel(id string, prov Provider, nowMs int64, ageVals []int64, decSlice []ModelAccountDecision) ModelAvailability {
	accts := idx.byProvider[prov]
	avail := ModelAvailability{
		ID:       id,
		Provider: prov,
		Accounts: decSlice,
	}
	var readyCount, creditCount, unknownCount int
	var earliestResetVal int64
	hasEarliestReset := false

	for i, p := range accts {
		var agePtr *int64
		if p.hasUsageAt {
			if ageVals != nil {
				agePtr = &ageVals[p.idx]
			} else {
				age := nowMs - p.usageAtMs
				if age < 0 {
					age = 0
				}
				agePtr = &age
			}
		}
		dec := evaluatePreparedAccount(p, id, nowMs, agePtr)
		decSlice[i] = dec
		if dec.Eligible {
			if dec.CreditOnly {
				creditCount++
			} else {
				readyCount++
				if avail.PrimaryAccount == "" {
					avail.PrimaryAccount = p.acct.Name
				}
			}
		} else if dec.unconfirmed() {
			unknownCount++
		}
		if dec.ResetsAt != nil && *dec.ResetsAt > nowMs {
			if !hasEarliestReset || *dec.ResetsAt < earliestResetVal {
				earliestResetVal = *dec.ResetsAt
				hasEarliestReset = true
			}
		}
	}

	avail.EligibleCount = readyCount
	avail.CreditCount = creditCount
	if hasEarliestReset {
		v := earliestResetVal
		avail.NextResetAt = &v
	}

	switch {
	case readyCount > 0:
		avail.State = "available"
		avail.ReasonCode = "ready"
		if readyCount == 1 {
			avail.Reason = "1 ready account can serve this model"
		} else {
			avail.Reason = strconv.Itoa(readyCount) + " ready accounts can serve this model"
		}
	case creditCount > 0:
		avail.State = "restricted"
		avail.ReasonCode = "credits"
		if creditCount == 1 {
			avail.Reason = "Only 1 credit-backed account can serve this model"
		} else {
			avail.Reason = "Only " + strconv.Itoa(creditCount) + " credit-backed accounts can serve this model"
		}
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
	return avail
}

func (idx *availabilityIndex) computeAll(now time.Time) []ModelAvailability {
	if idx == nil || len(idx.modelIDs) == 0 {
		return []ModelAvailability{}
	}
	nowMs := now.UnixMilli()

	// Precompute readingAgeMs once per account in a single flat slice.
	ageVals := make([]int64, len(idx.accounts))
	for i := range idx.accounts {
		if idx.accounts[i].hasUsageAt {
			age := nowMs - idx.accounts[i].usageAtMs
			if age < 0 {
				age = 0
			}
			ageVals[i] = age
		}
	}

	totalDecisions := 0
	for _, id := range idx.modelIDs {
		if prov := idx.modelProv[id]; prov != providerAmbiguous {
			totalDecisions += len(idx.byProvider[prov])
		}
	}
	decisionPool := make([]ModelAccountDecision, totalDecisions)
	decCursor := 0

	results := make([]ModelAvailability, 0, len(idx.modelIDs))
	for _, id := range idx.modelIDs {
		prov := idx.modelProv[id]
		if prov == providerAmbiguous {
			results = append(results, ModelAvailability{
				ID:         id,
				State:      "unknown",
				ReasonCode: "provider-ambiguous",
				Reason:     "Model ID appears across multiple providers",
				Accounts:   []ModelAccountDecision{},
			})
			continue
		}
		accts := idx.byProvider[prov]
		decSlice := decisionPool[decCursor : decCursor+len(accts) : decCursor+len(accts)]
		decCursor += len(accts)
		results = append(results, idx.evaluateModel(id, prov, nowMs, ageVals, decSlice))
	}

	// Fill same-provider eligible alternatives for unavailable/restricted models.
	var eligibleByProv map[Provider][]string
	for i := range results {
		if results[i].State != "available" {
			if eligibleByProv == nil {
				eligibleByProv = make(map[Provider][]string, len(idx.byProvider))
				for j := range results {
					if results[j].State == "available" {
						eligibleByProv[results[j].Provider] = append(eligibleByProv[results[j].Provider], results[j].ID)
					}
				}
			}
			alts := eligibleByProv[results[i].Provider]
			if len(alts) > 0 {
				outAlts := make([]string, 0, len(alts))
				for _, alt := range alts {
					if alt != results[i].ID {
						outAlts = append(outAlts, alt)
					}
				}
				results[i].Alternatives = outAlts
			}
		}
	}

	return results
}

func (d ModelAccountDecision) unconfirmed() bool {
	return d.ReasonCode == "usage-reading-stale" || d.ReasonCode == "usage-read-failed" || d.ReasonCode == "route-unknown"
}

// An unknown Codex allowance could be drawing on credits. A preserve-only
// client needs at least one confirmed plan route before using that model.
func (idx *availabilityIndex) creditPreserveBlocked(modelKey string, now time.Time) (blocked bool, retryAfterSec int) {
	if idx == nil || modelKey == "" {
		return false, 0
	}
	prov, ok := idx.modelProv[modelKey]
	if !ok || prov != ProviderCodex && prov != ProviderClaude {
		return false, 0
	}
	accts := idx.byProvider[prov]
	nowMs := now.UnixMilli()
	var earliestReset int64
	hasReset := false

	for _, p := range accts {
		dec := evaluatePreparedAccount(p, modelKey, nowMs, nil)
		if dec.Eligible {
			if !dec.CreditOnly && !dec.creditRisk {
				return false, 0
			}
			blocked = true
		} else if prov == ProviderCodex && dec.unconfirmed() && p.supportsModel(modelKey) {
			blocked = true
		}
		if dec.ResetsAt != nil && *dec.ResetsAt > nowMs && (!hasReset || *dec.ResetsAt < earliestReset) {
			earliestReset, hasReset = *dec.ResetsAt, true
		}
	}

	if !blocked {
		return false, 0
	}
	if hasReset {
		rem := time.UnixMilli(earliestReset).Sub(now)
		if rem > 0 {
			retryAfterSec = int(math.Ceil(rem.Seconds()))
		}
	}
	return true, retryAfterSec
}

func evaluatePreparedAccount(p *preparedAccount, modelID string, nowMs int64, readingAge *int64) ModelAccountDecision {
	return evaluateAccount(p, modelID, nowMs, readingAge, p.supportsModel(modelID))
}

func evaluateAccount(p *preparedAccount, modelID string, nowMs int64, readingAge *int64, supported bool) ModelAccountDecision {
	a := &p.acct
	dec := ModelAccountDecision{
		Account:      a.Name,
		DisplayName:  a.DisplayName,
		Provider:     a.Provider,
		State:        a.State,
		Priority:     a.Priority,
		ReadingAgeMs: readingAge,
	}

	// Check proxy cooldowns first.
	for i := range a.Cooldowns {
		cd := &a.Cooldowns[i]
		if cd.RetryAt > nowMs && (cd.Scope == "credential" || (cd.Scope == "model" && cd.Model == modelID)) {
			dec.ResetsAt = &cd.RetryAt
			dec.ReasonCode = "proxy-cooldown"
			dec.Explanation = "Proxy cooling down (" + cd.Reason + ")"
			return dec
		}
	}

	if a.State == StateSignedOut || a.LoginRejected {
		dec.ReasonCode = "login-required"
		dec.Explanation = "Account sign-in was rejected and needs reauthentication"
		return dec
	}
	if a.Error != "" {
		dec.ReasonCode = "usage-read-failed"
		dec.Explanation = a.Error
		return dec
	}
	u := a.Usage
	if a.Stale || !p.hasUsageAt || p.usageAtMs > nowMs || nowMs-p.usageAtMs > StaleUsageMaxAge.Milliseconds() ||
		expiredUsage(u, nowMs) || u.Provider != a.Provider {
		dec.ReasonCode = "usage-reading-stale"
		dec.Explanation = "Usage reading is missing or stale"
		return dec
	}
	if a.ModelsError != "" || a.ProxyUnavailable || a.ApplyError != "" {
		dec.ReasonCode = "route-unknown"
		dec.Explanation = "The proxy route or model catalog is unconfirmed"
		return dec
	}

	if !supported {
		dec.ReasonCode = "model-unsupported"
		dec.Explanation = "Account does not expose this model"
		return dec
	}

	// Use the reset that gates this model, including nonweekly subscriptions
	// and scoped limits. Other families cannot lend this model headroom.
	switch a.Provider {
	case ProviderAntigravity:
		allowed, reset := geminiAllowance(u, modelID, nowMs)
		dec.ResetsAt = reset
		if !allowed {
			dec.ReasonCode, dec.Explanation = "model-excluded", "Google model quota unavailable or exhausted"
			if resetPassed(reset, nowMs) {
				dec.ReasonCode, dec.Explanation = "usage-reading-stale", "Google quota reset needs a fresh reading"
			}
			return dec
		}
	case ProviderXAI:
		dec.ResetsAt = u.Windows[0].ResetsAt
	case ProviderClaude:
		for _, scope := range u.Scoped {
			if (scope.UsedPercent >= FullPercent || resetPassed(scope.ResetsAt, nowMs)) && claudeScopeMatches(modelID, scope.Model) {
				dec.ResetsAt = scope.ResetsAt
				dec.ReasonCode, dec.Explanation = "model-excluded", "Claude scoped allowance exhausted"
				if resetPassed(scope.ResetsAt, nowMs) {
					dec.ReasonCode, dec.Explanation = "usage-reading-stale", "Claude scoped allowance reset needs a fresh reading"
				}
				return dec
			}
		}
	}
	if a.Provider == ProviderClaude || a.Provider == ProviderCodex {
		if a.State != StateSessionLimited && u.Weekly != nil {
			dec.ResetsAt = u.Weekly.ResetsAt
		}
		if u.Session != nil && (a.State == StateReady || dec.ResetsAt == nil) {
			dec.ResetsAt = earlierReset(dec.ResetsAt, u.Session.ResetsAt)
		}
	}

	dec.creditRisk = a.State == StateReady && (creditRisk(u, a.CheckError != "", modelID) || p.watchLapsed(nowMs))

	// Check both current decision exclusions (including manual pauses/sidelines) and
	// last-applied upstream exclusions so neither a pending pause nor a failed
	// un-exclude patch can falsely mark a model eligible.
	excludedNow := p.isExcludedNow(modelID)
	excludedApplied := p.isExcludedApplied(modelID)
	if excludedNow || excludedApplied {
		dec.ReasonCode = "model-excluded"
		if excludedNow && a.Reason != "" {
			dec.Explanation = a.Reason
		} else {
			dec.Explanation = "Excluded by last applied upstream policy"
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
	case StateSessionLimited:
		dec.ReasonCode = "session-limit"
		dec.Explanation = a.Reason
	case StateExhausted:
		dec.ReasonCode = "allowance-exhausted"
		dec.Explanation = a.Reason
	default:
		dec.ReasonCode = "route-unknown"
		dec.Explanation = a.Reason
	}
	return dec
}

// ComputeResetWindows finds allowance that is about to be lost: windows with at least
// minRemaining% left that reset within leadMinutes, on accounts that can still spend it.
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
		u := a.Usage
		if a.Stale || a.Error != "" || a.UsageAt == nil || a.State == StateSignedOut || a.State == StateUnknown ||
			expiredUsage(u, nowMs) || u.Provider != a.Provider {
			continue
		}
		// Nobody can spend a 5-hour window once the week behind it is gone, or while a rule
		// keeps the account out. Pointing at it would send people to a dead end.
		if a.State == StateExhausted || a.State == StateCredits || (a.Manual != nil && a.Manual.Kind != "pinned") {
			continue
		}
		at, err := time.Parse(time.RFC3339, *a.UsageAt)
		if err != nil || !freshReading(&at, now) {
			continue
		}
		if a.Provider == ProviderClaude && settings.ClaudeRequireExtraUsageDisabled && (u.ExtraUsageEnabled == nil || *u.ExtraUsageEnabled) {
			continue
		}
		if len(u.Windows) != 0 && (a.Provider == ProviderAntigravity || a.Provider == ProviderXAI) {
			for _, w := range u.Windows {
				kind := w.Kind
				if kind == "model" {
					kind = "scoped"
				}
				check(a, kind, w.Label, &UsageWindow{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt})
			}
			continue
		}
		check(a, "session", "Five-hour", u.Session)
		if a.Provider != ProviderAntigravity {
			check(a, "weekly", "Weekly", u.Weekly)
		}
		for _, sc := range u.Scoped {
			check(a, "scoped", sc.Model, &UsageWindow{UsedPercent: sc.UsedPercent, ResetsAt: sc.ResetsAt})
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

func allowanceLabel(u *Usage) string {
	switch u.Provider {
	case ProviderCodex, ProviderClaude:
		if u.Weekly != nil && u.Weekly.ResetsAt != nil {
			return "weekly"
		}
		if u.Session != nil {
			return "5-hour window"
		}
	case ProviderXAI:
		if len(u.Windows) == 1 {
			return u.Windows[0].Kind
		}
	}
	return "allowance"
}

func primaryResetMs(a AccountInput) int64 {
	u := a.Usage
	if u == nil {
		return neverReset
	}
	if u.Provider != ProviderAntigravity && u.Provider != ProviderXAI {
		if u.Weekly != nil && u.Weekly.ResetsAt != nil {
			return *u.Weekly.ResetsAt
		}
		return sessionResetMs(a)
	}
	var open, anyWindow *int64
	for _, w := range u.Windows {
		anyWindow = earlierReset(anyWindow, w.ResetsAt)
		if w.UsedPercent < FullPercent {
			open = earlierReset(open, w.ResetsAt)
		}
	}
	if open != nil {
		return *open
	}
	if anyWindow != nil {
		return *anyWindow
	}
	var scoped *int64
	for _, sc := range u.Scoped {
		scoped = earlierReset(scoped, sc.ResetsAt)
	}
	if scoped != nil {
		return *scoped
	}
	return neverReset
}

func sessionWindow(a AccountInput) *UsageWindow {
	return sharedWindow(a.Usage, "session")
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
