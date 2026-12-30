package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
)

// What the pool looks like to a person: each provider with its accounts in burn
// order, one word for the state of each, and the reason when there is one worth
// reading. status, burn, explain and accounts all print from this.

// usageReply is GET /api/v1/usage.
type usageReply struct {
	Service       string               `json:"service"`
	EvaluatedAt   string               `json:"evaluatedAt"`
	ProviderNames pool.ProviderNames   `json:"providerNames"`
	Accounts      []pool.AccountStatus `json:"accounts"`
	DryRun        bool                 `json:"dryRun"`
}

// readAccounts decodes a usage reply. With compat.switchboard_api on, that reply leaves
// out states, models, names and rules. /status has them either way.
func readAccounts(base string, raw []byte) (usageReply, error) {
	var usage, full usageReply
	if json.Unmarshal(raw, &usage) != nil {
		return usageReply{}, fmt.Errorf("could not read the reply from %s", bareOrigin(base))
	}
	if usage.Service != "switchboard" {
		return usage, nil
	}
	raw, err := controlGET(base, "/status")
	if err != nil {
		return usageReply{}, err
	}
	var status struct {
		Settings pool.PolicySettings `json:"settings"`
	}
	if json.Unmarshal(raw, &full) != nil || json.Unmarshal(raw, &status) != nil {
		return usageReply{}, fmt.Errorf("could not read the reply from %s", bareOrigin(base))
	}
	full.EvaluatedAt = usage.EvaluatedAt // /status is stamped with its last check, not with now
	full.DryRun = status.Settings.DryRun
	return full, nil
}

// evaluatedAt prefers the server's clock, so a reading's age does not depend on
// this computer agreeing with it.
func evaluatedAt(stamp string) time.Time {
	if at, err := time.Parse(time.RFC3339, stamp); err == nil {
		return at
	}
	return time.Now()
}

type accountView struct {
	pool.AccountStatus
	title string // "Codex · Pro Max"
	short string // "Pro Max", where the provider is already shown
	place int    // 1 is used first; 0 is not in line at all

	state string
	tone  tone
	notes []string

	onPlan    bool // can take a request now from its allowance
	onCredits bool // can take a request now, but only by spending credits
	backAt    *int64

	plan     *pool.UsageWindow // nil when there is no current reading
	planWord string            // week, month, or allowance
	session  *pool.UsageWindow
	noFive   bool // the provider has no 5-hour window for this account
}

type providerView struct {
	id       pool.Provider
	label    string // "Codex", or the name the person gave it
	accounts []accountView
}

var providerOrder = []pool.Provider{pool.ProviderClaude, pool.ProviderCodex, pool.ProviderAntigravity, pool.ProviderXAI}

// titlesOf names accounts as the dashboard does, by the name of their file.
func titlesOf(accounts []pool.AccountStatus) map[string]string {
	return pool.PoolSnapshot{Accounts: accounts}.Titles()
}

// accountTitle copes with a sparse reading, which can lack the name of the file.
func accountTitle(titles map[string]string, a pool.AccountStatus) string {
	return firstNonEmpty(strings.TrimSpace(a.DisplayName), titles[a.Name], a.Email, a.ID)
}

// shortTitle leaves out the provider, for lists that group by it.
func shortTitle(title string, p pool.Provider, names pool.ProviderNames) string {
	for _, label := range []string{names.Label(p), pool.ProviderNames(nil).Label(p)} {
		if short, ok := strings.CutPrefix(title, label+" · "); ok && short != "" {
			return short
		}
	}
	return title
}

// providerHeading keeps the ID in sight when commands need a different word.
func providerHeading(names pool.ProviderNames, p pool.Provider) string {
	label := names.Label(p)
	if strings.EqualFold(label, string(p)) {
		return label
	}
	return fmt.Sprintf("%s (%s)", label, p)
}

// The most used window of a kind, which is the one that runs out first.
func tightest(u *pool.Usage, kinds ...string) *pool.UsageWindow {
	var worst *pool.UsageWindow
	for _, w := range u.Windows {
		if slices.Contains(kinds, w.Kind) && (worst == nil || w.UsedPercent > worst.UsedPercent) {
			worst = &pool.UsageWindow{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt}
		}
	}
	return worst
}

