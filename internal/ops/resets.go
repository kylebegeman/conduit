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
	// Reset is the ID of the one to use. Without it, the first to expire is meant.
	Reset string `json:"reset"`
	// On turns automatic use on or off, and LeadMinutes is how long before the end it acts.
	// Without LeadMinutes the saved time stays.
	On          *bool `json:"on"`
	LeadMinutes int   `json:"leadMinutes"`
}

func (s *Server) handleResetsGet(w http.ResponseWriter, r *http.Request) {
	snap := s.accountSnapshot(r)
	accounts := []pool.AccountStatus{}
	for _, a := range snap.Accounts {
		if a.LastReset != nil || a.ResetCredits != nil && (a.ResetCredits.AvailableCount > 0 || a.ResetCredits.Error != "") {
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
	if !errors.As(err, &why) {
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, pool.ErrAccountChanged):
			status = http.StatusConflict
		case errors.Is(err, pool.ErrAccountNotFound):
			status = http.StatusNotFound
		}
		return status, err.Error()
	}
	switch why.Code {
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
		return http.StatusConflict, "A reset was used on " + title + " a moment ago, and it does not show yet. Wait a few minutes before using another"
	case pool.ResetDryRun:
		return http.StatusConflict, "Turn off dry run before using a reset"
	}
	return http.StatusConflict, "OpenAI does not take this reset right now"
}

// cameBack says what a reset did: "63% of the week came back."
func cameBack(use pool.ResetUse) string {
	refilled := int(math.Round(use.Refilled))
	if use.Window == "session" {
		return fmt.Sprintf("%d%% of the 5-hour window came back.", refilled)
	}
	return fmt.Sprintf("%d%% of the week came back. A new week begins with the first request.", refilled)
}

// resetEvent words what became of a banked reset for the activity log.
func resetEvent(e pool.ResetEvent, title string) telemetry.ActivityEvent {
	ev := telemetry.ActivityEvent{Severity: "info", Category: "account"}
	if e.Kind == pool.ResetWasUsed {
		ev.Title, ev.Detail = "A banked reset refilled "+title, cameBack(e.Use)
		switch {
		case !e.Use.Automatic:
		case e.Why == pool.ResetUsedUp:
			ev.Detail += " Conduit used it at once, because the account was used up and waiting would have given back less."
		default:
			ev.Detail += " Conduit used it just before it expired."
		}
		return ev
	}
	ev.Title = "A banked reset on " + title + " expired"
	if e.Count > 1 {
		ev.Title = fmt.Sprintf("%d banked resets on %s expired", e.Count, title)
	}
	switch {
	case !e.Automatic:
		ev.Severity, ev.Detail = "warn", "Conduit can use them before that happens. Turn it on under Settings, Routing."
	case e.Doubt == pool.DoubtNothingUsed:
		ev.Detail = "Nothing had been used, so there was nothing to refill."
	case e.Doubt == pool.DoubtLasts:
		ev.Detail = "What was left would last until the week resets by itself. Using the reset would only have moved that date back."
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
	if s.demo {
		s.demoMu.Lock()
		s.demoSettings = &settings
		s.demoPolicyVersion++
		s.demoMu.Unlock()
	} else if _, err := s.pool.UpdateSettings(settings, snap.SettingsRevision); err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "conflict") {
			status = http.StatusConflict
		}
		fail(status, err.Error())
		return
	}
	summary := "Banked resets are left to you"
	if settings.UseBankedResets {
		summary = "Conduit uses banked resets before they expire"
	}
	if s.telemetry != nil && !s.demo {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Severity: "info", Category: "policy", Title: summary})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "summary": summary, "automatic": settings.UseBankedResets, "leadMinutes": settings.BankedResetLeadMinutes})
}

// demoReset is a reset the reader used in the demo, or that the demo used by itself.
type demoReset struct {
	scenario, account string
	at                time.Time
	use               pool.ResetUse
	why               string
}

func (s *Server) useDemoReset(r *http.Request, a pool.AccountStatus, id string) (pool.ResetUse, error) {
	info := a.ResetCredits
	if info == nil || len(info.Resets) == 0 {
		return pool.ResetUse{}, &pool.ResetError{Code: pool.ResetNone}
	}
	i := 0
	if id != "" {
		if i = slices.IndexFunc(info.Resets, func(b pool.BankedReset) bool { return b.ID == id }); i < 0 {
			return pool.ResetUse{}, &pool.ResetError{Code: pool.ResetNone}
		}
	}
	if a.Usage == nil || a.Usage.Weekly == nil || a.Usage.Weekly.UsedPercent <= 0 {
		return pool.ResetUse{}, &pool.ResetError{Code: pool.ResetNothingUsed}
	}
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	return s.demoResetLocked(strings.TrimSpace(r.URL.Query().Get("scenario")), a, info.Resets[i].ID, "", s.nowFn()).use, nil
}

func (s *Server) demoResetLocked(scenario string, a pool.AccountStatus, id, why string, now time.Time) demoReset {
	done := demoReset{scenario: scenario, account: a.Name, at: now, why: why, use: pool.ResetUse{
		ID: id, At: now.UTC().Format(time.RFC3339), Automatic: why != "", Window: "weekly", Refilled: a.Usage.Weekly.UsedPercent,
	}}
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
			a.ResetCredits = demoBalance(info.CheckedAt, left)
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
		ev := resetEvent(pool.ResetEvent{Kind: pool.ResetWasUsed, Account: a.Name, Use: use, Why: done.why}, cmp.Or(a.DisplayName, a.Name))
		ev.ID, ev.At = "ev-reset-"+use.ID, use.At
		data.Activity = append([]telemetry.ActivityEvent{ev}, data.Activity...)
	}
}

func demoBalance(checkedAt string, resets []pool.BankedReset) *pool.ResetCreditsInfo {
	info := &pool.ResetCreditsInfo{CheckedAt: checkedAt, AvailableCount: len(resets), Resets: resets}
	if len(resets) > 0 {
		info.NextCreditID, info.NextExpiresAt = resets[0].ID, resets[0].ExpiresAt
	}
	return info
}

// demoResetExpiry is when the sample resets end. One ends before its account's week does.
func demoResetExpiry(account string, n int, now time.Time) time.Time {
	if account == "codex-pro.json" {
		return now.Add(38 * time.Hour)
	}
	return now.Add(time.Duration(11+9*n) * 24 * time.Hour)
}
