package ops

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func (s *Server) providerNames() pool.ProviderNames {
	if s.demo {
		s.demoMu.Lock()
		defer s.demoMu.Unlock()
		return maps.Clone(s.demoProviderNames)
	}
	if s.pool != nil {
		return s.pool.ProviderNames()
	}
	return nil
}

func (s *Server) handleProviders(w http.ResponseWriter, _ *http.Request) {
	names := s.providerNames()
	type provider struct {
		ID          pool.Provider `json:"id"`
		Name        string        `json:"name"`
		DisplayName string        `json:"displayName,omitempty"`
	}
	var providers []provider
	for _, id := range []pool.Provider{pool.ProviderClaude, pool.ProviderCodex, pool.ProviderAntigravity, pool.ProviderXAI} {
		providers = append(providers, provider{ID: id, Name: names.Label(id), DisplayName: names[id]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

func (s *Server) handleProviderName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Provider    string  `json:"provider"`
		DisplayName *string `json:"displayName"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	id := strings.ToLower(strings.TrimSpace(body.Provider))
	if !pool.IsValidProvider(id) || body.DisplayName == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a valid provider ID and displayName are required"})
		return
	}
	clean, err := pool.ValidateDisplayName(*body.DisplayName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	p := pool.Provider(id)
	if s.demo {
		s.demoMu.Lock()
		if s.demoProviderNames == nil {
			s.demoProviderNames = make(pool.ProviderNames)
		}
		if clean == "" {
			delete(s.demoProviderNames, p)
		} else {
			s.demoProviderNames[p] = clean
		}
		s.demoMu.Unlock()
	} else if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	} else if err := s.pool.SetProviderName(p, clean); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !s.demo && s.telemetry != nil {
		original := pool.ProviderNames(nil).Label(p)
		title := original + " has its own name again"
		if clean != "" {
			title = fmt.Sprintf("%s is now called %s", original, clean)
		}
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Category: "account", Severity: "info", Title: title})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "provider": p, "displayName": clean})
}

func (s *Server) accountSnapshot(r *http.Request) pool.PoolSnapshot {
	if s.demo {
		return s.demoFor(r).Pool
	}
	if s.pool != nil {
		return s.pool.Snapshot()
	}
	return pool.PoolSnapshot{}
}

func (s *Server) handleArchivedAccounts(w http.ResponseWriter, r *http.Request) {
	snap := s.accountSnapshot(r)
	if snap.ArchivedAccounts == nil {
		snap.ArchivedAccounts = []pool.ArchivedAccount{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": snap.ArchivedAccounts, "providerNames": snap.ProviderNames})
}

func (s *Server) changeArchive(w http.ResponseWriter, r *http.Request, query string, archive bool) {
	var name string
	var err error
	switch {
	case s.demo:
		name, err = s.changeDemoArchive(r, query, archive)
	case s.pool != nil:
		name, err = s.pool.SetArchived(r.Context(), query, archive)
	default:
		err = errors.New("account management is not configured")
	}
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, pool.ErrAccountChanged):
			status = http.StatusConflict
		case errors.Is(err, pool.ErrAccountManagement):
			status = http.StatusBadGateway
		case errors.Is(err, pool.ErrSaveMetadata), name != "":
			status = http.StatusInternalServerError
		case errors.Is(err, pool.ErrAccountNotFound):
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	title := s.accountName(name) + " is back in the pool"
	if archive {
		title = s.accountName(name) + " was archived"
	}
	if !s.demo && s.telemetry != nil {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{Category: "account", Severity: "info", Title: title})
	}
	writeJSON(w, http.StatusOK, map[string]any{"accepted": true, "account": name, "archived": archive})
}

func (s *Server) changeDemoArchive(r *http.Request, query string, archive bool) (string, error) {
	a, err := s.demoFor(r).Pool.FindAccount(query)
	if err != nil {
		return "", err
	}
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	if (s.demoArchives[a.Name] != "") == archive {
		return "", pool.ErrAccountChanged
	}
	if archive {
		if s.demoArchives == nil {
			s.demoArchives = make(map[string]string)
		}
		s.demoArchives[a.Name] = s.nowFn().UTC().Format(time.RFC3339)
		s.demoOverrides, _ = pool.DropOverrides(s.demoOverrides, func(o pool.Override) bool { return o.Account == a.Name })
	} else {
		delete(s.demoArchives, a.Name)
	}
	return a.Name, nil
}
