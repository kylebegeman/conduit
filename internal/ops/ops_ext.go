package ops

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func (s *Server) currentWatches() []pool.ModelWatch {
	if s.demo {
		s.demoMu.Lock()
		defer s.demoMu.Unlock()
		out := make([]pool.ModelWatch, len(s.demoWatches))
		copy(out, s.demoWatches)
		return out
	}
	if s.pool != nil {
		return s.pool.Watches()
	}
	return []pool.ModelWatch{}
}

func (s *Server) handleV1ServiceTier(w http.ResponseWriter, r *http.Request) {
	nowISO := s.nowFn().UTC().Format(time.RFC3339)
	session := strings.TrimSpace(r.URL.Query().Get("session"))
	sinceMs, _ := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("since")), 10, 64)

	if s.demo {
		var dec *telemetry.ServiceTierDecision
		if session == "demo" && s.serviceName != "switchboard" {
			obs := "priority"
			dec = &telemetry.ServiceTierDecision{
				Model:          "gpt-5.4",
				Requested:      "priority",
				Effective:      "priority",
				Observed:       &obs,
				MetadataStatus: "matched",
				At:             s.nowFn().UnixMilli(),
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"version":     1,
			"service":     s.serviceName,
			"evaluatedAt": nowISO,
			"decision":    dec,
		})
		return
	}

	var dec *telemetry.ServiceTierDecision
	if s.telemetry != nil && session != "" {
		if s.serviceName == "switchboard" {
			dec = s.telemetry.LookupLoomTier(session, sinceMs)
		} else {
			dec = s.telemetry.LookupServiceTier(session, sinceMs)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": nowISO,
		"decision":    dec,
	})
}

