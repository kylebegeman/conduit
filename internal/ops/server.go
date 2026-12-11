package ops

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/kylebegeman/conduit/internal/ui"
)

const (
	maxControlBodyBytes  = 64 << 10
	maxUIConfigBodyBytes = 600 << 10 // layout + 256 KiB theme.css + 256 KiB custom.css + JSON escaping
)

// ServerOptions configures the control-plane HTTP API and embedded minimalist dashboard.
type ServerOptions struct {
	Config    *config.FileConfig
	Router    *router.Router
	Policies  *policy.Manager
	Cooldowns *proxy.CooldownTracker
	Telemetry *telemetry.Store
	Pool      *pool.Controller
	UI        *ui.Manager
	Demo      bool
	NowFn     func() time.Time
}

// Server serves Conduit's cached operational API (/status, /api/v1/*), dashboard
// control API (/api/*), live UI override files (/ui/overrides/*), and embedded SPA.
type Server struct {
	fc           *config.FileConfig
	router       *router.Router
	policies     *policy.Manager
	cooldowns    *proxy.CooldownTracker
	telemetry    *telemetry.Store
	pool         *pool.Controller
	ui           *ui.Manager
	demo         bool
	nowFn        func() time.Time
	csrfToken    string
	serviceName  string
	allowedHosts map[string]struct{}
	handler      http.Handler

	demoMu       sync.Mutex
	demoSettings *pool.PolicySettings
	demoClients  *policy.MutablePoliciesFile
	// demoOverrides holds the manual routing rules set while running with --demo.
	demoOverrides    []pool.Override
	demoWatches      []pool.ModelWatch
	demoDisplayNames map[string]string
}

