package ops

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Banked resets: what there is, using one now, and letting Conduit use them before they
// expire. The dashboard, the CLI and agents all use this one endpoint.

// resetRequest is the body of POST /api/v1/resets.
type resetRequest struct {
	// Op is "use" or "automatic".
	Op string `json:"op"`
	// Account names the account whose reset to use: its id, its email or its display name.
	Account string `json:"account"`
	// Reset is the ID of the one to use. It has to be named, so that a repeated request cannot
	// use another one.
	Reset string `json:"reset"`
	// On turns automatic use on or off, and LeadMinutes is how long before the end it acts.
	// Without LeadMinutes the saved time stays.
	On          *bool `json:"on"`
	LeadMinutes int   `json:"leadMinutes"`
	// Named are the accounts that somebody has been told would be refilled at once, or "*".
	Named []string `json:"named"`
}

func (s *Server) handleResetsGet(w http.ResponseWriter, r *http.Request) {
	snap := s.accountSnapshot(r)
	accounts := []pool.AccountStatus{}
	for _, a := range snap.Accounts {
		// An account that could not be read is listed too. Leaving it out would say it has none.
		unread := a.Provider == pool.ProviderCodex && (a.ResetCredits == nil || a.ResetCredits.Error != "" || a.Usage == nil || a.Usage.ResetCountUnknown)
		if unread || a.LastReset != nil || a.ResetCredits != nil && a.ResetCredits.AvailableCount > 0 {
			accounts = append(accounts, a)
		}
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{
		"version":       1,
		"service":       s.serviceName,
		"evaluatedAt":   s.nowFn().UTC().Format(time.RFC3339),
		"automatic":     snap.Settings.UseBankedResets,
		"leadMinutes":   leadMinutes(snap.Settings),
		"dryRun":        snap.Settings.DryRun,
		"accounts":      accounts,
		"titles":        snap.Titles(),
		"providerNames": snap.ProviderNames,
	})
}

func leadMinutes(settings pool.PolicySettings) int {
	return cmp.Or(settings.BankedResetLeadMinutes, pool.DefaultResetLeadMinutes)
}

func (s *Server) handleResetsPost(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, message string) { writeJSON(w, status, map[string]any{"error": message}) }
	var req resetRequest
	if err := readJSONBody(r, &req); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	if !s.demo && s.pool == nil {
		fail(http.StatusBadRequest, "pool controller is not enabled")
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Op)) {
	case "use":
		s.useReset(w, r, req)
	case "automatic":
		s.setAutomaticResets(w, r, req)
	default:
		fail(http.StatusBadRequest, "op must be use or automatic")
	}
}