func (s *Server) handleV1Readiness(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	nowISO := now.UTC().Format(time.RFC3339)
	qModel := strings.TrimSpace(r.URL.Query().Get("model"))
	qClient := strings.TrimSpace(r.URL.Query().Get("client"))
	qProvider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))

	var demoData DemoData
	if s.demo {
		demoData = s.demoFor(r)
	}

	holds := demoData.Cooldowns
	if !s.demo && s.cooldowns != nil {
		holds = s.cooldowns.ListActive()
	}
	var cooling map[string]proxy.CooldownInfo
	if len(holds) > 0 {
		cooling = make(map[string]proxy.CooldownInfo, len(holds))
		for _, cd := range holds {
			cooling[cd.Model] = cd
		}
	}
	direct := "" // the server that takes this model without an account
	if qModel != "" && !s.demo && s.router != nil {
		if up, err := s.router.Resolve(qModel); err == nil && !up.Pooled {
			direct = up.Name
		}
	}
	var matched *pool.ModelAvailability
	reply := func(ready bool, reasonCode, explanation string, creditOnly bool, extra map[string]any) {
		payload := map[string]any{
			"version":     1,
			"service":     s.serviceName,
			"evaluatedAt": nowISO,
			"client":      qClient,
			"provider":    qProvider,
			"model":       qModel,
			"ready":       ready,
			"reasonCode":  reasonCode,
			"explanation": explanation,
			"creditOnly":  creditOnly,
			"detail":      matched,
		}
		if matched != nil && len(matched.Alternatives) > 0 {
			payload["alternatives"] = matched.Alternatives
		}
		if direct != "" {
			payload["upstream"] = direct
		}
		for k, v := range extra {
			payload[k] = v
		}
		writeJSON(w, http.StatusOK, payload)
	}

	// 1. Maintenance drain check
	if !s.demo && s.policies != nil && s.policies.IsDraining() {
		reply(false, "maintenance", "Conduit is draining active requests for maintenance.", false, nil)
		return
	}

	if cd, ok := cooling[qModel]; qModel != "" && ok {
		reply(false, "cooldown", fmt.Sprintf("%s is cooling down (%s).", qModel, cd.Reason), false, map[string]any{
			"retryAfterSeconds": cd.RetryAfterSec,
			"cooldownUntil":     cd.Until,
		})
		return
	}

	// Check the minimum admission hold as well as the current ledger.
	var client *policy.Client
	if !s.demo && s.policies != nil {
		var refusal *policy.RefusalError
		client, refusal = s.policies.ClientReadiness(qClient)
		if refusal != nil {
			code := refusal.Reason
			if code == "requests" || code == "tokens" {
				code += "_budget"
			}
			reply(false, code, refusal.Message, false, nil)
			return
		}
	} else if qClient != "" {
		pol, found := demoData.ClientPols.Clients[qClient]
		if !found {
			reply(false, "unknown_client", fmt.Sprintf("Client %q is not configured.", qClient), false, nil)
			return
		}
		client = &policy.Client{Name: qClient, AllowedModels: pol.AllowedModels, Credits: pol.Credits, TokensPerDay: pol.TokensPerDay, MaxOutputTokens: pol.MaxOutputTokens}
		counter := demoData.ClientLedger.Clients[qClient]
		switch {
		case pol.MaxConcurrent > 0 && counter.Active >= pol.MaxConcurrent:
			reply(false, "concurrency", fmt.Sprintf("Concurrency limit reached for client %q.", qClient), false, nil)
			return
		case pol.RequestsPerDay > 0 && counter.Requests >= pol.RequestsPerDay:
			reply(false, "requests_budget", fmt.Sprintf("Daily UTC request budget exhausted for client %q.", qClient), false, nil)
			return
		case pol.TokensPerDay > 0 && (counter.Tokens >= pol.TokensPerDay || counter.ReservedTokens > pol.TokensPerDay-counter.Tokens-client.TokenReserve(0)):
			reply(false, "tokens_budget", fmt.Sprintf("Daily UTC token budget exhausted for client %q.", qClient), false, nil)
			return
		}
	}
	preserveCredits := client != nil && client.Credits == "preserve"
	if qModel != "" && client != nil {
		if _, refusal := client.ValidateModel(qModel); refusal != nil {
			reply(false, refusal.Type, refusal.Message, false, nil)
			return
		}
	}
	// A local route can share a public ID with a pooled model. Only apply
	// the account's restrictions when this request would reach the pool.
	pooled := func(id string) (bool, bool) {
		if s.demo || s.router == nil {
			return s.demo || s.pool != nil, false
		}
		up, err := s.router.Resolve(id)
		if err != nil {
			return false, false
		}
		return up.Pooled, up.Embedded
	}
	eligible := func(m pool.ModelAvailability) bool {
		inPool, embedded := pooled(m.ID)
		if !inPool {
			return false
		}
		if client != nil {
			forwarded, refusal := client.ValidateModel(m.ID)
			if refusal != nil || embedded && forwarded != m.ID && !strings.EqualFold(forwarded, string(m.Provider)+"/"+m.ID) {
				return false
			}
		}
		return true
	}
	// Allowance that could end before Conduit notices is not for a client without credits.
	couldSpend := func(id string) bool {
		if !preserveCredits || s.demo || s.pool == nil {
			return false
		}
		blocked, _ := s.pool.CreditPreserveBlocked(id, now)
		return blocked
	}
	var models []pool.ModelAvailability
	if qModel != "" {
		var candidate pool.ModelAvailability
		found := false
		if s.demo {
			for _, m := range demoData.Availability {
				if m.ID == qModel {
					candidate, found = m, true
					break
				}
			}
		} else if s.pool != nil {
			candidate, found = s.pool.ModelAvailability(qModel, now)
		}
		if found && (qProvider == "" || string(candidate.Provider) == qProvider) && eligible(candidate) {
			// Filter same-provider suggestions without changing the cached catalog.
			alternatives := candidate.Alternatives
			candidate.Alternatives = nil
			for _, id := range alternatives {
				if _, held := cooling[id]; !held && eligible(pool.ModelAvailability{ID: id, Provider: candidate.Provider}) {
					candidate.Alternatives = append(candidate.Alternatives, id)
				}
			}
			matched = &candidate
		}
	} else if s.demo {
		models = demoData.Availability
	} else if s.pool != nil {
		models = s.pool.Availability(now)
	}

	// 4. Pool availability check
	if matched != nil {
		switch matched.State {
		case "available":
			if couldSpend(matched.ID) {
				reply(false, "credits_preserve", "The next request could draw on paid credits, and this client may not spend them.", false, nil)
				return
			}
			reply(true, "ready", matched.Reason, false, nil)
			return
		case "restricted":
			if preserveCredits {
				reply(false, "credits_preserve", "Only paid credits are left for this model, and this client may not spend them.", true, nil)
				return
			}
			reply(true, "ready_credits", matched.Reason, true, nil)
			return
		default:
			extra := map[string]any{}
			if matched.NextResetAt != nil {
				extra["nextResetAt"] = *matched.NextResetAt
			}
			reply(false, "pool_"+matched.State, matched.Reason, false, extra)
			return
		}
	}

	if qModel != "" {
		if inPool, _ := pooled(qModel); inPool || qProvider != "" {
			reply(false, "model_not_found", fmt.Sprintf("No connected account offers %s.", qModel), false, nil)
			return
		}
	} else if qProvider != "" {
		label := s.providerNames().Label(pool.Provider(qProvider))
		creditOnly := false
		for _, m := range models {
			if string(m.Provider) != qProvider || !eligible(m) {
				continue
			}
			if _, held := cooling[m.ID]; held {
				continue
			}
			if m.State == "available" && !couldSpend(m.ID) {
				reply(true, "ready", fmt.Sprintf("%s has eligible capacity.", label), false, nil)
				return
			}
			if m.State == "restricted" && !preserveCredits {
				creditOnly = true
			}
		}
		if creditOnly {
			reply(true, "ready_credits", fmt.Sprintf("%s has credit-backed capacity.", label), true, nil)
		} else {
			reply(false, "provider_unavailable", fmt.Sprintf("No %s models are currently eligible.", label), false, nil)
		}
		return
	}

	reply(true, "ready", "Ready.", false, nil)
}

