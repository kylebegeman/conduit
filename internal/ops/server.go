package ops

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/alerts"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/service"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/kylebegeman/conduit/internal/ui"
)

const (
	maxControlBodyBytes  = 64 << 10
	maxUIConfigBodyBytes = 600 << 10 // layout + 256 KiB theme.css + 256 KiB custom.css + JSON escaping
)

// ServerOptions configures the control-plane HTTP API and embedded minimalist dashboard.
type ServerOptions struct {
	Alerts            *alerts.Manager
	AllowAlertChanges bool
	Reload            func(context.Context) error
	Config            *config.FileConfig
	Router            *router.Router
	Policies          *policy.Manager
	Cooldowns         *proxy.CooldownTracker
	Telemetry         *telemetry.Store
	Pool              *pool.Controller
	UI                *ui.Manager
	Demo              bool
	// Command is how a person on this computer runs Conduit in a terminal.
	Command string
	// DemoAddr is where the demo's dashboard really listens. The demo has no gateway.
	DemoAddr string
	NowFn    func() time.Time
}

// Server serves Conduit's cached operational API (/status, /api/v1/*), dashboard
// control API (/api/*), live UI override files (/ui/overrides/*), and embedded SPA.
type Server struct {
	alerts            *alerts.Manager
	allowAlertChanges bool
	trafficCache      atomic.Pointer[trafficResponse]
	fc                *config.FileConfig
	router            *router.Router
	policies          *policy.Manager
	cooldowns         *proxy.CooldownTracker
	telemetry         *telemetry.Store
	pool              *pool.Controller
	ui                *ui.Manager
	demo              bool
	nowFn             func() time.Time
	csrfToken         string
	command           string
	demoAddr          string
	serviceName       string
	allowedHosts      map[string]struct{}
	allowedOrigins    map[config.HTTPOrigin]struct{}
	handler           http.Handler

	// signIns wait for browser redirects of sign-ins started from the dashboard.
	signIns     signInReceivers
	signInNotes signInNotes

	demoMu                               sync.Mutex
	demoAnchor                           time.Time
	demoSignIns                          map[string]*demoSignIn
	demoConnected                        map[string][]demoConnection
	demoPolicyVersion, demoClientVersion int
	demoSettings                         *pool.PolicySettings
	demoClients                          *policy.MutablePoliciesFile
	// demoOverrides holds the manual routing rules set while running with --demo.
	demoOverrides     []pool.Override
	demoWatches       []pool.ModelWatch
	demoDisplayNames  map[string]string
	demoProviderNames pool.ProviderNames
	demoArchives      map[string]string
	demoResets        []demoReset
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
	allowedOrigins := make(map[config.HTTPOrigin]struct{})
	if opts.Config != nil {
		if h, _, err := net.SplitHostPort(strings.TrimSpace(opts.Config.Listeners.Control.Addr)); err == nil {
			h = strings.ToLower(strings.Trim(h, "[]"))
			if h != "" && h != "0.0.0.0" && h != "::" {
				allowedHosts[h] = struct{}{}
			}
		}
		for _, o := range opts.Config.Listeners.Control.AllowedOrigins {
			if origin, ok := config.ParseHTTPOrigin(o); ok {
				allowedHosts[origin.Hostname] = struct{}{}
				allowedOrigins[origin] = struct{}{}
			}
		}
	}

	s := &Server{
		alerts:            opts.Alerts,
		allowAlertChanges: opts.AllowAlertChanges,
		fc:                opts.Config,
		router:            opts.Router,
		policies:          opts.Policies,
		cooldowns:         opts.Cooldowns,
		telemetry:         opts.Telemetry,
		pool:              opts.Pool,
		ui:                opts.UI,
		demo:              opts.Demo,
		demoPolicyVersion: 1, demoClientVersion: 1,
		nowFn:          nowFn,
		csrfToken:      hex.EncodeToString(tokBytes),
		command:        opts.Command,
		demoAddr:       opts.DemoAddr,
		serviceName:    svc,
		allowedHosts:   allowedHosts,
		allowedOrigins: allowedOrigins,
	}
	if s.demo {
		s.demoAnchor = nowFn()
		s.alerts = alerts.NewDemo()
	}
	if s.pool != nil && s.telemetry != nil {
		// A manual routing rule that ends by itself is written to the activity log.
		s.pool.OnOverrideEnded(func(o pool.Override) {
			s.telemetry.RecordActivity(overrideEnded(o, s.accountName(o.Account), s.providerNames()))
		})
		s.pool.OnResetEvent(func(e pool.ResetEvent) {
			s.telemetry.RecordActivity(resetEvent(e, s.accountName(e.Account)))
		})
		s.pool.OnChanges(func(changes []pool.Change) {
			names := s.providerNames()
			for _, change := range changes {
				s.telemetry.RecordActivity(changeEvent(change, names))
			}
		})
		s.pool.OnWatchCompleted(func(comp pool.WatchCompletion) {
			s.telemetry.RecordActivity(telemetry.ActivityEvent{
				Severity: "info",
				Category: "watch",
				Title:    comp.Model + " can run again",
				Detail:   sentence(comp.Reason),
				Model:    comp.Model,
			})
		})
	}

	mux := http.NewServeMux()
	// Loom / T3 Code compatible operational API
	mux.HandleFunc("GET /status", s.handleStatus)
	if opts.Reload != nil {
		mux.HandleFunc("POST /api/v1/reload", s.requireMutation(func(w http.ResponseWriter, r *http.Request) {
			if !directLoopback(r) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "direct loopback access required"})
				return
			}
			if err := opts.Reload(r.Context()); err != nil {
				message := "reload refused. Check configuration and service logs. Listener, upstream and runtime changes require a restart."
				var mistake *config.FileError
				if errors.As(err, &mistake) {
					message = "reload refused. The running configuration is unchanged. " + mistake.Error()
				}
				writeJSON(w, http.StatusConflict, map[string]any{"error": message})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"reloaded": true})
		}))
	}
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
	mux.HandleFunc("GET /api/v1/resets", s.handleResetsGet)
	mux.HandleFunc("POST /api/v1/resets", s.requireMutation(s.handleResetsPost))

	// Dashboard control-room API
	mux.HandleFunc("GET /api/dashboard", s.handleDashboard)
	mux.HandleFunc("GET /api/alerts", s.handleAlerts)
	mux.HandleFunc("POST /api/alerts", s.requireMutation(s.handleAlerts))
	mux.HandleFunc("POST /api/alerts/test", s.requireMutation(s.handleAlerts))
	mux.HandleFunc("GET /api/traffic", s.handleTraffic)
	mux.HandleFunc("GET /api/limits/history", s.handleLimitsHistory)
	mux.HandleFunc("GET /api/snapshot", s.handleAnonymizedSnapshot)
	mux.HandleFunc("POST /api/policy/preview", s.requireMutation(s.handlePolicyPreview))
	mux.HandleFunc("POST /api/policy", s.requireMutation(s.handlePolicySave))
	mux.HandleFunc("GET /api/providers", s.handleProviders)
	mux.HandleFunc("POST /api/providers/name", s.requireMutation(s.handleProviderName))
	mux.HandleFunc("GET /api/accounts/archived", s.handleArchivedAccounts)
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
		host, ok := parseRequestHostname(r.Host)
		if !ok {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		if _, ok := s.allowedHosts[host]; !ok {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// parseRequestHostname extracts the lowercased hostname from an HTTP Host header
// without allocating a *url.URL. Rejects malformed hosts, userinfo/path injection,
// and non-numeric ports fail-closed.
func parseRequestHostname(host string) (string, bool) {
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '?' || c == '#' || c == '@' || c == '\\' || c == '%' {
			return "", false
		}
	}
	var raw, port string
	if strings.HasPrefix(host, "[") {
		var rest string
		var ok bool
		raw, rest, ok = strings.Cut(host[1:], "]")
		if !ok || !strings.Contains(raw, ":") || net.ParseIP(raw) == nil {
			return "", false
		}
		if rest != "" {
			if rest[0] != ':' {
				return "", false
			}
			port = rest[1:]
		}
	} else {
		raw, port, _ = strings.Cut(host, ":")
		if raw == "" || strings.ContainsAny(raw, "[]") {
			return "", false
		}
	}
	if port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", false
		}
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] >= 'A' && raw[i] <= 'Z' {
			return strings.ToLower(raw), true
		}
	}
	return raw, true
}