func NewServer(opts ServerOptions) *Server {
	nowFn := opts.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	svc := "conduit"
	if opts.Config != nil && opts.Config.Compat.SwitchboardAPI {
		svc = "switchboard"
	}
	tokBytes := make([]byte, 24)
	_, _ = rand.Read(tokBytes)

	allowedHosts := map[string]struct{}{
		"127.0.0.1": {},
		"localhost": {},
		"::1":       {},
	}
	if opts.Config != nil {
		if h, _, err := net.SplitHostPort(strings.TrimSpace(opts.Config.Listeners.Control.Addr)); err == nil {
			h = strings.ToLower(strings.Trim(h, "[]"))
			if h != "" && h != "0.0.0.0" && h != "::" {
				allowedHosts[h] = struct{}{}
			}
		}
		for _, o := range opts.Config.Listeners.Control.AllowedOrigins {
			if u, err := url.Parse(o); err == nil && u.Hostname() != "" {
				allowedHosts[strings.ToLower(u.Hostname())] = struct{}{}
			}
		}
	}

	s := &Server{
		fc:           opts.Config,
		router:       opts.Router,
		policies:     opts.Policies,
		cooldowns:    opts.Cooldowns,
		telemetry:    opts.Telemetry,
		pool:         opts.Pool,
		ui:           opts.UI,
		demo:         opts.Demo,
		nowFn:        nowFn,
		csrfToken:    hex.EncodeToString(tokBytes),
		serviceName:  svc,
		allowedHosts: allowedHosts,
	}
	if s.pool != nil && s.telemetry != nil {
		// A manual routing rule that ends by itself is written to the activity log.
		s.pool.OnOverrideEnded(func(o pool.Override) {
			title := fmt.Sprintf("Pause on %s ended", o.Account)
			if o.Kind == pool.OverridePin {
				title = fmt.Sprintf("Pin on %s ended; %s is back to the automatic order", o.Account, providerName(o.Provider))
			}
			s.telemetry.RecordActivity(telemetry.ActivityEvent{Severity: "info", Category: "policy", Title: title})
		})
		s.pool.OnWatchCompleted(func(comp pool.WatchCompletion) {
			s.telemetry.RecordActivity(telemetry.ActivityEvent{
				Severity: "info",
				Category: "watch",
				Title:    fmt.Sprintf("Model %s is back (%s)", comp.Model, comp.State),
				Detail:   comp.Reason,
				Model:    comp.Model,
			})
		})
	}

	mux := http.NewServeMux()
	// Loom / T3 Code compatible operational API
	mux.HandleFunc("GET /status", s.handleStatus)
	mux.HandleFunc("GET /api/v1/health", s.handleV1Health)
	mux.HandleFunc("GET /api/v1/availability", s.handleV1Availability)
	mux.HandleFunc("GET /api/v1/usage", s.handleV1Usage)
	mux.HandleFunc("GET /api/v1/readiness", s.handleV1Readiness)
	mux.HandleFunc("GET /api/v1/service-tier", s.handleV1ServiceTier)
	mux.HandleFunc("GET /api/v1/watches", s.handleV1WatchesGet)
	mux.HandleFunc("POST /api/v1/watches", s.requireMutation(s.handleV1WatchesPost))
	mux.HandleFunc("DELETE /api/v1/watches", s.requireMutation(s.handleV1WatchesDelete))
	mux.HandleFunc("POST /api/v1/refresh", s.requireMutation(s.handleV1Refresh))
	mux.HandleFunc("POST /api/v1/recheck", s.requireMutation(s.handleV1Recheck))
	mux.HandleFunc("GET /api/v1/overrides", s.handleOverridesGet)
	mux.HandleFunc("POST /api/v1/overrides", s.requireMutation(s.handleOverridesPost))

	// Dashboard control-room API
	mux.HandleFunc("GET /api/dashboard", s.handleDashboard)
	mux.HandleFunc("GET /api/traffic", s.handleTraffic)
	mux.HandleFunc("GET /api/limits/history", s.handleLimitsHistory)
	mux.HandleFunc("GET /api/snapshot", s.handleAnonymizedSnapshot)
	mux.HandleFunc("POST /api/policy/preview", s.requireMutation(s.handlePolicyPreview))
	mux.HandleFunc("POST /api/policy", s.requireMutation(s.handlePolicySave))
	mux.HandleFunc("POST /api/accounts/name", s.requireMutation(s.handleAccountName))
	mux.HandleFunc("POST /api/accounts/connect", s.requireMutation(s.handleAccountConnect))
	mux.HandleFunc("GET /api/clients", s.handleClientsGet)
	mux.HandleFunc("POST /api/clients", s.requireMutation(s.handleClientsSave))
	mux.HandleFunc("GET /api/ui/config", s.handleUIConfigGet)
	mux.HandleFunc("POST /api/ui/config", s.requireMutation(s.handleUIConfigSave))

	// Runtime customization override files (editable without rebuild!)
	if s.ui != nil {
		mux.HandleFunc("GET /ui/overrides/theme.css", s.ui.ServeThemeCSS)
		mux.HandleFunc("GET /ui/overrides/custom.css", s.ui.ServeCustomCSS)
		mux.HandleFunc("/", s.ui.ServeStatic)
	}

	s.handler = s.guardHost(mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) guardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if host != "" {
			u, err := url.Parse("http://" + host)
			if err != nil {
				http.Error(w, "invalid host", http.StatusForbidden)
				return
			}
			h := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
			if _, ok := s.allowedHosts[h]; !ok {
				http.Error(w, "host not allowed", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireMutation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "invalid origin"})
				return
			}
			h := strings.ToLower(strings.Trim(u.Hostname(), "[]"))
			if _, ok := s.allowedHosts[h]; !ok {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-site origin rejected"})
				return
			}
		}
		tok := strings.TrimSpace(r.Header.Get("X-Conduit-CSRF"))
		if tok == "" {
			tok = strings.TrimSpace(r.Header.Get("X-Switchboard-CSRF"))
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.csrfToken)) != 1 {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "missing or invalid CSRF token"})
			return
		}
		next(w, r)
	}
}