func (s *Server) useReset(w http.ResponseWriter, r *http.Request, req resetRequest) {
	snap := s.accountSnapshot(r)
	account, err := snap.FindActiveAccount(req.Account)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	title := snap.Titles()[account.Name]
	var use pool.ResetUse
	if s.demo {
		use, err = s.useDemoReset(r, account, strings.TrimSpace(req.Reset))
	} else {
		_, use, err = s.pool.UseReset(r.Context(), account.Name, strings.TrimSpace(req.Reset))
	}
	if err != nil {
		status, message := resetRefusal(err, title)
		writeJSON(w, status, map[string]any{"error": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accepted": true, "account": account.Name, "use": use, "summary": "A banked reset refilled " + title, "detail": cameBack(use),
	})
}

// resetRefusal says why a reset was not used, and what became of it.
func resetRefusal(err error, title string) (int, string) {
	var why *pool.ResetError
	switch {
	case errors.As(err, &why):
	case errors.Is(err, pool.ErrAccountChanged):
		return http.StatusConflict, err.Error()
	case errors.Is(err, pool.ErrAccountNotFound):
		return http.StatusNotFound, err.Error()
	default: // Nothing was sent, so this is not the 502 that says it may have been used.
		return http.StatusServiceUnavailable, "Conduit could not reach " + title + " just now, so it used nothing. Try again in a minute"
	}
	switch why.Code {
	case pool.ResetUnnamed:
		return http.StatusBadRequest, "name the reset to use. GET /api/v1/resets lists them by ID"
	case pool.ResetNone:
		return http.StatusConflict, title + " has no such reset. It was used, or it has expired"
	case pool.ResetUnread:
		return http.StatusServiceUnavailable, "Conduit could not read " + title + " just now, so it used nothing. Try again in a minute"
	case pool.ResetNothingUsed:
		return http.StatusConflict, "There is nothing to refill on " + title + " yet. The reset is still there"
	case pool.ResetTooEarly:
		return http.StatusConflict, "OpenAI takes a reset once more than 20% of an allowance is used, or in its last 48 hours. This one is still there"
	case pool.ResetWaiting:
		return http.StatusServiceUnavailable, "OpenAI did not use the reset. It is still there. Try again in a minute"
	case pool.ResetSignedOut:
		return http.StatusConflict, "OpenAI did not accept the sign-in of " + title + ". Sign in again first"
	case pool.ResetUnconfirmed:
		return http.StatusBadGateway, "The answer from OpenAI got lost. Conduit is checking whether the reset was used. Look here again before you try another"
	case pool.ResetSettling:
		return http.StatusConflict, "A reset was used on " + title + " within the last hour, or may have been, and OpenAI does not show it yet. Another one now could be wasted. Try again in a few minutes"
	case pool.ResetUnsaved:
		return http.StatusServiceUnavailable, "Conduit could not write down what it was about to do, so it used nothing. Check that its disk has room"
	case pool.ResetDryRun:
		return http.StatusConflict, "Turn off dry run before using a reset"
	}
	return http.StatusConflict, "OpenAI does not take this reset right now"
}

// cameBack says what a reset did: "63% of the week came back."
func cameBack(use pool.ResetUse) string {
	refilled := int(math.Round(use.Refilled))
	switch use.Window {
	case "session":
		return fmt.Sprintf("%d%% of the 5-hour window came back.", refilled)
	case "monthly":
		return fmt.Sprintf("%d%% of the month came back, and a new month has begun.", refilled)
	}
	return fmt.Sprintf("%d%% of the week came back, and a new week has begun.", refilled)
}

// timeLeft is how long a reset still had when it was used: "just", "20 minutes", "2 days".
func timeLeft(use pool.ResetUse) string {
	at, err := time.Parse(time.RFC3339, use.At)
	ends, bad := time.Parse(time.RFC3339, use.ExpiresAt)
	left := ends.Sub(at)
	if err != nil || bad != nil || left <= 15*time.Minute {
		return "just"
	}
	n, unit := int(math.Round(left.Minutes())), "minute"
	if left >= 36*time.Hour {
		n, unit = int(math.Round(left.Hours()/24)), "day"
	} else if left >= 90*time.Minute {
		n, unit = int(math.Round(left.Hours())), "hour"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// resetEvent words what became of a banked reset for the activity log.
func resetEvent(e pool.ResetEvent, title string) telemetry.ActivityEvent {
	ev := telemetry.ActivityEvent{Severity: "info", Category: "account"}
	if e.Kind == pool.ResetWasUsed {
		ev.Title, ev.Detail = "A banked reset refilled "+title, cameBack(e.Use)
		switch {
		case !e.Use.Automatic:
		case e.Use.Why == pool.ResetUsedUp:
			ev.Detail += " Conduit used it at once, because the account was used up and waiting would have given back less."
		default:
			ev.Detail += " Conduit used it " + timeLeft(e.Use) + " before it expired."
		}
		return ev
	}
	ev.Title = "A banked reset on " + title + " expired"
	if e.Count > 1 {
		ev.Title = fmt.Sprintf("%d banked resets on %s expired", e.Count, title)
	}
	switch {
	case !e.Automatic:
		ev.Severity, ev.Detail = "warn", "Conduit can use them before that happens. Turn it on under Settings, Routing and spending."
	case e.DryRun:
		ev.Severity, ev.Detail = "warn", "A dry run was on, and Conduit uses none during one."
	case e.Doubt == pool.DoubtNothingUsed:
		ev.Detail = "Nothing had been used, so there was nothing to refill."
	case e.Doubt == pool.DoubtLasts:
		ev.Detail = "What was left would last until the week resets by itself. Using the reset would only have moved that date back."
	case e.Doubt == pool.DoubtSettling:
		ev.Detail = "Another one had been used shortly before, and OpenAI's figures did not show that yet."
	default:
		ev.Severity, ev.Detail = "warn", "Conduit could not use it in time."
	}
	return ev
}

func (s *Server) setAutomaticResets(w http.ResponseWriter, r *http.Request, req resetRequest) {
	fail := func(status int, message string) { writeJSON(w, status, map[string]any{"error": message}) }
	if req.On == nil {
		fail(http.StatusBadRequest, "on must be true or false")
		return
	}
	snap := s.accountSnapshot(r)
	settings := snap.Settings
	settings.UseBankedResets = *req.On
	if req.LeadMinutes != 0 {
		settings.BankedResetLeadMinutes = req.LeadMinutes
	}
	settings.BankedResetLeadMinutes = leadMinutes(settings)
	if settings.BankedResetLeadMinutes < pool.DefaultResetLeadMinutes || settings.BankedResetLeadMinutes > pool.MaxResetLeadMinutes {
		fail(http.StatusBadRequest, "choose between 5 minutes and 48 hours")
		return
	}
	if s.refillsUntold(w, snap, settings, req.Named) {
		return
	}
	if s.demo {
		s.demoMu.Lock()
		s.demoSettings = &settings
		s.demoPolicyVersion++
		s.demoMu.Unlock()
	} else if err := s.pool.SetBankedResets(settings.UseBankedResets, settings.BankedResetLeadMinutes); err != nil {
		fail(http.StatusInternalServerError, err.Error())
		return
	}
	summary := "Banked resets are left to you"
	switch {
	case settings.UseBankedResets && settings.DryRun:
		summary = "Conduit will use banked resets before they expire once the dry run is off"
	case settings.UseBankedResets:
		summary = "Conduit uses banked resets before they expire"
	}
	if s.telemetry != nil && !s.demo {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Severity: "info", Category: "policy", Title: summary})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "summary": summary, "automatic": settings.UseBankedResets, "leadMinutes": settings.BankedResetLeadMinutes})
}