func (s *Server) allowsMutationOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	if len(values) == 0 {
		return true // CLI clients still require the CSRF token.
	}
	if len(values) != 1 {
		return false
	}
	origin, ok := config.ParseHTTPOrigin(values[0])
	if !ok {
		return false
	}
	if _, allowed := s.allowedOrigins[origin]; allowed {
		return true
	}
	// guardHost already checked Host. Use the actual connection scheme,
	// leaving proxy-facing origins to the explicit list above.
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	local, ok := config.ParseHTTPOrigin(scheme + "://" + r.Host)
	return ok && origin == local
}

func (s *Server) requireMutation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowsMutationOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-site origin rejected"})
			return
		}
		// Accept either spelling for compatibility. Every supplied
		// spelling must have a single, valid value.
		valid := false
		for _, name := range []string{"X-Conduit-CSRF", "X-Switchboard-CSRF"} {
			values := r.Header.Values(name)
			if len(values) == 0 {
				continue
			}
			valid = len(values) == 1 && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(values[0])), []byte(s.csrfToken)) == 1
			if !valid {
				break
			}
		}
		if !valid {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "missing or invalid CSRF token"})
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			timeout := 30 * time.Second
			if s.fc != nil && s.fc.Timeouts.BodyRead.Duration > 0 {
				timeout = s.fc.Timeouts.BodyRead.Duration
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(timeout))
		}
		next(w, r)
	}
}