func (s *Server) demoFor(r *http.Request) DemoData {
	now := s.nowFn()
	scenario := strings.TrimSpace(r.URL.Query().Get("scenario"))
	data := BuildDemoData(scenario, now)
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	settingsChanged := false
	if s.demoSettings != nil {
		data.Pool.Settings = *s.demoSettings
		settingsChanged = true
	}
	if s.demoClients != nil {
		data.ClientPols = *s.demoClients
	}
	if len(s.demoDisplayNames) > 0 {
		for i := range data.Pool.Accounts {
			if dn, ok := s.demoDisplayNames[data.Pool.Accounts[i].Name]; ok {
				data.Pool.Accounts[i].DisplayName = dn
			}
		}
	}
	if settingsChanged && len(data.Pool.Accounts) > 0 {
		decisions := pool.Decide(demoAccountInputs(data.Pool.Accounts), data.Pool.Settings, now)
		byName := make(map[string]pool.Decision, len(decisions))
		for _, d := range decisions {
			byName[d.Name] = d
		}
		for i := range data.Pool.Accounts {
			if d, ok := byName[data.Pool.Accounts[i].Name]; ok {
				data.Pool.Accounts[i].State = d.State
				data.Pool.Accounts[i].Priority = d.Priority
				data.Pool.Accounts[i].ExcludedModels = d.ExcludedModels
				data.Pool.Accounts[i].Reason = d.Reason
				if data.Pool.Accounts[i].Applied != nil {
					data.Pool.Accounts[i].Applied.Priority = d.Priority
					data.Pool.Accounts[i].Applied.ExcludedModels = d.ExcludedModels
				}
			}
		}
		data.Availability = pool.ComputeAvailability(data.Pool.Accounts, now)
		data.ResetWindows = pool.ComputeResetWindows(data.Pool.Accounts, data.Pool.Settings, now)
	}
	if active := pool.ActiveOverrides(s.demoOverrides, now); len(active) > 0 {
		overlayOverrides(data.Pool.Accounts, active, now)
		data.Availability = pool.ComputeAvailability(data.Pool.Accounts, now)
	}
	return data
}

func demoAccountInputs(accounts []pool.AccountStatus) []pool.AccountInput {
	inputs := make([]pool.AccountInput, 0, len(accounts))
	for _, a := range accounts {
		var uAt *time.Time
		if a.UsageAt != nil {
			if t, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
				uAt = &t
			}
		}
		usage := a.Usage
		if a.Stale {
			usage = nil
		}
		inputs = append(inputs, pool.AccountInput{
			Name:          a.Name,
			DisplayName:   a.DisplayName,
			Provider:      a.Provider,
			Email:         a.Email,
			Models:        a.Models,
			ModelsError:   a.ModelsError,
			Usage:         usage,
			UsageAt:       uAt,
			Error:         a.Error,
			LoginRejected: a.LoginRejected,
		})
	}
	return inputs
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if s.demo {
		writeJSON(w, http.StatusOK, s.demoFor(r).Pool)
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusOK, pool.PoolSnapshot{
			Version:   1,
			Service:   s.serviceName,
			UpdatedAt: s.nowFn().UTC().Format(time.RFC3339),
			Settings:  pool.DefaultPolicySettings(),
			Health:    pool.PoolHealth{Enabled: false},
			Accounts:  []pool.AccountStatus{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.pool.Snapshot())
}

func (s *Server) handleV1Health(w http.ResponseWriter, r *http.Request) {
	nowISO := s.nowFn().UTC().Format(time.RFC3339)
	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"version":     1,
			"service":     s.serviceName,
			"evaluatedAt": nowISO,
			"gateway": map[string]any{
				"version":         proxy.Version,
				"activeRequests":  3,
				"activeCooldowns": len(d.Cooldowns),
				"draining":        false,
			},
			"pool": d.Pool.Health,
		})
		return
	}

	activeReqs := 0
	draining := false
	if s.policies != nil {
		activeReqs = s.policies.ActiveRequests()
		draining = s.policies.IsDraining()
	}
	activeCD := 0
	if s.cooldowns != nil {
		activeCD = s.cooldowns.ActiveCount()
	}
	var poolHealth pool.PoolHealth
	if s.pool != nil {
		poolHealth = s.pool.Snapshot().Health
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": nowISO,
		"gateway": map[string]any{
			"version":         proxy.Version,
			"activeRequests":  activeReqs,
			"activeCooldowns": activeCD,
			"draining":        draining,
		},
		"pool": poolHealth,
	})
}