// planWindow is the allowance an account is spent against. Not every plan has a week.
func planWindow(u *pool.Usage) (*pool.UsageWindow, string) {
	if w := tightest(u, "weekly"); w != nil {
		return w, "week"
	}
	if u.Weekly != nil {
		return u.Weekly, "week"
	}
	if w := tightest(u, "monthly"); w != nil {
		return w, "month"
	}
	if u.Provider == pool.ProviderClaude {
		return nil, "week" // a model limit alone does not describe the plan
	}
	worst := tightest(u, "model")
	for _, s := range u.Scoped {
		if worst == nil || s.UsedPercent > worst.UsedPercent {
			worst = &pool.UsageWindow{UsedPercent: s.UsedPercent, ResetsAt: s.ResetsAt}
		}
	}
	return worst, "allowance"
}

func passed(at *int64, now time.Time) bool { return at != nil && *at <= now.UnixMilli() }

func ahead(at *int64, now time.Time) string {
	if at == nil {
		return ""
	}
	return inTime(time.UnixMilli(*at), now)
}

func hasReading(a pool.AccountStatus, now time.Time) bool {
	if a.Usage == nil || a.UsageAt == nil || a.Stale || a.Error != "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, *a.UsageAt)
	if err != nil || now.Sub(at) > pool.StaleUsageMaxAge {
		return false
	}
	// A reset passing is not proof of a refill. Only a new reading is.
	return !(a.Usage.Session != nil && passed(a.Usage.Session.ResetsAt, now) ||
		a.Usage.Weekly != nil && passed(a.Usage.Weekly.ResetsAt, now))
}

// Lines an account can stand in, best first.
const (
	tierUsable = iota
	tierWaiting
	tierHeld
	tierSignedOut
	tierSetAside
	tierPaused
)