func (s *Server) demoFor(r *http.Request) DemoData {
	now := s.nowFn()
	scenario := strings.TrimSpace(r.URL.Query().Get("scenario"))
	anchor, connected := s.demoState(scenario, now)
	data := buildDemoData(scenario, anchor, connected, now)
	if len(data.Cooldowns) > 0 {
		active := data.Cooldowns[:0]
		for _, cd := range data.Cooldowns {
			if until, err := time.Parse(time.RFC3339, cd.Until); err == nil && until.After(now) {
				cd.RetryAfterSec = int((until.Sub(now) + time.Second - 1) / time.Second)
				active = append(active, cd)
			}
		}
		data.Cooldowns = active
	}
	s.demoMu.Lock()
	defer s.demoMu.Unlock()
	data.Pool.SettingsRevision = fmt.Sprintf("demo-policy-v%d", s.demoPolicyVersion)
	data.ClientRev = fmt.Sprintf("demo-clients-v%d", s.demoClientVersion)
	settingsChanged := false
	if s.demoSettings != nil {
		data.Pool.Settings = *s.demoSettings
		settingsChanged = true
	}
	if s.demoClients != nil {
		data.ClientPols = *s.demoClients
		for i := range data.ClientSum {
			c := &data.ClientSum[i]
			if pol, ok := data.ClientPols.Clients[c.Name]; ok {
				c.AllowedModels, c.Credits, c.MaxConcurrent, c.RequestsPerDay, c.TokensPerDay, c.MaxOutputTokens = pol.AllowedModels, pol.Credits, pol.MaxConcurrent, pol.RequestsPerDay, pol.TokensPerDay, pol.MaxOutputTokens
			}
		}
	}
	data.Pool.ProviderNames = maps.Clone(s.demoProviderNames)
	active := data.Pool.Accounts[:0]
	for _, a := range data.Pool.Accounts {
		if dn, ok := s.demoDisplayNames[a.Name]; ok {
			a.DisplayName = dn
		}
		if at := s.demoArchives[a.Name]; at != "" {
			data.Pool.ArchivedAccounts = append(data.Pool.ArchivedAccounts, a.Archived(at))
		} else {
			active = append(active, a)
		}
	}
	data.Pool.Accounts = active
	changed := settingsChanged || len(data.Pool.ArchivedAccounts) != 0
	for _, done := range s.demoResets {
		if done.scenario == scenario {
			applyDemoReset(&data, done)
			changed = true
		}
	}
	// Like the live one, the demo uses a reset by itself when its time has come.
	for _, d := range pool.Decide(demoAccountInputs(data.Pool.Accounts), data.Pool.Settings, now) {
		if d.ResetPlan.Due(now) && !slices.ContainsFunc(s.demoOverrides, func(o pool.Override) bool { return o.Provider == d.Provider && !o.Expired(now) }) {
			i := slices.IndexFunc(data.Pool.Accounts, func(a pool.AccountStatus) bool { return a.Name == d.Name })
			applyDemoReset(&data, s.demoResetLocked(scenario, data.Pool.Accounts[i], d.ResetPlan.ID, d.ResetPlan.Why, now))
			changed = true
		}
	}
	if changed && len(active) > 0 {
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
				data.Pool.Accounts[i].ResetPlan = d.ResetPlan
				if data.Pool.Accounts[i].Applied != nil {
					data.Pool.Accounts[i].Applied.Priority = d.Priority
					data.Pool.Accounts[i].Applied.ExcludedModels = d.ExcludedModels
				}
			}
		}
	}
	rules := pool.ActiveOverrides(s.demoOverrides, now)
	if len(rules) > 0 {
		overlayOverrides(active, rules, now)
	}
	if changed || len(rules) > 0 || len(s.demoDisplayNames) > 0 {
		data.Availability = pool.ComputeAvailability(active, now)
		data.ResetWindows = pool.ComputeResetWindows(active, data.Pool.Settings, now)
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
			ResetCredits:  a.ResetCredits,
			Error:         a.Error,
			CheckError:    a.CheckError,
			LoginRejected: a.LoginRejected,
		})
	}
	return inputs
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if s.demo {
		writeJSONCompressed(w, r, http.StatusOK, s.demoFor(r).Pool)
		return
	}
	if s.pool == nil {
		writeJSONCompressed(w, r, http.StatusOK, pool.PoolSnapshot{
			Version:   1,
			Service:   s.serviceName,
			UpdatedAt: s.nowFn().UTC().Format(time.RFC3339),
			Settings:  pool.DefaultPolicySettings(),
			Health:    pool.PoolHealth{Enabled: false},
			Accounts:  []pool.AccountStatus{},
		})
		return
	}
	writeJSONCompressed(w, r, http.StatusOK, s.pool.Snapshot())
}

// accounting reports whether requests can be counted, as one of the policy.Accounting states.
func (s *Server) accounting() string {
	if s.demo || s.policies == nil {
		return policy.AccountingOK
	}
	return s.policies.AccountingState()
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
				"accounting":      s.accounting(),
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
			"accounting":      s.accounting(),
		},
		"pool": poolHealth,
	})
}

func (s *Server) handleV1Availability(w http.ResponseWriter, r *http.Request) {
	if s.serviceName == "switchboard" {
		s.compatPool(w, r, true)
		return
	}
	now := s.nowFn()
	if s.demo {
		d := s.demoFor(r)
		writeJSONCompressed(w, r, http.StatusOK, map[string]any{
			"version":       1,
			"service":       s.serviceName,
			"evaluatedAt":   now.UTC().Format(time.RFC3339),
			"models":        d.Availability,
			"providerNames": d.Pool.ProviderNames,
			"cooldowns":     d.Cooldowns,
		})
		return
	}
	var cds []proxy.CooldownInfo
	if s.cooldowns != nil {
		cds = s.cooldowns.ListActive()
	} else {
		cds = []proxy.CooldownInfo{}
	}
	type availHeader struct {
		ProviderNames pool.ProviderNames   `json:"providerNames,omitempty"`
		Version       int                  `json:"version"`
		Service       string               `json:"service"`
		EvaluatedAt   string               `json:"evaluatedAt"`
		Cooldowns     []proxy.CooldownInfo `json:"cooldowns"`
	}
	buf := getPoolBuffer(&jsonBufPool, 16<<10)
	defer putPoolBuffer(&jsonBufPool, buf)
	_ = json.NewEncoder(buf).Encode(&availHeader{
		ProviderNames: s.providerNames(),
		Version:       1,
		Service:       s.serviceName,
		EvaluatedAt:   now.UTC().Format(time.RFC3339),
		Cooldowns:     cds,
	})
	raw := bytes.TrimSuffix(buf.Bytes(), []byte("}\n"))
	raw = append(raw, `,"models":`...)
	if s.pool != nil {
		raw = s.pool.AppendAvailabilityJSON(raw, now)
	} else {
		raw = append(raw, '[', ']')
	}
	raw = append(raw, "}\n"...)
	writeJSONBytesCompressed(w, r, http.StatusOK, raw)
}