func (s *Server) handleV1Availability(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"version":     1,
			"service":     s.serviceName,
			"evaluatedAt": now.UTC().Format(time.RFC3339),
			"models":      d.Availability,
			"cooldowns":   d.Cooldowns,
		})
		return
	}
	var models []pool.ModelAvailability
	if s.pool != nil {
		snap := s.pool.Snapshot()
		models = pool.ComputeAvailability(snap.Accounts, now)
	} else {
		models = []pool.ModelAvailability{}
	}
	var cds []proxy.CooldownInfo
	if s.cooldowns != nil {
		cds = s.cooldowns.ListActive()
	} else {
		cds = []proxy.CooldownInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": now.UTC().Format(time.RFC3339),
		"models":      models,
		"cooldowns":   cds,
	})
}

func (s *Server) handleV1Usage(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"version":     1,
			"service":     s.serviceName,
			"evaluatedAt": now.UTC().Format(time.RFC3339),
			"health":      d.Pool.Health,
			"accounts":    d.Pool.Accounts,
		})
		return
	}
	var snap pool.PoolSnapshot
	if s.pool != nil {
		snap = s.pool.Snapshot()
	} else {
		snap = pool.PoolSnapshot{Accounts: []pool.AccountStatus{}}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     1,
		"service":     s.serviceName,
		"evaluatedAt": now.UTC().Format(time.RFC3339),
		"health":      snap.Health,
		"accounts":    snap.Accounts,
	})
}