func poolViews(accounts []pool.AccountStatus, names pool.ProviderNames, now time.Time) []providerView {
	// The gateway decides per model. Ask the same code, so this page can never
	// call an account ready that a request would skip.
	onPlan, onCredits := map[string]bool{}, map[string]bool{}
	for _, m := range pool.ComputeAvailability(accounts, now) {
		for _, d := range m.Accounts {
			if d.Eligible && d.CreditOnly {
				onCredits[d.Account] = true
			} else if d.Eligible {
				onPlan[d.Account] = true
			}
		}
	}
	titles := titlesOf(accounts)
	groups := map[pool.Provider][]accountView{}
	tiers := map[string]int{}
	for _, a := range accounts {
		title := accountTitle(titles, a)
		v := accountView{AccountStatus: a, title: title, short: shortTitle(title, a.Provider, names), onPlan: onPlan[a.Name], onCredits: onCredits[a.Name]}
		tiers[a.Name] = v.classify(names, titles, now)
		if a.CheckError != "" && tiers[a.Name] <= tierWaiting {
			v.notes = append(v.notes, oldReading(a, now))
		}
		groups[a.Provider] = append(groups[a.Provider], v)
	}
	ids := make([]pool.Provider, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	rank := func(p pool.Provider) int {
		if i := slices.Index(providerOrder, p); i >= 0 {
			return i
		}
		return len(providerOrder)
	}
	sort.Slice(ids, func(i, j int) bool {
		if rank(ids[i]) != rank(ids[j]) {
			return rank(ids[i]) < rank(ids[j])
		}
		return ids[i] < ids[j]
	})
	views := make([]providerView, 0, len(ids))
	for _, id := range ids {
		group := groups[id]
		sort.SliceStable(group, func(i, j int) bool {
			a, b := &group[i], &group[j]
			if tiers[a.Name] != tiers[b.Name] {
				return tiers[a.Name] < tiers[b.Name]
			}
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
			return a.title < b.title
		})
		for i := range group {
			v := &group[i]
			if tiers[v.Name] > tierWaiting {
				continue
			}
			v.place = i + 1
			// Nearly out of its 5-hour window: it only rests if another account goes first.
			if v.onPlan && v.session != nil && v.session.UsedPercent >= pool.SessionNearlyFull {
				note := "Near the end of its 5-hour window, which resets " + ahead(v.session.ResetsAt, now) + "."
				if i > 0 {
					v.state, v.tone = "Resting", warn
					note = "Near the end of its 5-hour window, so the others go first. Back " + ahead(v.session.ResetsAt, now) + "."
				}
				if v.session.ResetsAt != nil {
					v.notes = append([]string{note}, v.notes...)
				}
			}
		}
		views = append(views, providerView{id: id, label: names.Label(id), accounts: group})
	}
	return views
}

// classify picks the one word for an account, and says why when it cannot simply be used.
func (v *accountView) classify(names pool.ProviderNames, titles map[string]string, now time.Time) int {
	a := &v.AccountStatus
	reading := hasReading(*a, now)
	if reading {
		v.plan, v.planWord = planWindow(a.Usage)
		v.session = firstWindow(tightest(a.Usage, "session"), a.Usage.Session)
		if v.session == nil && a.Provider == pool.ProviderClaude {
			// Claude reports no 5-hour window until it is started.
			v.session = &pool.UsageWindow{}
		}
		v.noFive = v.session == nil
	}
	note := func(format string, args ...any) { v.notes = append(v.notes, fmt.Sprintf(format, args...)) }
	until := func(stamp string) string {
		if at, err := time.Parse(time.RFC3339, stamp); err == nil {
			return " until " + clock(at, now)
		}
		return ""
	}

	switch {
	case a.Manual != nil && a.Manual.Kind == "paused":
		v.state = "Paused"
		if end := until(a.Manual.Until); end != "" {
			note("Paused%s. Sooner: conduit resume %s", end, shellWord(a.ID))
		} else {
			note("Bring it back: conduit resume %s", shellWord(a.ID))
		}
		return tierPaused
	case a.Manual != nil && a.Manual.Kind == "sidelined":
		v.state = "Set aside"
		return tierSetAside // the pinned row says why, once
	case a.State == pool.StateSignedOut || a.LoginRejected:
		v.state, v.tone = "Signed out", bad
		note("Sign in again: conduit login %s", a.Provider)
		return tierSignedOut
	}
	pinned := a.Manual != nil && a.Manual.Kind == "pinned"
	if pinned {
		note("Pinned%s, so no other %s account is used. Undo: conduit unpin %s", until(a.Manual.Until), names.Label(a.Provider), a.Provider)
	}

	for _, cd := range a.Cooldowns {
		if cd.RetryAt <= now.UnixMilli() {
			continue
		}
		if cd.Scope != "credential" {
			note("%s is cooling down on this account, back %s.", cd.Model, ahead(&cd.RetryAt, now))
			continue
		}
		v.state, v.tone, v.backAt = "Cooling down", warn, &cd.RetryAt
		cause := map[string]string{"rate-limit": "Rate limited.", "authorization": "The provider refused its sign-in."}[cd.Reason]
		note("%s Back %s.", firstNonEmpty(cause, "The provider was unavailable."), ahead(v.backAt, now))
		return tierWaiting
	}
	if reading {
		switch a.State {
		case pool.StateExhausted:
			v.state, v.tone = "Used up", bad
			v.usedUp(note, now)
			return tierWaiting
		case pool.StateSessionLimited:
			v.state, v.tone = "Resting", warn
			if v.session != nil {
				v.backAt = v.session.ResetsAt
			}
			if v.backAt != nil {
				note("5-hour window used up. Back %s.", ahead(v.backAt, now))
			} else {
				note("5-hour window used up.")
			}
			return tierWaiting
		case pool.StateCredits:
			if v.onCredits {
				v.state, v.tone = "On credits", warn
				note("%s", creditRule(*a))
				return tierUsable
			}
			if a.ModelsError == "" && !a.ProxyUnavailable && a.ApplyError == "" && len(a.Models) > 0 {
				v.state, v.tone = "Used up", bad
				v.usedUp(note, now)
				return tierWaiting
			}
		}
	}
	if v.onPlan {
		v.state, v.tone = "Ready", good
		if pinned {
			v.state = "Pinned"
		}
		if creditStop(*a) {
			note("Some models are held back, so that no credits are spent.")
		}
		for _, s := range a.Usage.Scoped {
			if s.UsedPercent >= pool.FullPercent && s.ResetsAt != nil && !passed(s.ResetsAt, now) {
				note("%s limit used up, back %s.", s.Model, ahead(s.ResetsAt, now))
			}
		}
		if text := placeByReset(*a, now); text != "" {
			note("%s", text)
		}
		return tierUsable
	}
	v.state, v.tone = "Held back", warn
	note("%s", heldReason(*a, reading, now))
	return tierHeld
}

func firstWindow(windows ...*pool.UsageWindow) *pool.UsageWindow {
	for _, w := range windows {
		if w != nil {
			return w
		}
	}
	return nil
}

func (v *accountView) usedUp(note func(string, ...any), now time.Time) {
	if v.plan != nil {
		v.backAt = v.plan.ResetsAt
	}
	if text := creditText(v.Usage.Credits); text != "" {
		note("%s left, but no model may spend them.", text)
	}
}

// bankedNote is what a used up account could do with its banked resets, by Conduit's own rule.
func (v *accountView) bankedNote(dryRun bool, now time.Time) string {
	n, confirmed := resetCount(v.AccountStatus, now)
	if v.state != "Used up" || n == 0 || !confirmed {
		return ""
	}
	which, has := "one", countOf(n, "banked reset")
	if n == 1 {
		which = "it"
	}
	if dryRun {
		return has + ", and none is used during a dry run."
	}
	plan, use := v.ResetPlan, "conduit resets use "+shellWord(v.ID)
	switch {
	case plan.Due(now):
		return fmt.Sprintf("%s ready to use. Conduit uses %s now.", has, which)
	case plan != nil && plan.Doubt == pool.DoubtSettling:
		return has + ". One was used within the hour, or may have been, so Conduit waits with the next."
	}
	if _, unseen := unseenReset(v.AccountStatus, now); unseen {
		return has + ". One was used a short while ago, and OpenAI does not show it yet."
	}
	// Where it is left to the owner, the advice goes by the same rule.
	if v.plan == nil || v.plan.ResetsAt == nil || !canWait(v.AccountStatus, now) {
		return fmt.Sprintf("%s ready to use. Use %s: %s", has, which, use)
	}
	word := "week"
	if windowSpan(v.plan, 7*24*time.Hour) > 27*24*time.Hour {
		word = "month"
	}
	itself := fmt.Sprintf("%s ready to use. The %s resets by itself %s, so ", has, word, ahead(v.plan.ResetsAt, now))
	if plan != nil {
		return itself + "Conduit keeps " + which + " for later."
	}
	return itself + "use " + which + " only if work cannot wait: " + use
}

// plannedReset is when Conduit uses the next banked reset of an account by itself.
func plannedReset(plan *pool.ResetPlan) (time.Time, bool) {
	if plan == nil {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, plan.At)
	return at, err == nil
}

// placeByReset explains the place of an account whose banked reset comes before its own date.
// The burn order goes by the sooner of the two, and the table shows the other. One that would be
// left to expire moves nobody.
func placeByReset(a pool.AccountStatus, now time.Time) string {
	at, ok := plannedReset(a.ResetPlan)
	week := a.Usage.Weekly
	if !ok || a.ResetPlan.Why != pool.ResetExpiring || a.ResetPlan.Doubt != "" || week == nil || week.ResetsAt == nil || at.UnixMilli() >= *week.ResetsAt {
		return ""
	}
	return "Goes by its banked reset, which Conduit uses by " + clock(at, now) + "."
}

// oldReading says that the last check failed and how old the reading in use is.
func oldReading(a pool.AccountStatus, now time.Time) string {
	if a.UsageAt != nil {
		if at, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
			return "The last usage check failed. Conduit goes on with the reading from " + ago(at, now) + "."
		}
	}
	return "The last usage check failed."
}