func (s *Server) handleV1Usage(w http.ResponseWriter, r *http.Request) {
	if s.serviceName == "switchboard" {
		s.compatPool(w, r, false)
		return
	}
	now := s.nowFn()
	if s.demo {
		d := s.demoFor(r)
		writeJSONCompressed(w, r, http.StatusOK, map[string]any{
			"version":       1,
			"service":       s.serviceName,
			"evaluatedAt":   now.UTC().Format(time.RFC3339),
			"health":        d.Pool.Health,
			"accounts":      d.Pool.Accounts,
			"providerNames": d.Pool.ProviderNames,
			"dryRun":        d.Pool.Settings.DryRun,
		})
		return
	}
	var snap pool.PoolSnapshot
	if s.pool != nil {
		snap = s.pool.Snapshot()
	} else {
		snap = pool.PoolSnapshot{Accounts: []pool.AccountStatus{}}
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{
		"version":       1,
		"service":       s.serviceName,
		"evaluatedAt":   now.UTC().Format(time.RFC3339),
		"health":        snap.Health,
		"accounts":      snap.Accounts,
		"providerNames": snap.ProviderNames,
		"dryRun":        snap.Settings.DryRun,
	})
}

func setRetryAfter(w http.ResponseWriter, remaining time.Duration) {
	seconds := max(1, int((remaining+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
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
		setRetryAfter(w, nextAt.Sub(s.nowFn()))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"accepted":      false,
			"nextAllowedAt": nextAt.UTC().Format(time.RFC3339Nano),
		})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"accepted":      true,
		"nextAllowedAt": nextAt.UTC().Format(time.RFC3339Nano),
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
		a, err := s.demoFor(r).Pool.FindActiveAccount(body.Account)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "account": a.Name, "demo": true})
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
			resp["nextAllowedAt"] = nextAt.UTC().Format(time.RFC3339Nano)
			if code == http.StatusTooManyRequests {
				setRetryAfter(w, nextAt.Sub(s.nowFn()))
			}
		}
		writeJSON(w, code, resp)
		return
	}
	writeJSON(w, code, map[string]any{"accepted": true, "nextAllowedAt": nextAt.UTC().Format(time.RFC3339Nano)})
}

type upstreamSummary struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Origin string `json:"origin"`
}

type dashboardResponse struct {
	AlertCount   int    `json:"alertCount"`
	ReadOnly     bool   `json:"readOnly"`
	Service      string `json:"service"`
	Version      string `json:"version"`
	Demo         bool   `json:"demo"`
	DemoScenario string `json:"demoScenario,omitempty"`
	CSRFToken    string `json:"csrfToken"`
	EvaluatedAt  string `json:"evaluatedAt"`
	GatewayAddr  string `json:"gatewayAddr"`
	ControlAddr  string `json:"controlAddr"`
	Command      string `json:"command,omitempty"`
	// StartsAtLogin is absent where Conduit has no login service, or may not say.
	StartsAtLogin *bool             `json:"startsAtLogin,omitempty"`
	Upstreams     []upstreamSummary `json:"upstreams"`
	Overrides     []pool.Override   `json:"overrides"`
	Watches       []pool.ModelWatch `json:"watches"`
	// DesktopNotices is true where a finished watch also shows a notification on this computer.
	DesktopNotices bool                       `json:"desktopNotices"`
	Pool           pool.PoolSnapshot          `json:"pool"`
	Availability   []pool.ModelAvailability   `json:"availability"`
	ResetWindows   []pool.ResetWindowNotice   `json:"resetWindows"`
	Cooldowns      []proxy.CooldownInfo       `json:"cooldowns"`
	Clients        []policy.ClientSummary     `json:"clients"`
	ClientPolicy   policy.MutablePoliciesFile `json:"clientPolicy"`
	ClientRev      string                     `json:"clientRev"`
	Ledger         policy.LedgerSnapshot      `json:"ledger"`
	Accounting     string                     `json:"accounting"`
	// Served maps an account's authIndex to when it last answered a request.
	Served map[string]string `json:"served"`
	// Unanswered counts today's requests in the traffic log that failed or were refused.
	Unanswered int                       `json:"unanswered,omitempty"`
	Activity   []telemetry.ActivityEvent `json:"activity"`
	UI         ui.OverrideBundle         `json:"ui"`
}