func (s *Server) handleV1Refresh(w http.ResponseWriter, _ *http.Request) {
	if s.demo {
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "demo": true})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	accepted, nextAt := s.pool.RequestRefresh()
	if !accepted {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"accepted":      false,
			"nextAllowedAt": nextAt.UTC().Format(time.RFC3339),
		})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"accepted":      true,
		"nextAllowedAt": nextAt.UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleV1Recheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Account string `json:"account"`
	}
	if err := readJSONBody(r, &body); err != nil || strings.TrimSpace(body.Account) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "account is required"})
		return
	}
	if s.demo {
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "account": body.Account, "demo": true})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	code, nextAt, err := s.pool.RecheckAccount(strings.TrimSpace(body.Account))
	if err != nil {
		resp := map[string]any{"error": err.Error()}
		if !nextAt.IsZero() {
			resp["nextAllowedAt"] = nextAt.UTC().Format(time.RFC3339)
		}
		writeJSON(w, code, resp)
		return
	}
	writeJSON(w, code, map[string]any{"accepted": true, "nextAllowedAt": nextAt.UTC().Format(time.RFC3339)})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	nowISO := now.UTC().Format(time.RFC3339)

	var uiBundle ui.OverrideBundle
	if s.ui != nil {
		uiBundle = s.ui.LoadOverrides()
	} else {
		uiBundle = ui.OverrideBundle{Layout: ui.DefaultLayout()}
	}

	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"service":      s.serviceName,
			"version":      proxy.Version,
			"demo":         true,
			"demoScenario": d.Scenario,
			"csrfToken":    s.csrfToken,
			"evaluatedAt":  nowISO,
			"gatewayAddr":  "127.0.0.1:8317",
			"controlAddr":  "127.0.0.1:8318",
			"upstreams": []map[string]any{
				{"name": "cliproxy", "kind": "cliproxyapi", "origin": "http://127.0.0.1:8316"},
				{"name": "ollama", "kind": "ollama", "origin": "http://127.0.0.1:11434"},
			},
			"pool":         d.Pool,
			"overrides":    s.currentOverrides(),
			"watches":      s.currentWatches(),
			"availability": d.Availability,
			"resetWindows": d.ResetWindows,
			"cooldowns":    d.Cooldowns,
			"clients":      d.ClientSum,
			"clientPolicy": d.ClientPols,
			"clientRev":    d.ClientRev,
			"ledger":       d.ClientLedger,
			"activity":     d.Activity,
			"ui":           uiBundle,
		})
		return
	}

	upstreams := []map[string]any{}
	if s.router != nil {
		for _, up := range s.router.All() {
			upstreams = append(upstreams, map[string]any{
				"name":   up.Name,
				"kind":   up.Kind,
				"origin": up.OriginLabel(),
			})
		}
	}

	var poolSnap pool.PoolSnapshot
	var avail []pool.ModelAvailability
	var resetWins []pool.ResetWindowNotice
	if s.pool != nil {
		poolSnap = s.pool.Snapshot()
		avail = pool.ComputeAvailability(poolSnap.Accounts, now)
		resetWins = pool.ComputeResetWindows(poolSnap.Accounts, poolSnap.Settings, now)
	} else {
		poolSnap = pool.PoolSnapshot{
			Version:   1,
			Service:   s.serviceName,
			UpdatedAt: nowISO,
			Settings:  pool.DefaultPolicySettings(),
			Health:    pool.PoolHealth{Enabled: false},
			Accounts:  []pool.AccountStatus{},
		}
		avail = []pool.ModelAvailability{}
		resetWins = []pool.ResetWindowNotice{}
	}

	cds := []proxy.CooldownInfo{}
	if s.cooldowns != nil {
		cds = s.cooldowns.ListActive()
	}

	var clientSum []policy.ClientSummary
	var clientPols policy.MutablePoliciesFile
	var clientRev string
	var ledger policy.LedgerSnapshot
	if s.policies != nil {
		clientSum = s.policies.ClientSummaries()
		clientPols, clientRev, ledger = s.policies.Snapshot()
	} else {
		clientSum = []policy.ClientSummary{}
		clientPols = policy.MutablePoliciesFile{Version: 1, Clients: map[string]policy.MutableClientPolicy{}}
		ledger = policy.LedgerSnapshot{Version: 1, Day: now.UTC().Format("2006-01-02"), Clients: map[string]policy.ClientCounter{}}
	}

	activity := []telemetry.ActivityEvent{}
	if s.telemetry != nil {
		activity = s.telemetry.Activity()
	}

	gwAddr := "127.0.0.1:8317"
	ctrlAddr := "127.0.0.1:8318"
	if s.fc != nil {
		gwAddr = s.fc.Listeners.Local.Addr
		if s.fc.Listeners.Control.Addr != "" {
			ctrlAddr = s.fc.Listeners.Control.Addr
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"service":      s.serviceName,
		"version":      proxy.Version,
		"demo":         false,
		"csrfToken":    s.csrfToken,
		"evaluatedAt":  nowISO,
		"gatewayAddr":  gwAddr,
		"controlAddr":  ctrlAddr,
		"upstreams":    upstreams,
		"overrides":    s.currentOverrides(),
		"watches":      s.currentWatches(),
		"pool":         poolSnap,
		"availability": avail,
		"resetWindows": resetWins,
		"cooldowns":    cds,
		"clients":      clientSum,
		"clientPolicy": clientPols,
		"clientRev":    clientRev,
		"ledger":       ledger,
		"activity":     activity,
		"ui":           uiBundle,
	})
}

func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"records":   d.Traffic,
			"insights":  d.Insights,
			"retention": map[string]any{"maxRecords": telemetry.MaxTrafficRecords},
		})
		return
	}
	records := []telemetry.RequestRecord{}
	if s.telemetry != nil {
		records = s.telemetry.Records()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"records":   records,
		"insights":  telemetry.ComputeInsights(records),
		"retention": map[string]any{"maxRecords": telemetry.MaxTrafficRecords},
	})
}