// creditStop reports whether models were stopped on an account that still has allowance,
// so that they cannot run on into its credits.
func creditStop(a pool.AccountStatus) bool {
	return a.Provider == pool.ProviderCodex && a.State == pool.StateReady && len(a.ExcludedModels) > 0 && (a.Manual == nil || a.Manual.Kind == "pinned")
}

func creditStopReason(a pool.AccountStatus) string {
	if a.CheckError != "" {
		return "The last usage check failed, and it waits for the next one so that no credits are spent."
	}
	return "Its allowance is nearly used up, and it stops here so that no credits are spent."
}

// heldReason names the safety rule that keeps an account out.
func heldReason(a pool.AccountStatus, reading bool, now time.Time) string {
	switch {
	case !reading && a.RateLimited && a.PausedUntil != nil:
		if at, err := time.Parse(time.RFC3339, *a.PausedUntil); err == nil && at.After(now) {
			return "The provider is limiting usage checks. The next one is " + inTime(at, now) + " at the earliest."
		}
		return "The provider is limiting usage checks."
	case !reading && a.Error != "":
		return "The last usage check failed."
	case !reading && a.UsageAt != nil:
		if at, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
			return "Its last usage reading is from " + ago(at, now) + "."
		}
		return "It has no current usage reading."
	case !reading:
		return "It has no usage reading yet."
	case a.ProxyUnavailable:
		return "The provider connection reports this account as unavailable."
	case a.ModelsError != "" || len(a.Models) == 0:
		return "Conduit could not read its list of models."
	case a.ApplyError != "":
		return "The last routing change did not reach it."
	case creditStop(a):
		return creditStopReason(a)
	case extraUsageGuard(a) && *a.Usage.ExtraUsageEnabled:
		return "Paid extra usage is on. Turn it off in your Claude settings to use this account."
	case a.Provider == pool.ProviderClaude && slices.Contains(a.ExcludedModels, "*"):
		return "Conduit cannot confirm that paid extra usage is off."
	}
	return "None of its models has allowance left."
}