type dashboardLiveHeader struct {
	AlertCount  int    `json:"alertCount"`
	ReadOnly    bool   `json:"readOnly"`
	Service     string `json:"service"`
	Version     string `json:"version"`
	Demo        bool   `json:"demo"`
	CSRFToken   string `json:"csrfToken"`
	EvaluatedAt string `json:"evaluatedAt"`
	GatewayAddr string `json:"gatewayAddr"`
	ControlAddr string `json:"controlAddr"`
	Command     string `json:"command,omitempty"`
	// StartsAtLogin is absent where Conduit has no login service, or may not say.
	StartsAtLogin *bool             `json:"startsAtLogin,omitempty"`
	Upstreams     []upstreamSummary `json:"upstreams"`
	Overrides     []pool.Override   `json:"overrides"`
	Watches       []pool.ModelWatch `json:"watches"`
	// DesktopNotices is true where a finished watch also shows a notification on this computer.
	DesktopNotices bool                       `json:"desktopNotices"`
	Pool           pool.PoolSnapshot          `json:"pool"`
	ResetWindows   []pool.ResetWindowNotice   `json:"resetWindows"`
	Cooldowns      []proxy.CooldownInfo       `json:"cooldowns"`
	Clients        []policy.ClientSummary     `json:"clients"`
	ClientPolicy   policy.MutablePoliciesFile `json:"clientPolicy"`
	ClientRev      string                     `json:"clientRev"`
	Ledger         policy.LedgerSnapshot      `json:"ledger"`
	Accounting     string                     `json:"accounting"`
	// Served maps an account's authIndex to when it last answered a request.
	Served map[string]string `json:"served"`
	// Unanswered counts today's requests in the traffic log that failed or were refused.
	Unanswered int                       `json:"unanswered,omitempty"`
	Activity   []telemetry.ActivityEvent `json:"activity"`
	UI         ui.OverrideBundle         `json:"ui"`
}

// onThisComputer reports whether a dashboard may see paths on this computer. They can name
// its owner, so one that is open elsewhere, or that only looks, does not get them.
func (s *Server) onThisComputer(r *http.Request) bool {
	return directLoopback(r) && (s.fc == nil || !s.fc.Listeners.Control.ReadOnly)
}

// commandFor returns the command that runs Conduit on this computer.
func (s *Server) commandFor(r *http.Request) string {
	if !s.onThisComputer(r) {
		return ""
	}
	return s.command
}

// startsAtLoginFor says whether the login service is installed on this computer.
func (s *Server) startsAtLoginFor(r *http.Request) *bool {
	if s.demo {
		return new(bool) // The demo tells nothing about the computer it runs on.
	}
	if !s.onThisComputer(r) {
		return nil
	}
	return service.StartsAtLogin()
}

