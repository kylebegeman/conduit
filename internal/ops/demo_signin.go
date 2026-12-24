package ops

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// The demo can walk through a first run without a provider: a pretend sign-in that adds one
// of the sample accounts, followed a moment later by a sample first request.

const (
	// demoRenewAfter moves the sample data forward. A reading older than half an hour no
	// longer counts, so a demo left open would otherwise turn unknown by itself.
	demoRenewAfter = 10 * time.Minute
	// demoSignInTakes is how long the pretend provider needs.
	demoSignInTakes = 1200 * time.Millisecond
	// demoFirstReading is how long a new account waits for its first usage reading.
	demoFirstReading = 3 * time.Second
	// demoFirstRequest is when the sample request follows the first connected account.
	demoFirstRequest = 12 * time.Second
	// maxDemoConnected keeps a demo that is left clicking from growing without end.
	maxDemoConnected = 24
)

type demoConnection struct {
	Provider pool.Provider
	At       time.Time
}

type demoSignIn struct {
	provider pool.Provider
	approved time.Time
	account  string
}

// demoState is the moment the sample data is drawn for, and what has been connected in a scenario.
func (s *Server) demoState(scenario string, now time.Time) (time.Time, []demoConnection) {
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if now.Sub(s.demoAnchor) > demoRenewAfter {
		s.demoAnchor = now
	}
	list := s.demoConnected[scenario]
	return s.demoAnchor, list[:len(list):len(list)]
}

func (s *Server) demoConnect(w http.ResponseWriter, r *http.Request, action, provider, state string) {
	now := s.nowFn()
	scenario := strings.TrimSpace(r.URL.Query().Get("scenario"))
	fail := func(status int, message string) { writeJSON(w, status, map[string]any{"error": message}) }
	id := strings.ToLower(strings.TrimSpace(provider))

	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	attempt := s.demoSignIns[state]
	switch action {
	case "start":
		if !pool.IsValidProvider(id) {
			fail(http.StatusBadRequest, "provider must be claude, codex, antigravity, or xai")
			return
		}
		if len(s.demoConnected[scenario]) >= maxDemoConnected {
			fail(http.StatusConflict, "The demo has no more sample accounts. Restart it to begin again.")
			return
		}
		if s.demoSignIns == nil {
			s.demoSignIns = make(map[string]*demoSignIn)
		}
		clear(s.demoSignIns) // One pretend sign-in at a time is plenty.
		state = fmt.Sprintf("demo-%d", now.UnixNano())
		s.demoSignIns[state] = &demoSignIn{provider: pool.Provider(id)}
		writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "provider": id, "state": state, "callback": callbackDemo})
	case "callback", "status", "cancel":
		if attempt == nil {
			fail(http.StatusBadRequest, pool.ErrLoginState.Error())
			return
		}
		switch action {
		case "callback":
			if attempt.approved.IsZero() {
				attempt.approved = now
			}
			writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
		case "cancel":
			delete(s.demoSignIns, state)
			writeJSON(w, http.StatusOK, map[string]any{"accepted": true})
		case "status":
			if attempt.approved.IsZero() || now.Sub(attempt.approved) < demoSignInTakes {
				writeJSON(w, http.StatusOK, map[string]any{"status": "wait", "account": "", "confirmed": false})
				return
			}
			if attempt.account == "" {
				if s.demoConnected == nil {
					s.demoConnected = make(map[string][]demoConnection)
				}
				next := append(s.demoConnected[scenario], demoConnection{Provider: attempt.provider, At: now})
				s.demoConnected[scenario] = next
				accounts := buildDemoData(scenario, s.demoAnchor, next, now).Pool.Accounts
				attempt.account = accounts[len(accounts)-1].Name
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "completed", "account": attempt.account, "confirmed": true})
		}
	case "remove":
		fail(http.StatusBadRequest, "The demo keeps its sample accounts. Archive one instead.")
	default:
		fail(http.StatusBadRequest, "action must be start, status, callback, cancel, archive, restore, or remove")
	}
}