// refillsUntold stops a change of settings that would use banked resets in the same second,
// unless whoever asks for it knows all of these accounts.
func (s *Server) refillsUntold(w http.ResponseWriter, snap pool.PoolSnapshot, settings pool.PolicySettings, named []string) bool {
	if !s.demo {
		return askFirst(w, snap, s.pool.RefilledAtOnce(settings), named)
	}
	return askFirst(w, snap, demoRefills(snap, settings, s.currentOverrides(), s.nowFn()), named)
}

// rulesRefillUntold is the same for a change of the manual rules: a pin that is removed, or a
// pause that ends, can leave an account used up and in line.
func (s *Server) rulesRefillUntold(w http.ResponseWriter, snap pool.PoolSnapshot, rules []pool.Override, named []string) bool {
	if !s.demo {
		return askFirst(w, snap, s.pool.RefilledByRules(rules), named)
	}
	return askFirst(w, snap, demoRefills(snap, snap.Settings, rules, s.nowFn()), named)
}

func demoRefills(snap pool.PoolSnapshot, settings pool.PolicySettings, rules []pool.Override, now time.Time) (names []string) {
	manual := pool.ManualRules(snap.Accounts, rules, now)
	for _, a := range snap.Accounts {
		next := a
		next.Manual = manual[a.Name]
		if next.ResetPlanWith(settings, now).Due(now) && !a.ResetPlanWith(snap.Settings, now).Due(now) {
			names = append(names, a.Name)
		}
	}
	return names
}

// askFirst answers HTTP 428 when a change would use banked resets that nobody has been told
// about. Nothing can take that back, so the page, the terminal and an agent all have to say
// that they know.
func askFirst(w http.ResponseWriter, snap pool.PoolSnapshot, names, named []string) bool {
	untold := slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(named, name) && !slices.Contains(named, "*") })
	if !untold {
		return false
	}
	titles, atOnce, words := snap.Titles(), []map[string]string{}, []string{}
	for _, name := range names {
		atOnce, words = append(atOnce, map[string]string{"account": name, "title": titles[name]}), append(words, titles[name])
	}
	writeJSON(w, http.StatusPreconditionRequired, map[string]any{
		"error": "This uses a banked reset on " + andWords(words) + " now, and that cannot be undone", "atOnce": atOnce,
	})
	return true
}

// andWords lists names as people do: "A", "A and B", "A, B and C".
func andWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// demoReset is a reset the reader used in the demo, or that the demo used by itself.
type demoReset struct {
	scenario, account string
	at                time.Time
	use               pool.ResetUse
}