func extraUsageGuard(a pool.AccountStatus) bool {
	return a.Provider == pool.ProviderClaude && slices.Contains(a.ExcludedModels, "*") && a.Usage != nil && a.Usage.ExtraUsageEnabled != nil
}

func creditAmount(balance float64) string {
	return strconv.FormatFloat(math.Round(balance*10)/10, 'f', -1, 64)
}

func creditText(c *pool.CreditInfo) string {
	switch {
	case c == nil:
		return ""
	case c.Unlimited:
		return "Unlimited credits"
	case c.Balance != nil && *c.Balance > 0:
		return creditAmount(*c.Balance) + " credits"
	}
	return ""
}

func creditRule(a pool.AccountStatus) string {
	var allowed []string
	for _, m := range a.Models {
		if !slices.Contains(a.ExcludedModels, m) {
			allowed = append(allowed, m)
		}
	}
	subject := firstNonEmpty(creditText(a.Usage.Credits), "Credits") + " left. "
	if creditText(a.Usage.Credits) == "" {
		subject = ""
	}
	if len(a.ExcludedModels) == 0 {
		return subject + "Every model may spend them."
	}
	if len(allowed) > 3 {
		allowed = append(allowed[:2:2], fmt.Sprintf("%d more", len(allowed)-2))
	}
	return subject + "Only " + listWords(allowed) + " may spend them."
}

// next is the account the next request goes to, or nil when none can take one.
func (p *providerView) next() *accountView {
	for i := range p.accounts {
		if p.accounts[i].onPlan && p.accounts[i].place > 0 {
			return &p.accounts[i]
		}
	}
	for i := range p.accounts {
		if p.accounts[i].onCredits && p.accounts[i].place > 0 {
			return &p.accounts[i]
		}
	}
	return nil
}