func (s *Server) handleLimitsHistory(w http.ResponseWriter, r *http.Request) {
	account := strings.TrimSpace(r.URL.Query().Get("account"))
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours < 1 || hours > 168 {
		hours = 24
	}
	if s.demo {
		d := s.demoFor(r)
		cutoff := s.nowFn().Add(-time.Duration(hours) * time.Hour).UnixMilli()
		pts := []pool.HistoryPoint{}
		for _, point := range d.HistoryByAcct[account] {
			if point.At >= cutoff {
				pts = append(pts, point)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"account": account, "hours": hours, "points": pts})
		return
	}
	pts := []pool.HistoryPoint{}
	if s.pool != nil {
		pts = s.pool.History(account, hours)
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": account, "hours": hours, "points": pts})
}

func (s *Server) handleAnonymizedSnapshot(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	var snap pool.PoolSnapshot
	if s.demo {
		snap = s.demoFor(r).Pool
	} else if s.pool != nil {
		snap = s.pool.Snapshot()
	}
	// Pseudonymize emails, account IDs, display names, and any references inside
	// reasons/errors for safe bug-report sharing.
	type scrubPair struct{ raw, repl string }
	var pairs []scrubPair
	for i, a := range snap.Accounts {
		safeID := fmt.Sprintf("%s-account-%d", a.Provider, i+1)
		safeName := safeID + ".json"
		safeEmail := fmt.Sprintf("account-%d@example.test", i+1)
		for _, p := range []scrubPair{
			{a.Name, safeName},
			{strings.TrimSuffix(a.Name, ".json"), safeID},
			{a.ID, safeID},
			{a.Email, safeEmail},
			{a.DisplayName, safeID},
		} {
			if strings.TrimSpace(p.raw) != "" {
				pairs = append(pairs, p)
			}
		}
	}
	// Replace longer tokens first so substrings never shadow full filenames/emails.
	sort.Slice(pairs, func(i, j int) bool { return len(pairs[i].raw) > len(pairs[j].raw) })
	scrub := func(s string) string {
		for _, p := range pairs {
			if p.raw != "" && strings.Contains(s, p.raw) {
				s = strings.ReplaceAll(s, p.raw, p.repl)
			}
		}
		return s
	}

	safeAccounts := make([]map[string]any, 0, len(snap.Accounts))
	for i, a := range snap.Accounts {
		safeID := fmt.Sprintf("%s-account-%d", a.Provider, i+1)
		safeName := safeID + ".json"
		safeAccounts = append(safeAccounts, map[string]any{
			"id":             safeID,
			"name":           safeName,
			"provider":       a.Provider,
			"email":          fmt.Sprintf("account-%d@example.test", i+1),
			"state":          a.State,
			"priority":       a.Priority,
			"excludedModels": a.ExcludedModels,
			"reason":         scrub(a.Reason),
			"applied":        a.Applied,
			"models":         a.Models,
			"modelsError":    scrub(a.ModelsError),
			"usage":          a.Usage,
			"usageAt":        a.UsageAt,
			"stale":          a.Stale,
			"loginRejected":  a.LoginRejected,
			"error":          scrub(a.Error),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  1,
		"at":       now.UTC().Format(time.RFC3339),
		"settings": snap.Settings,
		"accounts": safeAccounts,
	})
}

func (s *Server) handlePolicyPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings pool.PolicySettings `json:"settings"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.demo {
		now := s.nowFn()
		d := s.demoFor(r)
		after := pool.ApplyOverrides(pool.Decide(demoAccountInputs(d.Pool.Accounts), body.Settings, now), s.currentOverrides(), now)
		changes := []pool.PolicyChange{}
		for _, a := range d.Pool.Accounts {
			for _, dec := range after {
				if dec.Name == a.Name && (dec.Priority != a.Priority || dec.State != a.State || !reflect.DeepEqual(dec.ExcludedModels, a.ExcludedModels)) {
					changes = append(changes, pool.PolicyChange{
						Account: a.Name,
						Before:  pool.Decision{Name: a.Name, Provider: a.Provider, State: a.State, Priority: a.Priority, ExcludedModels: a.ExcludedModels, Reason: a.Reason},
						After:   dec,
					})
				}
			}
		}
		writeJSON(w, http.StatusOK, pool.PolicyPreview{Settings: body.Settings, Decisions: after, Changes: changes})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	writeJSON(w, http.StatusOK, s.pool.PreviewPolicy(body.Settings))
}

func (s *Server) handlePolicySave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings pool.PolicySettings `json:"settings"`
		Revision string              `json:"revision"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.demo {
		s.demoMu.Lock()
		cp := body.Settings
		s.demoSettings = &cp
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"settings": body.Settings, "revision": "demo-policy-updated"})
		return
	}
	if s.pool == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "pool controller is not enabled"})
		return
	}
	newRev, err := s.pool.UpdateSettings(body.Settings, body.Revision)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "conflict") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	if s.telemetry != nil {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{
			Severity: "info", Category: "policy", Title: "Pool burn-order settings updated",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": body.Settings, "revision": newRev})
}

func (s *Server) handleClientsGet(w http.ResponseWriter, r *http.Request) {
	if s.demo {
		d := s.demoFor(r)
		writeJSON(w, http.StatusOK, map[string]any{
			"clients":  d.ClientSum,
			"policies": d.ClientPols,
			"revision": d.ClientRev,
			"ledger":   d.ClientLedger,
		})
		return
	}
	if s.policies == nil {
		writeJSON(w, http.StatusOK, map[string]any{"clients": []any{}, "revision": ""})
		return
	}
	pols, rev, ledger := s.policies.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"clients":  s.policies.ClientSummaries(),
		"policies": pols,
		"revision": rev,
		"ledger":   ledger,
	})
}

