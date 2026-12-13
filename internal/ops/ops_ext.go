package ops

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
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

	var models []pool.ModelAvailability
	var demoData DemoData
	if s.demo {
		demoData = s.demoFor(r)
		models = demoData.Availability
	} else if s.pool != nil {
		models = s.pool.Availability(now)
	}

	var matched *pool.ModelAvailability
	if qModel != "" {
		for i := range models {
			if models[i].ID == qModel {
				if qProvider == "" || string(models[i].Provider) == qProvider {
					matched = &models[i]
					break
				}
			}
		}
	}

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

	// 2. Active proxy cooldown check
	if qModel != "" {
		if s.demo {
			for _, cd := range demoData.Cooldowns {
				if cd.Model == qModel {
					reply(false, "cooldown", fmt.Sprintf("Model %s is cooling down (%s).", qModel, cd.Reason), false, map[string]any{
						"retryAfterSeconds": cd.RetryAfterSec,
						"cooldownUntil":     cd.Until,
					})
					return
				}
			}
		} else if s.cooldowns != nil {
			if active, retrySec, until, reason := s.cooldowns.Active(qModel); active {
				reply(false, "cooldown", fmt.Sprintf("Model %s is cooling down (%s).", qModel, reason), false, map[string]any{
					"retryAfterSeconds": retrySec,
					"cooldownUntil":     until.UTC().Format(time.RFC3339),
				})
				return
			}
		}
	}

	// 3. Client policy, concurrency, and UTC daily budget checks
	preserveCredits := false
	if qClient != "" {
		if s.demo {
			found := false
			for _, cs := range demoData.ClientSum {
				if cs.Name != qClient {
					continue
				}
				found = true
				pol := demoData.ClientPols.Clients[qClient]
				preserveCredits = pol.Credits == "preserve"
				if qModel != "" && pol.AllowedModels != nil {
					allowed := false
					for _, m := range *pol.AllowedModels {
						if m == qModel {
							allowed = true
							break
						}
					}
					if !allowed {
						reply(false, "model_not_allowed", fmt.Sprintf("Model %q is not in the allowlist for client %q.", qModel, qClient), false, nil)
						return
					}
				}
				counter := demoData.ClientLedger.Clients[qClient]
				if pol.MaxConcurrent > 0 && counter.Active >= pol.MaxConcurrent {
					reply(false, "concurrency", fmt.Sprintf("Concurrency limit reached for client %q.", qClient), false, nil)
					return
				}
				if pol.RequestsPerDay > 0 && counter.Requests >= pol.RequestsPerDay {
					reply(false, "requests_budget", fmt.Sprintf("Daily UTC request budget exhausted for client %q.", qClient), false, nil)
					return
				}
				if pol.TokensPerDay > 0 && counter.Tokens+counter.ReservedTokens >= pol.TokensPerDay {
					reply(false, "tokens_budget", fmt.Sprintf("Daily UTC token budget exhausted for client %q.", qClient), false, nil)
					return
				}
				break
			}
			if !found {
				reply(false, "unknown_client", fmt.Sprintf("Client %q is not configured.", qClient), false, nil)
				return
			}
		} else if s.policies != nil {
			info, ok := s.policies.ClientReadiness(qClient)
			if !ok {
				reply(false, "unknown_client", fmt.Sprintf("Client %q is not configured.", qClient), false, nil)
				return
			}
			preserveCredits = info.Client.Credits == "preserve"
			if qModel != "" {
				if _, rErr := info.Client.ValidateModel(qModel); rErr != nil {
					reply(false, rErr.Type, rErr.Message, false, nil)
					return
				}
			}
			if info.GatewayMaxConc > 0 {
				if info.ActiveTotal >= info.GatewayMaxConc {
					reply(false, "concurrency", "Gateway concurrency ceiling reached.", false, nil)
					return
				}
				if !info.Client.Interactive && info.InteractiveReserved > 0 {
					nonInteractiveSlots := info.GatewayMaxConc - info.InteractiveReserved
					activeNonInteractive := info.ActiveTotal - info.ActiveInteractive
					if activeNonInteractive >= nonInteractiveSlots {
						reply(false, "concurrency", "Remaining concurrency slots are reserved for interactive clients.", false, nil)
						return
					}
				}
			}
			if info.Client.MaxConcurrent > 0 && info.Counter.Active >= info.Client.MaxConcurrent {
				reply(false, "concurrency", fmt.Sprintf("Concurrency limit reached for client %q.", qClient), false, nil)
				return
			}
			if info.Client.RequestsPerDay > 0 && info.Counter.Requests >= info.Client.RequestsPerDay {
				reply(false, "requests_budget", fmt.Sprintf("Daily UTC request budget exhausted for client %q.", qClient), false, nil)
				return
			}
			if info.Client.TokensPerDay > 0 && info.Counter.Tokens+info.Counter.ReservedTokens >= info.Client.TokensPerDay {
				reply(false, "tokens_budget", fmt.Sprintf("Daily UTC token budget exhausted for client %q.", qClient), false, nil)
				return
			}
		}
	}

	// 4. Pool availability check
	if matched != nil {
		switch matched.State {
		case "available":
			reply(true, "ready", matched.Reason, false, nil)
			return
		case "restricted":
			if preserveCredits {
				reply(false, "credits_preserve", "Model currently requires credits, which client policy preserves.", true, nil)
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

	if qModel != "" && matched == nil && (s.demo || (s.pool != nil && len(models) > 0)) {
		pooledTarget := qProvider != "" || s.router == nil
		if !pooledTarget && s.router != nil {
			if up, err := s.router.Resolve(qModel); err == nil && up != nil && up.Kind == "cliproxyapi" {
				pooledTarget = true
			}
		}
		if pooledTarget {
			reply(false, "model_not_found", fmt.Sprintf("Model %q was not found in cached pool availability.", qModel), false, nil)
			return
		}
	}

	if qModel == "" && qProvider != "" && (s.demo || s.pool != nil) {
		sawProvider := false
		for _, m := range models {
			if string(m.Provider) != qProvider {
				continue
			}
			sawProvider = true
			if m.State == "available" {
				reply(true, "ready", fmt.Sprintf("%s has eligible capacity.", qProvider), false, nil)
				return
			}
			if m.State == "restricted" && !preserveCredits {
				reply(true, "ready_credits", fmt.Sprintf("%s has credit-backed capacity.", qProvider), true, nil)
				return
			}
		}
		if sawProvider {
			reply(false, "provider_unavailable", fmt.Sprintf("No %s models are currently eligible.", qProvider), false, nil)
			return
		}
		reply(false, "provider_unavailable", fmt.Sprintf("No %s accounts are currently connected.", qProvider), false, nil)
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
		for _, m := range d.Availability {
			if m.ID == model {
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
			Title:    fmt.Sprintf("Watching %s for recovery", watch.Model),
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
		acct, err := findAccount(s.demoFor(r).Pool.Accounts, body.Account)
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
	resolved, err := s.pool.SetDisplayName(body.Account, clean)
	if err != nil {
		status := http.StatusBadRequest
		if err == pool.ErrSaveMetadata {
			status = http.StatusInternalServerError
		} else if strings.Contains(err.Error(), "no account matches") {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	if s.telemetry != nil {
		title := fmt.Sprintf("Cleared friendly name for %s", resolved)
		if clean != "" {
			title = fmt.Sprintf("Renamed %s to %q", resolved, clean)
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
		Action      string `json:"action"` // start | status | callback | cancel | remove
		Provider    string `json:"provider"`
		Name        string `json:"name"`
		State       string `json:"state"`
		CallbackURL string `json:"callbackUrl"`
		Account     string `json:"account"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.demo {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account sign-in is disabled in demo mode"})
		return
	}
	if s.pool == nil || s.pool.Management() == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account management is not configured"})
		return
	}
	mgmt := s.pool.Management()

	switch strings.ToLower(strings.TrimSpace(body.Action)) {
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
		authURL, state, userCode, err := mgmt.StartLogin(r.Context(), pool.Provider(prov), label)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"accepted": true,
			"provider": prov,
			"authUrl":  authURL,
			"state":    state,
			"userCode": userCode,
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
		if connected && s.telemetry != nil {
			s.telemetry.RecordActivity(telemetry.ActivityEvent{
				Severity: "info",
				Category: "account",
				Title:    "Connected subscription account",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":    status,
			"account":   account,
			"confirmed": account != "",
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
		found, err := findAccount(s.currentAccounts(r), target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		target = found.Name
		if err := mgmt.RemoveCredential(r.Context(), target); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "credential could not be removed"})
			return
		}
		s.pool.RemoveAccount(target)
		if s.telemetry != nil {
			s.telemetry.RecordActivity(telemetry.ActivityEvent{
				Severity: "warn",
				Category: "account",
				Title:    fmt.Sprintf("Removed credential %s", target),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "account": target})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "action must be start, status, callback, cancel, or remove"})
	}
}