// left averages the allowance across the accounts in play. Paused and set-aside
// accounts count only when there is nothing else, as on the dashboard.
func (p *providerView) left() (int, bool) {
	average := func(parked bool) (int, bool) {
		sum, n := 0.0, 0
		for _, v := range p.accounts {
			if (v.state == "Paused" || v.state == "Set aside") == parked && v.state != "Signed out" && v.plan != nil {
				sum += min(100, max(0, 100-v.plan.UsedPercent))
				n++
			}
		}
		if n == 0 {
			return 0, false
		}
		return int(math.Round(sum / float64(n))), true
	}
	if slices.ContainsFunc(p.accounts, func(v accountView) bool { return v.state != "Paused" && v.state != "Set aside" }) {
		return average(false)
	}
	return average(true)
}

func (p *providerView) credits() string {
	sum := 0.0
	for _, v := range p.accounts {
		if v.Usage == nil || v.Usage.Credits == nil || v.state == "Signed out" {
			continue
		}
		if v.Usage.Credits.Unlimited {
			return "unlimited credits"
		}
		if b := v.Usage.Credits.Balance; b != nil {
			sum += max(0, *b)
		}
	}
	if n := int(math.Round(sum)); n > 0 {
		return countOf(n, "credit")
	}
	return ""
}

// inLine says who the next request goes to, or that nobody can take it.
func (p *providerView) inLine(now time.Time) string {
	v := p.next()
	if v == nil {
		text := "No " + p.label + " account can take requests."
		var back *accountView
		for i := range p.accounts {
			w := &p.accounts[i]
			if w.backAt != nil && !passed(w.backAt, now) && (back == nil || *w.backAt < *back.backAt) {
				back = w
			}
		}
		if back != nil {
			text += fmt.Sprintf(" %s is back %s.", back.short, ahead(back.backAt, now))
		}
		return text
	}
	lead, amount := "First in line: ", "on credits"
	if v.Manual != nil && v.Manual.Kind == "pinned" {
		lead = "Pinned: "
	}
	if v.onPlan && v.plan != nil {
		amount = fmt.Sprintf("%d%% left", percentLeft(v.plan.UsedPercent))
	} else if v.onPlan {
		amount = "amount unknown"
	}
	text := lead + v.short + ", " + amount
	if v.plan != nil && v.plan.ResetsAt != nil {
		text += fmt.Sprintf(", %s resets %s", v.planWord, ahead(v.plan.ResetsAt, now))
	}
	return text
}

// actions are the things only the reader can do, each ending in the command.
func actions(views []providerView) []string {
	var out, waiting []string
	for _, p := range views {
		var signedOut, extraUsage []string
		var pinned, parked *accountView
		stale := false
		for i := range p.accounts {
			v := &p.accounts[i]
			switch {
			case v.state == "Signed out":
				signedOut = append(signedOut, v.title)
			case v.state == "Paused" && parked == nil:
				parked = v
			case v.Manual != nil && v.Manual.Kind == "pinned":
				pinned = v
			}
			if v.state == "Held back" {
				if v.plan == nil {
					stale = true
				} else if extraUsageGuard(v.AccountStatus) && *v.Usage.ExtraUsageEnabled {
					extraUsage = append(extraUsage, v.title)
				}
			}
		}
		if len(signedOut) == 1 {
			out = append(out, fmt.Sprintf("%s is signed out. Sign in again: conduit login %s", signedOut[0], p.id))
		} else if len(signedOut) > 1 {
			out = append(out, fmt.Sprintf("%s are signed out. Sign in to each again: conduit login %s", listWords(signedOut), p.id))
		}
		if len(extraUsage) > 0 {
			verb := "is"
			if len(extraUsage) > 1 {
				verb = "are"
			}
			out = append(out, fmt.Sprintf("%s %s held back because paid extra usage is on. Turn it off in your Claude settings, then check: conduit burn", listWords(extraUsage), verb))
		}
		if p.next() != nil {
			continue
		}
		switch {
		case pinned != nil || slices.ContainsFunc(p.accounts, func(v accountView) bool { return v.state == "Set aside" }):
			out = append(out, fmt.Sprintf("A pin keeps the other %s accounts out. Use them again: conduit unpin %s", p.label, p.id))
		case parked != nil:
			out = append(out, fmt.Sprintf("%s is paused. Bring it back: conduit resume %s", parked.title, shellWord(parked.ID)))
		case stale:
			waiting = append(waiting, p.label)
		}
	}
	if len(waiting) > 0 {
		verb := "is"
		if len(waiting) > 1 {
			verb = "are"
		}
		out = append(out, fmt.Sprintf("%s %s held back until Conduit gets a fresh usage reading. Choose Check usage in the dashboard: conduit dashboard", listWords(waiting), verb))
	}
	return out
}