func (s *Server) handleClientsSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Policies policy.MutablePoliciesFile `json:"policies"`
		Revision string                     `json:"revision"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if s.demo {
		s.demoMu.Lock()
		cp := body.Policies
		s.demoClients = &cp
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"policies": body.Policies, "revision": "demo-clients-updated"})
		return
	}
	if s.policies == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "client policy manager unavailable"})
		return
	}
	newRev, err := s.policies.ApplyMutablePolicies(body.Policies, body.Revision)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "conflict") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	if s.telemetry != nil {
		s.telemetry.RecordActivity(telemetry.ActivityEvent{
			Severity: "info", Category: "client", Title: "Client resource policies saved",
		})
	}
	pols, _, ledger := s.policies.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"policies": pols, "revision": newRev, "ledger": ledger})
}

func (s *Server) handleUIConfigGet(w http.ResponseWriter, _ *http.Request) {
	if s.ui == nil {
		writeJSON(w, http.StatusOK, ui.OverrideBundle{Layout: ui.DefaultLayout()})
		return
	}
	writeJSON(w, http.StatusOK, s.ui.LoadOverrides())
}

func (s *Server) handleUIConfigSave(w http.ResponseWriter, r *http.Request) {
	if s.ui == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "UI manager unavailable"})
		return
	}
	var body struct {
		Layout    *ui.LayoutConfig `json:"layout,omitempty"`
		ThemeCSS  *string          `json:"themeCss,omitempty"`
		CustomCSS *string          `json:"customCss,omitempty"`
	}
	if err := readJSONBodyLimited(r, &body, maxUIConfigBodyBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	bundle, err := s.ui.SaveOverrides(body.Layout, body.ThemeCSS, body.CustomCSS)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

func readJSONBody(r *http.Request, dst any) error {
	return readJSONBodyLimited(r, dst, maxControlBodyBytes)
}

func readJSONBodyLimited(r *http.Request, dst any, limit int64) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("request body exceeds %d bytes", limit)
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