func (s *Server) handleV1WatchesGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": s.nowFn().UTC().Format(time.RFC3339),
		"watches":     s.currentWatches(),
	})
}

func (s *Server) handleV1WatchesPost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model        string `json:"model"`
		AllowCredits bool   `json:"allowCredits"`
		Note         string `json:"note"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	model := strings.TrimSpace(body.Model)
	if model == "" || len(model) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid model ID is required"})
		return
	}

	if s.demo {
		d := s.demoFor(r)
		cooling := false
		for _, cd := range d.Cooldowns {
			if cd.Model == model {
				cooling = true
				break
			}
		}
		for _, m := range d.Availability {
			if m.ID == model && !cooling {
				if m.State == "available" || (body.AllowCredits && m.State == "restricted") {
					writeJSON(w, http.StatusConflict, map[string]any{
						"error": fmt.Sprintf("model %q is already %s (%s)", model, m.State, m.Reason),
					})
					return
				}
				break
			}
		}
		s.demoMu.Lock()
		for _, existing := range s.demoWatches {
			if existing.Model == model {
				watches := append([]pool.ModelWatch(nil), s.demoWatches...)
				s.demoMu.Unlock()
				writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "watch": existing, "watches": watches})
				return
			}
		}
		watch := pool.ModelWatch{
			Model:        model,
			CreatedAt:    s.nowFn().UTC().Format(time.RFC3339),
			Note:         strings.TrimSpace(body.Note),
			AllowCredits: body.AllowCredits,
		}
		s.demoWatches = append(s.demoWatches, watch)
		watches := append([]pool.ModelWatch(nil), s.demoWatches...)
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "watch": watch, "watches": watches})
		return
	}

	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	watch, err := s.pool.AddWatch(model, body.AllowCredits, body.Note)
	if err != nil {
		status := http.StatusBadRequest
		if err == pool.ErrSaveMetadata {
			status = http.StatusInternalServerError
		} else if strings.Contains(err.Error(), "already") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	if s.telemetry != nil {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{
			Severity: "info",
			Category: "watch",
			Title:    fmt.Sprintf("You will be told when %s can run again", watch.Model),
			Detail:   watch.Note,
			Model:    watch.Model,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accepted": true,
		"watch":    watch,
		"watches":  s.pool.Watches(),
	})
}

func (s *Server) handleV1WatchesDelete(w http.ResponseWriter, r *http.Request) {
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	if model == "" && r.Body != nil {
		var body struct {
			Model string `json:"model"`
		}
		if err := readJSONBody(r, &body); err == nil {
			model = strings.TrimSpace(body.Model)
		}
	}
	if model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "model is required"})
		return
	}

	if s.demo {
		s.demoMu.Lock()
		kept := make([]pool.ModelWatch, 0, len(s.demoWatches))
		removed := false
		for _, item := range s.demoWatches {
			if item.Model == model {
				removed = true
				continue
			}
			kept = append(kept, item)
		}
		s.demoWatches = kept
		watches := append([]pool.ModelWatch(nil), s.demoWatches...)
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "removed": removed, "watches": watches})
		return
	}

	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	removed, err := s.pool.RemoveWatch(model)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accepted": true,
		"removed":  removed,
		"watches":  s.pool.Watches(),
	})
}

func (s *Server) handleAccountName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Account     string  `json:"account"`
		DisplayName *string `json:"displayName"`
		Name        *string `json:"name"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	rawName := ""
	switch {
	case body.DisplayName != nil:
		rawName = *body.DisplayName
	case body.Name != nil:
		rawName = *body.Name
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "displayName is required"})
		return
	}
	clean, err := pool.ValidateDisplayName(rawName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	if s.demo {
		acct, err := s.demoFor(r).Pool.FindAccount(body.Account)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		s.demoMu.Lock()
		if s.demoDisplayNames == nil {
			s.demoDisplayNames = map[string]string{}
		}
		if clean == "" {
			delete(s.demoDisplayNames, acct.Name)
		} else {
			s.demoDisplayNames[acct.Name] = clean
		}
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"accepted":    true,
			"account":     acct.Name,
			"displayName": clean,
		})
		return
	}

	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	titles := s.pool.Snapshot().Titles() // The log tells what it was called until now.
	resolved, err := s.pool.SetDisplayName(body.Account, clean)
	if err != nil {
		status := http.StatusBadRequest
		if err == pool.ErrSaveMetadata {
			status = http.StatusInternalServerError
		} else if errors.Is(err, pool.ErrAccountNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	if s.telemetry != nil {
		title := titleOf(titles, resolved) + " has its original name again"
		if clean != "" {
			title = fmt.Sprintf("%s is now called %s", titleOf(titles, resolved), clean)
		}
		s.telemetry.RecordActivity(telemetry.ActivityEvent{
			Severity: "info",
			Category: "account",
			Title:    title,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accepted":    true,
		"account":     resolved,
		"displayName": clean,
	})
}

func (s *Server) handleAccountConnect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		Action      string `json:"action"` // start | status | callback | cancel | remove | archive | restore
		Provider    string `json:"provider"`
		Name        string `json:"name"`
		State       string `json:"state"`
		CallbackURL string `json:"callbackUrl"`
		Account     string `json:"account"`
		// Receive asks Conduit to wait for the browser redirect itself. The CLI runs its
		// own receiver and leaves this out.
		Receive bool `json:"receive"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "archive" || action == "restore" {
		s.changeArchive(w, r, body.Account, action == "archive")
		return
	}
	if s.demo {
		s.demoConnect(w, r, action, body.Provider, body.State)
		return
	}
	if s.pool == nil || s.pool.Management() == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account management is not configured"})
		return
	}
	mgmt := s.pool.Management()

	switch action {
	case "start":
		prov := strings.ToLower(strings.TrimSpace(body.Provider))
		if !pool.IsValidProvider(prov) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "provider must be claude, codex, antigravity, or xai"})
			return
		}
		label, err := pool.ValidateDisplayName(body.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		before := map[string]accountBefore{}
		snap := s.pool.Snapshot()
		for _, a := range snap.Accounts {
			before[a.Name] = accountHere
		}
		for _, a := range snap.ArchivedAccounts {
			before[a.Name] = accountArchived
		}
		authURL, state, userCode, err := mgmt.StartLogin(r.Context(), pool.Provider(prov), label)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		lasts := mgmt.LoginLasts(state)
		s.signInNotes.keep(state, lasts, before)
		if body.Receive {
			go s.followSignIn(state, lasts)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"accepted": true,
			"provider": prov,
			"authUrl":  authURL,
			"state":    state,
			"userCode": userCode,
			"lasts":    int(lasts.Seconds()),
			"callback": s.receiveSignIn(r, pool.Provider(prov), authURL, state, userCode, body.Receive),
		})
	case "status":
		status, account, connected, err := s.pool.LoginStatus(r.Context(), body.State)
		if err != nil {
			code := http.StatusBadGateway
			if err == pool.ErrLoginState {
				code = http.StatusBadRequest
			}
			writeJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		if signInEnded(status) {
			s.signIns.release(body.State)
		}
		s.noteConnected(connected)
		before := s.signInNotes.knew(body.State, account)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":    status,
			"account":   account,
			"confirmed": account != "",
			"known":     before != accountNew,
			"restored":  before == accountArchived,
			"reason":    mgmt.LoginFailure(body.State),
		})
	case "callback":
		prov := strings.ToLower(strings.TrimSpace(body.Provider))
		if !pool.IsValidProvider(prov) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "valid provider is required"})
			return
		}
		if err := mgmt.SubmitLogin(r.Context(), pool.Provider(prov), body.State, body.CallbackURL); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
	case "cancel":
		s.signIns.release(body.State)
		if err := mgmt.CancelLogin(r.Context(), body.State); err != nil {
			code := http.StatusBadGateway
			if err == pool.ErrLoginState {
				code = http.StatusBadRequest
			}
			writeJSON(w, code, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
	case "remove":
		target := strings.TrimSpace(body.Account)
		if target == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account is required"})
			return
		}
		titles := s.pool.Snapshot().Titles()
		target, err := s.pool.DeleteAccount(r.Context(), target)
		if err != nil {
			status := http.StatusBadRequest
			if err == pool.ErrRemoveCredential || err == pool.ErrAccountManagement {
				status = http.StatusBadGateway
			} else if err == pool.ErrAccountChanged {
				status = http.StatusConflict
			}
			writeJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		if s.telemetry != nil {
			s.telemetry.RecordActivity(telemetry.ActivityEvent{
				Severity: "warn",
				Category: "account",
				Title:    titleOf(titles, target) + " was removed",
				Detail:   "Its saved sign-in was deleted.",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "account": target})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "action must be start, status, callback, cancel, archive, restore, or remove"})
	}
}