// --- conduit status ---

type healthReply struct {
	EvaluatedAt string `json:"evaluatedAt"`
	Gateway     struct {
		ActiveRequests  int    `json:"activeRequests"`
		ActiveCooldowns int    `json:"activeCooldowns"`
		Draining        bool   `json:"draining"`
		Accounting      string `json:"accounting"`
	} `json:"gateway"`
	Pool pool.PoolHealth `json:"pool"`
}

func runStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Print the health reply as JSON")
	describe(fs, "conduit status [--json]", "Show what is left at each provider, who is first in line, and anything that needs you.",
		"What is left is the average of a provider's accounts. conduit burn shows each of them.")
	_ = fs.Parse(args)

	base := strings.TrimRight(*ctrl, "/")
	raw := mustGET(base, "/api/v1/health")
	if *asJSON {
		fmt.Println(string(raw))
		return
	}
	var health healthReply
	if err := json.Unmarshal(raw, &health); err != nil {
		fatalf("could not read the reply from %s", bareOrigin(base))
	}
	usage, err := readAccounts(base, mustGET(base, "/api/v1/usage"))
	if err != nil {
		fatalf("%v", err)
	}
	var holds []proxy.CooldownInfo
	if health.Gateway.ActiveCooldowns > 0 {
		var availability struct {
			Cooldowns []proxy.CooldownInfo `json:"cooldowns"`
		}
		// The rest of the answer stands without the model names.
		if raw, err := controlGET(base, "/api/v1/availability"); err == nil && json.Unmarshal(raw, &availability) == nil {
			holds = availability.Cooldowns
		}
	}
	writeStatus(os.Stdout, health, usage, holds, bareOrigin(base))
}

func writeStatus(w io.Writer, health healthReply, usage usageReply, holds []proxy.CooldownInfo, dashboard string) {
	now := evaluatedAt(health.EvaluatedAt)
	views := poolViews(usage.Accounts, usage.ProviderNames, now)
	t := table{right: map[int]bool{1: true}}
	for i := range views {
		p := &views[i]
		amount := "Unknown"
		if left, ok := p.left(); ok {
			amount = fmt.Sprintf("%d%% left", left)
		}
		t.add(nil, cell{text: clip(p.label, 24)}, cell{text: amount}, cell{text: p.inLine(now)}, cell{text: p.credits()})
	}
	t.write(w, false)

	needs := actions(views)
	switch {
	case len(views) > 0:
	case health.Pool.Enabled:
		needs = append(needs, "No account is signed in. Open the dashboard to connect one (conduit dashboard), or run conduit login claude")
	default:
		fmt.Fprintln(w, "No subscription accounts here. Requests go to the servers in config.yaml.")
	}
	for _, hold := range holds {
		hold.Model = printable(hold.Model)
		needs = append(needs, fmt.Sprintf("%s is cooling down%s. Try again in %s, or see what else can run: conduit explain %s",
			hold.Model, cooldownCause(hold.Reason), waitTime(hold.RetryAfterSec), shellWord(hold.Model)))
	}
	if health.Pool.ConsecutiveFailures > 0 {
		text := "The last usage check failed"
		if n := health.Pool.ConsecutiveFailures; n > 1 {
			text = fmt.Sprintf("The last %d usage checks failed", n)
		}
		needs = append(needs, text+". Look for the cause: conduit doctor")
	}
	if len(needs) > 0 {
		if len(views) > 0 {
			fmt.Fprintln(w)
		}
		for _, line := range needs {
			fmt.Fprintln(w, asTyped(line))
		}
	}

	if message, _ := accountingCheck(health.Gateway.Accounting, ""); message != "" {
		fmt.Fprintf(w, "\n%s.\n", asTyped(message+". Run conduit doctor to see what to do"))
	}

	var last []string
	if at, err := time.Parse(time.RFC3339, health.Pool.LastSuccessAt); err == nil {
		last = append(last, "Checked "+ago(at, now)+".")
	} else if health.Pool.Enabled {
		last = append(last, "Usage has not been checked yet.")
	}
	if health.Gateway.Draining {
		last = append(last, "Conduit is stopping and takes no new requests.")
	}
	if n := health.Gateway.ActiveRequests; n > 0 {
		last = append(last, countOf(n, "request")+" running.")
	} else {
		last = append(last, "No requests running.")
	}
	fmt.Fprintf(w, "\n%s Dashboard: %s\n", strings.Join(last, " "), dashboard)
}