func (s *Server) uiFor(r *http.Request, bundle ui.OverrideBundle) ui.OverrideBundle {
	if !s.onThisComputer(r) {
		bundle.OverridesDir = ""
	}
	return bundle
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	nowISO := now.UTC().Format(time.RFC3339)

	var uiBundle ui.OverrideBundle
	if s.ui != nil {
		uiBundle = s.uiFor(r, s.ui.LoadOverrides())
	} else {
		uiBundle = ui.OverrideBundle{Layout: ui.DefaultLayout()}
	}

	if s.demo {
		d := s.demoFor(r)
		s.observeDemoAlerts(d)
		writeJSONCompressed(w, r, http.StatusOK, &dashboardResponse{
			AlertCount:    s.alerts.Count(),
			Service:       s.serviceName,
			Version:       proxy.Version,
			Demo:          true,
			ReadOnly:      s.fc != nil && s.fc.Listeners.Control.ReadOnly,
			DemoScenario:  d.Scenario,
			CSRFToken:     s.csrfToken,
			EvaluatedAt:   nowISO,
			GatewayAddr:   "127.0.0.1:8317",
			ControlAddr:   cmp.Or(s.demoAddr, "127.0.0.1:8318"),
			Command:       s.commandFor(r),
			StartsAtLogin: s.startsAtLoginFor(r),
			Upstreams: []upstreamSummary{
				{Name: "cliproxy", Kind: "cliproxyapi", Origin: "http://127.0.0.1:8316"},
				{Name: "ollama", Kind: "ollama", Origin: "http://127.0.0.1:11434"},
			},
			Pool:         d.Pool,
			Overrides:    s.currentOverrides(),
			Watches:      s.currentWatches(),
			Availability: d.Availability,
			ResetWindows: d.ResetWindows,
			Cooldowns:    d.Cooldowns,
			Clients:      d.ClientSum,
			ClientPolicy: d.ClientPols,
			ClientRev:    d.ClientRev,
			Ledger:       d.ClientLedger,
			Accounting:   s.accounting(),
			Served:       telemetry.LastServedIn(d.Traffic),
			Unanswered:   telemetry.UnansweredIn(d.Traffic, d.ClientLedger.Day),
			Activity:     d.Activity,
			UI:           uiBundle,
		})
		return
	}

	var upstreams []upstreamSummary
	if s.router != nil {
		all := s.router.All()
		upstreams = make([]upstreamSummary, 0, len(all))
		for _, up := range all {
			upstreams = append(upstreams, upstreamSummary{
				Name:   up.Name,
				Kind:   up.Kind,
				Origin: up.OriginLabel(),
			})
		}
	} else {
		upstreams = []upstreamSummary{}
	}

	var poolSnap pool.PoolSnapshot
	var resetWins []pool.ResetWindowNotice
	if s.pool != nil {
		poolSnap = s.pool.Snapshot()
		if poolSnap.Accounts == nil {
			poolSnap.Accounts = []pool.AccountStatus{}
		}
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
	served, unanswered := map[string]string{}, 0
	if s.telemetry != nil {
		activity, served = s.telemetry.Activity(), s.telemetry.LastServed()
		unanswered = s.telemetry.Unanswered(ledger.Day)
	}

	gwAddr := "127.0.0.1:8317"
	ctrlAddr := "127.0.0.1:8318"
	if s.fc != nil {
		gwAddr = s.fc.Listeners.Local.Addr
		if s.fc.Listeners.Control.Addr != "" {
			ctrlAddr = s.fc.Listeners.Control.Addr
		}
	}

	bp := dashBufPool.Get().(*[]byte)
	buf := getPoolBuffer(&jsonBufPool, 32<<10)
	_ = json.NewEncoder(buf).Encode(&dashboardLiveHeader{
		AlertCount:     s.alerts.Count(),
		Service:        s.serviceName,
		Version:        proxy.Version,
		Demo:           false,
		ReadOnly:       s.fc != nil && s.fc.Listeners.Control.ReadOnly,
		CSRFToken:      s.csrfToken,
		EvaluatedAt:    nowISO,
		GatewayAddr:    gwAddr,
		ControlAddr:    ctrlAddr,
		Command:        s.commandFor(r),
		StartsAtLogin:  s.startsAtLoginFor(r),
		Upstreams:      upstreams,
		Overrides:      s.currentOverrides(),
		Watches:        s.currentWatches(),
		DesktopNotices: s.fc != nil && s.fc.Notifications.Desktop,
		Pool:           poolSnap,
		ResetWindows:   resetWins,
		Cooldowns:      cds,
		Clients:        clientSum,
		ClientPolicy:   clientPols,
		ClientRev:      clientRev,
		Ledger:         ledger,
		Accounting:     s.accounting(),
		Served:         served,
		Unanswered:     unanswered,
		Activity:       activity,
		UI:             uiBundle,
	})
	hdrBytes := bytes.TrimSuffix(buf.Bytes(), []byte("}\n"))
	b := append((*bp)[:0], hdrBytes...)
	putPoolBuffer(&jsonBufPool, buf)
	b = append(b, `,"availability":`...)
	if s.pool != nil {
		b = s.pool.AppendAvailabilityJSON(b, now)
	} else {
		b = append(b, '[', ']')
	}
	b = append(b, "}\n"...)
	writeJSONBytesCompressed(w, r, http.StatusOK, b)
	if cap(b) <= maxPooledJSONBuf {
		*bp = b[:0]
		dashBufPool.Put(bp)
	}
}

type trafficResponse struct {
	generation uint64
	compressed []byte
}

func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request) {
	// The records and insights have no clock-dependent fields. Reuse a single
	// compressed response while idle, never a response from an earlier append.
	cacheable := !s.demo && s.telemetry != nil && acceptsGzipHeader(r.Header.Get("Accept-Encoding"))
	var generation uint64
	if cacheable {
		generation = s.telemetry.TrafficGeneration()
		if cached := s.trafficCache.Load(); cached != nil && cached.generation == generation {
			writeJSONPayload(w, http.StatusOK, cached.compressed, true)
			return
		}
	}
	bp := trafficBufPool.Get().(*[]byte)
	b := (*bp)[:0]
	b = append(b, `{"records":`...)
	var insights telemetry.TrafficInsights
	if s.demo {
		d := s.demoFor(r)
		need := len(d.Traffic)*460 + 2048
		if cap(b) < need {
			b = make([]byte, 0, need)
			b = append(b, `{"records":`...)
		}
		b = telemetry.AppendRequestRecordsJSON(b, d.Traffic)
		insights = d.Insights
	} else if s.telemetry != nil {
		b, insights, generation = s.telemetry.AppendTrafficJSON(b)
	} else {
		b = append(b, '[', ']')
		insights = telemetry.ComputeInsights(nil)
	}
	b = append(b, `,"insights":`...)
	if insBytes, err := json.Marshal(insights); err == nil {
		b = append(b, insBytes...)
	} else {
		b = append(b, "{}"...)
	}
	b = append(b, `,"retention":{"maxRecords":`...)
	b = strconv.AppendInt(b, telemetry.MaxTrafficRecords, 10)
	b = append(b, "}}\n"...)
	var remember func([]byte)
	if cacheable {
		remember = func(compressed []byte) {
			if len(compressed) <= maxPooledJSONBuf && generation == s.telemetry.TrafficGeneration() {
				s.trafficCache.Store(&trafficResponse{generation, bytes.Clone(compressed)})
			}
		}
	}
	writeCompressed(w, r, http.StatusOK, b, remember)
	if cap(b) <= maxPooledJSONBuf {
		*bp = b[:0]
		trafficBufPool.Put(bp)
	}
}

func (s *Server) handleLimitsHistory(w http.ResponseWriter, r *http.Request) {
	account := strings.TrimSpace(r.URL.Query().Get("account"))
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours < 1 || hours > 168 {
		hours = 24
	}
	if s.demo {
		d := s.demoFor(r)
		anchor, _ := s.demoState("", s.nowFn())
		cutoff := anchor.Add(-time.Duration(hours) * time.Hour).UnixMilli()
		pts := []pool.HistoryPoint{}
		for name, history := range d.HistoryByAcct {
			if account != "" && name != account {
				continue
			}
			for _, point := range history {
				if point.At >= cutoff {
					pts = append(pts, point)
				}
			}
		}
		sort.SliceStable(pts, func(i, j int) bool {
			if pts[i].At == pts[j].At {
				return pts[i].Account < pts[j].Account
			}
			return pts[i].At < pts[j].At
		})
		writeJSONCompressed(w, r, http.StatusOK, map[string]any{"account": account, "hours": hours, "points": pts})
		return
	}
	bp := trafficBufPool.Get().(*[]byte)
	b := (*bp)[:0]
	b = append(b, `{"account":`...)
	if acctJSON, err := json.Marshal(account); err == nil {
		b = append(b, acctJSON...)
	} else {
		b = append(b, `""`...)
	}
	b = append(b, `,"hours":`...)
	b = strconv.AppendInt(b, int64(hours), 10)
	b = append(b, `,"points":`...)
	if s.pool != nil {
		b = s.pool.AppendHistoryJSON(b, account, hours)
	} else {
		b = append(b, '[', ']')
	}
	b = append(b, "}\n"...)
	writeJSONBytesCompressed(w, r, http.StatusOK, b)
	if cap(b) <= maxPooledJSONBuf {
		*bp = b[:0]
		trafficBufPool.Put(bp)
	}
}