func (s *Server) useDemoReset(r *http.Request, a pool.AccountStatus, id string) (pool.ResetUse, error) {
	refuse := func(code string) (pool.ResetUse, error) { return pool.ResetUse{}, &pool.ResetError{Code: code} }
	if id == "" {
		return refuse(pool.ResetUnnamed)
	}
	if a.ResetCredits == nil || !slices.ContainsFunc(a.ResetCredits.Resets, func(b pool.BankedReset) bool { return b.ID == id }) {
		return refuse(pool.ResetNone)
	}
	if s.demoFor(r).Pool.Settings.DryRun {
		return refuse(pool.ResetDryRun)
	}
	if a.Usage == nil || a.Usage.Weekly == nil || a.Usage.Weekly.UsedPercent <= 0 {
		return refuse(pool.ResetNothingUsed)
	}
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	return s.demoResetLocked(strings.TrimSpace(r.URL.Query().Get("scenario")), a, id, "", s.nowFn()).use, nil
}

func (s *Server) demoResetLocked(scenario string, a pool.AccountStatus, id, why string, now time.Time) demoReset {
	done := demoReset{scenario: scenario, account: a.Name, at: now, use: pool.ResetUse{
		ID: id, At: now.UTC().Format(time.RFC3339), Automatic: why != "", Why: why, Window: "weekly", Refilled: a.Usage.Weekly.UsedPercent,
	}}
	for _, b := range a.ResetCredits.Resets {
		if b.ID == id {
			done.use.ExpiresAt = b.ExpiresAt
		}
	}
	s.demoResets = append(s.demoResets, done)
	return done
}

// applyDemoReset shows an account after its reset: full, one reset fewer, and in a new week.
func applyDemoReset(data *DemoData, done demoReset) {
	for i := range data.Pool.Accounts {
		a := &data.Pool.Accounts[i]
		if a.Name != done.account || a.Usage == nil || a.Usage.Weekly == nil {
			continue
		}
		u := *a.Usage
		week := pool.UsageWindow{ResetsAt: ptrI64(done.at.Add(7 * 24 * time.Hour).UnixMilli())}
		u.Weekly = &week
		if u.Session != nil {
			session := *u.Session
			session.UsedPercent = 0
			u.Session = &session
		}
		if info := a.ResetCredits; info != nil {
			left := slices.DeleteFunc(slices.Clone(info.Resets), func(b pool.BankedReset) bool { return b.ID == done.use.ID })
			a.ResetCredits = balanceOf(info.CheckedAt, left)
			u.BankedResets = a.ResetCredits.AvailableCount
		}
		use := done.use
		a.Usage, a.LastReset = &u, &use
		if points := data.HistoryByAcct[a.Name]; len(points) > 0 {
			last := &points[len(points)-1]
			last.WeeklyUsed, last.WeeklyRst = ptrF64(0), week.ResetsAt
			if last.SessionUsed != nil {
				last.SessionUsed = ptrF64(0)
			}
		}
		ev := resetEvent(pool.ResetEvent{Kind: pool.ResetWasUsed, Account: a.Name, Use: use}, cmp.Or(a.DisplayName, a.Name))
		ev.ID, ev.At = "ev-reset-"+use.ID, use.At
		data.Activity = append([]telemetry.ActivityEvent{ev}, data.Activity...)
	}
}

// unnamedResets is a balance for an export: when the resets end, which the burn order goes by,
// and none of their IDs.
func unnamedResets(info *pool.ResetCreditsInfo, failure func(string) string) *pool.ResetCreditsInfo {
	if info == nil {
		return nil
	}
	var resets []pool.BankedReset
	for i, r := range info.Resets {
		resets = append(resets, pool.BankedReset{ID: fmt.Sprintf("reset-%d", i+1), ExpiresAt: r.ExpiresAt})
	}
	safe := balanceOf(info.CheckedAt, resets)
	safe.AvailableCount, safe.Error = info.AvailableCount, failure(info.Error)
	return safe
}

func balanceOf(checkedAt string, resets []pool.BankedReset) *pool.ResetCreditsInfo {
	info := &pool.ResetCreditsInfo{CheckedAt: checkedAt, AvailableCount: len(resets), Resets: resets}
	if len(resets) > 0 {
		info.NextCreditID, info.NextExpiresAt = resets[0].ID, resets[0].ExpiresAt
	}
	return info
}

// demoResetExpiry is when the sample resets end. Two of them end before their account's week
// does. On the first of these enough is left. The other, in the large pools, is worth using.
func demoResetExpiry(account string, n int, now time.Time) time.Time {
	switch account {
	case "codex-pro.json":
		return now.Add(38 * time.Hour)
	case "codex-04.json":
		return now.Add(30 * time.Hour)
	}
	return now.Add(time.Duration(11+9*n) * 24 * time.Hour)
}