// cooldownCause turns the recorded status into the reason, when it says one.
func cooldownCause(reason string) string {
	switch {
	case strings.Contains(reason, "HTTP 429"):
		return " after a rate limit (HTTP 429)"
	case strings.Contains(reason, "HTTP 503"):
		return " because its provider was unavailable (HTTP 503)"
	}
	return ""
}

// --- conduit burn ---

func runBurn(args []string) {
	fs := flag.NewFlagSet("burn", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Print the usage reply as JSON")
	used := fs.Bool("used", false, "Show what is used instead of what is left")
	describe(fs, "conduit burn [--used] [--json]",
		"Show every account in burn order: the order Conduit uses them in. At each provider it uses the",
		"account whose weekly allowance resets soonest first, so less is lost when a week ends. A banked",
		"reset that Conduit is to use sooner counts as that date. Accounts without a number are not in line.")
	_ = fs.Parse(args)

	base := strings.TrimRight(*ctrl, "/")
	raw := mustGET(base, "/api/v1/usage")
	if *asJSON {
		fmt.Println(string(raw))
		return
	}
	usage, err := readAccounts(base, raw)
	if err != nil {
		fatalf("%v", err)
	}
	writeBurn(os.Stdout, usage, *used, useColour(os.Stdout))
}

func writeBurn(w io.Writer, usage usageReply, used, colour bool) {
	if len(usage.Accounts) == 0 {
		fmt.Fprintln(w, asTyped("No accounts yet. Connect one in the dashboard (conduit dashboard), or run conduit login claude."))
		return
	}
	now := evaluatedAt(usage.EvaluatedAt)
	amount := func(window *pool.UsageWindow) string {
		if window == nil {
			return "Unknown"
		}
		if used {
			return fmt.Sprintf("%d%%", 100-percentLeft(window.UsedPercent))
		}
		return fmt.Sprintf("%d%%", percentLeft(window.UsedPercent))
	}
	side := "LEFT"
	if used {
		side = "USED"
	}
	t := table{right: map[int]bool{0: true, 3: true, 4: true}, note: 1, inset: 2}
	t.head("", "ACCOUNT", "STATE", "5-HOUR "+side, "WEEK "+side, "RESETS")
	for _, p := range poolViews(usage.Accounts, usage.ProviderNames, now) {
		t.group(providerHeading(usage.ProviderNames, p.id))
		for _, v := range p.accounts {
			five, resets, notes := amount(v.session), "Unknown", v.notes
			if v.noFive {
				five = "None"
			}
			if v.plan != nil && v.plan.ResetsAt != nil {
				resets = ahead(v.plan.ResetsAt, now)
			}
			if v.planWord == "month" {
				notes = append(slices.Clone(notes), "This plan is counted by the month, not the week.")
			}
			if text := v.bankedNote(usage.DryRun, now); text != "" {
				notes = append(slices.Clone(notes), text)
			}
			t.add(notes, cell{text: placeText(v.place)}, cell{text: clip(v.short, 40)}, cell{text: v.state, tone: v.tone},
				cell{text: five}, cell{text: amount(v.plan)}, cell{text: resets})
		}
	}
	t.write(w, colour)
}

func placeText(place int) string {
	if place == 0 {
		return "-"
	}
	return strconv.Itoa(place)
}