func (s *Server) handleAnonymizedSnapshot(w http.ResponseWriter, r *http.Request) {
	now := s.nowFn()
	snap := s.accountSnapshot(r)
	// Pseudonymize emails, account IDs, display names, and any references inside
	// reasons/errors. Usage, models and policy still make this a private export.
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

	// Preserve availability signals without exporting upstream diagnostics.
	failure := func(detail string) string {
		if detail != "" {
			return "unavailable"
		}
		return ""
	}
	safeAccounts := make([]map[string]any, 0, len(snap.Accounts))
	for i, a := range snap.Accounts {
		safeID := fmt.Sprintf("%s-account-%d", a.Provider, i+1)
		safeName := safeID + ".json"
		// Failed readings can use the provider diagnostic as the routing
		// reason. The state alone is enough for replay in these cases.
		reason := a.Reason
		if a.Error != "" || a.State == pool.StateUnknown || a.State == pool.StateSignedOut {
			reason = failure(reason)
		} else {
			reason = scrub(reason)
		}
		safeAccounts = append(safeAccounts, map[string]any{
			"id":               safeID,
			"name":             safeName,
			"provider":         a.Provider,
			"email":            fmt.Sprintf("account-%d@example.test", i+1),
			"state":            a.State,
			"priority":         a.Priority,
			"excludedModels":   a.ExcludedModels,
			"reason":           reason,
			"applied":          a.Applied,
			"models":           a.Models,
			"modelsError":      failure(a.ModelsError),
			"proxyUnavailable": a.ProxyUnavailable,
			"cooldowns":        a.Cooldowns,
			"applyError":       failure(a.ApplyError),
			"usage":            a.Usage,
			"usageAt":          a.UsageAt,
			"resetCredits":     unnamedResets(a.ResetCredits, failure),
			"stale":            a.Stale,
			"loginRejected":    a.LoginRejected,
			"error":            failure(a.Error),
			"checkError":       failure(a.CheckError),
		})
	}
	writeJSONCompressed(w, r, http.StatusOK, map[string]any{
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
						Before:  pool.Decision{Name: a.Name, Provider: a.Provider, State: a.State, Priority: a.Priority, ExcludedModels: a.ExcludedModels, Reason: a.Reason, Manual: a.Manual},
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
		// Named are the accounts that somebody has been told would be refilled at once.
		Named []string `json:"named"`
	}
	body.Settings = pool.DefaultPolicySettings()
	body.Settings.CodexCreditModels = []string{}
	// A page from before the update does not know these, and must not turn them off.
	snap := s.accountSnapshot(r)
	body.Settings.UseBankedResets, body.Settings.BankedResetLeadMinutes = snap.Settings.UseBankedResets, snap.Settings.BankedResetLeadMinutes
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if body.Revision == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "a current revision is required"})
		return
	}
	if body.Revision == snap.SettingsRevision && (s.demo || s.pool != nil) && s.refillsUntold(w, snap, body.Settings, body.Named) {
		return
	}
	if s.demo {
		s.demoMu.Lock()
		if body.Revision != fmt.Sprintf("demo-policy-v%d", s.demoPolicyVersion) {
			s.demoMu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]any{"error": "revision conflict"})
			return
		}
		s.demoPolicyVersion++
		revision := fmt.Sprintf("demo-policy-v%d", s.demoPolicyVersion)
		s.demoSettings = &body.Settings
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"settings": body.Settings, "revision": revision})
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
			Severity: "info", Category: "policy", Title: "Routing rules were saved",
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
		Policies json.RawMessage `json:"policies"`
		Revision string          `json:"revision"`
	}
	if err := readJSONBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	var candidate policy.MutablePoliciesFile
	if err := policy.DecodePolicies(body.Policies, &candidate); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "complete client limits are required"})
		return
	}
	if body.Revision == "" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "a current revision is required"})
		return
	}
	if s.demo {
		s.demoMu.Lock()
		if body.Revision != fmt.Sprintf("demo-clients-v%d", s.demoClientVersion) {
			s.demoMu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]any{"error": "revision conflict"})
			return
		}
		s.demoClientVersion++
		revision := fmt.Sprintf("demo-clients-v%d", s.demoClientVersion)
		s.demoClients = &candidate
		s.demoMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"policies": body.Policies, "revision": revision})
		return
	}
	if s.policies == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "client policy manager unavailable"})
		return
	}
	newRev, err := s.policies.ApplyMutablePolicies(candidate, body.Revision)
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
			Severity: "info", Category: "client", Title: "Client rules were saved",
		})
	}
	pols, _, ledger := s.policies.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"policies": pols, "revision": newRev, "ledger": ledger})
}

func (s *Server) handleUIConfigGet(w http.ResponseWriter, r *http.Request) {
	if s.ui == nil {
		writeJSON(w, http.StatusOK, ui.OverrideBundle{Layout: ui.DefaultLayout()})
		return
	}
	writeJSON(w, http.StatusOK, s.uiFor(r, s.ui.LoadOverrides()))
}

func (s *Server) handleUIConfigSave(w http.ResponseWriter, r *http.Request) {
	if s.ui == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "UI manager unavailable"})
		return
	}
	var body struct {
		Layout    json.RawMessage `json:"layout"`
		ThemeCSS  *string         `json:"themeCss"`
		CustomCSS *string         `json:"customCss"`
	}
	if err := readJSONBodyLimited(r, &body, maxUIConfigBodyBytes); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	// Decode onto the saved layout, so a request may leave any field out, as the file may.
	var change func(*ui.LayoutConfig) error
	if len(body.Layout) > 0 && string(body.Layout) != "null" {
		change = func(saved *ui.LayoutConfig) error { return json.Unmarshal(body.Layout, saved) }
	}
	bundle, err := s.ui.SaveOverrides(change, body.ThemeCSS, body.CustomCSS)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.uiFor(r, bundle))
}

func readJSONBody(r *http.Request, dst any) error {
	return readJSONBodyLimited(r, dst, maxControlBodyBytes)
}

func readJSONBodyLimited(r *http.Request, dst any, limit int64) error {
	raw, err := readControlDocument(r, limit)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func readControlDocument(r *http.Request, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("request body exceeds %d bytes", limit)
	}
	if !jsonscan.ValidDocument(raw) {
		return nil, fmt.Errorf("expected a valid JSON document with unique field names")
	}
	return raw, nil
}

const (
	gzipMinJSONBytes = 1024
	maxPooledJSONBuf = 512 << 10
)

var jsonBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 16<<10))
	},
}

var gzBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 16<<10))
	},
}

var trafficBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 64<<10)
		return &b
	},
}

var dashBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 128<<10)
		return &b
	},
}

// Small bounded cache of reusable gzip writers avoids GC-cycle churn of ~780 KiB
// flate compressor states while capping retained idle memory to <= 2 writers.
var gzipWriterCache = make(chan *gzip.Writer, 2)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func acquireGzipWriter(dst io.Writer) *gzip.Writer {
	select {
	case zw := <-gzipWriterCache:
		zw.Reset(dst)
		return zw
	default:
		zw := gzipWriterPool.Get().(*gzip.Writer)
		zw.Reset(dst)
		return zw
	}
}

func releaseGzipWriter(zw *gzip.Writer) {
	zw.Reset(io.Discard)
	select {
	case gzipWriterCache <- zw:
	default:
		gzipWriterPool.Put(zw)
	}
}

func getPoolBuffer(p *sync.Pool, minCap int) *bytes.Buffer {
	buf := p.Get().(*bytes.Buffer)
	buf.Reset()
	if buf.Cap() < minCap {
		buf.Grow(minCap)
	}
	return buf
}

func putPoolBuffer(p *sync.Pool, buf *bytes.Buffer) {
	if buf.Cap() <= maxPooledJSONBuf {
		buf.Reset()
		p.Put(buf)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONCompressed(w http.ResponseWriter, r *http.Request, status int, payload any) {
	buf := getPoolBuffer(&jsonBufPool, 8<<10)
	defer putPoolBuffer(&jsonBufPool, buf)
	enc := json.NewEncoder(buf)
	_ = enc.Encode(payload)
	writeJSONBytesCompressed(w, r, status, buf.Bytes())
}

func writeJSONBytesCompressed(w http.ResponseWriter, r *http.Request, status int, raw []byte) {
	writeCompressed(w, r, status, raw, nil)
}

func writeCompressed(w http.ResponseWriter, r *http.Request, status int, raw []byte, remember func([]byte)) {
	if len(raw) >= gzipMinJSONBytes && r != nil && acceptsGzipHeader(r.Header.Get("Accept-Encoding")) {
		gzBuf := getPoolBuffer(&gzBufPool, 8<<10)
		defer putPoolBuffer(&gzBufPool, gzBuf)
		zw := acquireGzipWriter(gzBuf)
		_, werr := zw.Write(raw)
		cerr := zw.Close()
		releaseGzipWriter(zw)
		if werr == nil && cerr == nil {
			if remember != nil {
				remember(gzBuf.Bytes())
			}
			writeJSONPayload(w, status, gzBuf.Bytes(), true)
			return
		}
	}
	writeJSONPayload(w, status, raw, false)
}

func writeJSONPayload(w http.ResponseWriter, status int, body []byte, compressed bool) {
	hdr := w.Header()
	hdr.Set("Content-Type", "application/json")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")
	if compressed {
		hdr.Add("Vary", "Accept-Encoding")
		hdr.Set("Content-Encoding", "gzip")
	}
	hdr.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func acceptsGzipHeader(ae string) bool {
	if ae == "" {
		return false
	}
	if ae == "gzip" {
		return true
	}
	for len(ae) > 0 {
		var item string
		if comma := strings.IndexByte(ae, ','); comma >= 0 {
			item = ae[:comma]
			ae = ae[comma+1:]
		} else {
			item = ae
			ae = ""
		}
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name := item
		params := ""
		if semi := strings.IndexByte(item, ';'); semi >= 0 {
			name = strings.TrimSpace(item[:semi])
			params = item[semi+1:]
		}
		if !strings.EqualFold(name, "gzip") {
			continue
		}
		if params == "" {
			return true
		}
		for len(params) > 0 {
			var p string
			if semi := strings.IndexByte(params, ';'); semi >= 0 {
				p = params[:semi]
				params = params[semi+1:]
			} else {
				p = params
				params = ""
			}
			p = strings.TrimSpace(p)
			if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
				val := strings.TrimSpace(p[2:])
				if val == "0" || val == "0.0" || val == "0.00" || val == "0.000" {
					return false
				}
			}
		}
		return true
	}
	return false
}
