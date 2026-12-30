package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Version is stamped at build time via -ldflags when cutting a release.
var Version = "0.3.6-beta"

var geminiPathRe = regexp.MustCompile(`^/v1beta/models/(gemini-[a-zA-Z0-9._-]{1,120}):(generateContent|streamGenerateContent|countTokens)$`)

// GatewayOptions configures a full multi-upstream, multi-client Conduit proxy listener.
type GatewayOptions struct {
	Config    *config.FileConfig
	Router    *router.Router
	Policies  *policy.Manager
	Cooldowns *CooldownTracker
	Telemetry *telemetry.Store
	Pool      *pool.Controller
	// MustMove says when a conversation has to leave its account, see engine.MustMove.
	MustMove            func(*engine.Turn) bool
	Logger              *slog.Logger
	AllowedOrigins      []string
	AllowPrivateNetwork *bool
	RequireAuth         bool
	Restricted          bool
	MaxBodyBytes        int64
}

// Server implements Conduit's multi-upstream, multi-client AI proxy gateway
// with CORS + Private Network Access, WebSockets, client budgets, structured
// cooldowns, and zero body logging.
type Server struct {
	fc              *config.FileConfig
	router          *router.Router
	policies        *policy.Manager
	telemetry       *telemetry.Store
	pool            *pool.Controller
	mustMove        func(*engine.Turn) bool
	client          *http.Client // primary upstream client (retained for compatibility & tests)
	cors            CORSConfig
	cooldowns       *CooldownTracker
	log             *slog.Logger
	handler         http.Handler
	requireAuthFlag bool
	restricted      bool
	loopback        bool
	hosts           hostNames
	maxBodyBytes    int64
}

// NewServer constructs a backwards-compatible single-upstream Conduit gateway
// from a flat Config (preserving all v0.2.0 env/flag semantics and unit tests).
func NewServer(cfg config.Config, client *http.Client, log *slog.Logger) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	fc := config.FromSimpleConfig(cfg)
	rtr, err := router.New(context.Background(), fc, client)
	if err != nil {
		return nil, err
	}
	mgr, err := policy.NewManager(context.Background(), fc, nil)
	if err != nil {
		return nil, err
	}
	return NewGateway(GatewayOptions{
		Config:              fc,
		Router:              rtr,
		Policies:            mgr,
		Cooldowns:           NewCooldownTracker(nil),
		Logger:              log,
		AllowedOrigins:      fc.Listeners.Local.CORS.AllowedOrigins,
		AllowPrivateNetwork: fc.Listeners.Local.CORS.AllowPrivateNetwork,
		RequireAuth:         fc.Listeners.Local.RequireAuth,
		MaxBodyBytes:        fc.Listeners.Local.MaxBodyBytes,
	})
}

// NewGateway constructs a full Conduit inference listener from GatewayOptions.
func NewGateway(opts GatewayOptions) (*Server, error) {
	if opts.Config == nil || opts.Router == nil {
		return nil, errors.New("gateway requires Config and Router")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cooldowns := opts.Cooldowns
	if cooldowns == nil {
		cooldowns = NewCooldownTracker(nil)
	}
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = opts.Config.Listeners.Local.MaxBodyBytes
	}
	if maxBody <= 0 {
		maxBody = 16 << 20
	}

	var defaultClient *http.Client
	if def := opts.Router.Default(); def != nil {
		defaultClient = def.Client
	}

	s := &Server{
		fc:              opts.Config,
		router:          opts.Router,
		policies:        opts.Policies,
		telemetry:       opts.Telemetry,
		pool:            opts.Pool,
		mustMove:        opts.MustMove,
		client:          defaultClient,
		cors:            NewCORSConfigWithOptions(opts.AllowedOrigins, opts.AllowPrivateNetwork),
		cooldowns:       cooldowns,
		log:             logger,
		requireAuthFlag: opts.RequireAuth,
		restricted:      opts.Restricted,
		loopback:        opts.Config.Listeners.Local.IsLoopback(),
		hosts:           newHostNames(opts.Config.Listeners.Local.Addr, opts.AllowedOrigins),
		maxBodyBytes:    maxBody,
	}

	mux := http.NewServeMux()
	if !s.restricted {
		mux.HandleFunc("GET /healthz", s.handleHealth)
		// Someone who opens the gateway port in a browser wants the dashboard.
		// Same status and headers as any other unknown path, with a way on.
		wayOn := "There is no dashboard here. To get one, stop Conduit and run conduit setup."
		if slices.ContainsFunc(opts.Config.Listeners.Controls(), func(c *config.ControlListenerConfig) bool {
			return c.Addr != "" && c.DashboardEnabled()
		}) {
			wayOn = "To see the dashboard, run conduit dashboard."
		}
		mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "This is the Conduit gateway, for tools. "+wayOn, http.StatusNotFound)
		})
	}
	mux.HandleFunc("GET /v1/models", s.withAuth("models", s.handleModels))
	mux.HandleFunc("GET /v1/responses", s.withAuth("responses", func(w http.ResponseWriter, r *http.Request, cl *policy.Client) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			s.handleResponsesWS(w, r, cl)
			return
		}
		writeJSON(w, http.StatusUpgradeRequired, map[string]any{
			"error": map[string]any{"message": "GET /v1/responses requires a WebSocket upgrade.", "type": "invalid_request_error"},
		})
	}))
	mux.HandleFunc("POST /v1/responses", s.withAuth("responses", func(w http.ResponseWriter, r *http.Request, cl *policy.Client) {
		s.handleInference(w, r, cl, "responses", "/responses")
	}))
	mux.HandleFunc("POST /v1/chat/completions", s.withAuth("chat", func(w http.ResponseWriter, r *http.Request, cl *policy.Client) {
		s.handleInference(w, r, cl, "chat", "/chat/completions")
	}))
	mux.HandleFunc("POST /v1/messages", s.withAuth("messages", func(w http.ResponseWriter, r *http.Request, cl *policy.Client) {
		s.handleInference(w, r, cl, "messages", "/messages")
	}))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.withAuth("messages_count", func(w http.ResponseWriter, r *http.Request, cl *policy.Client) {
		s.handleInference(w, r, cl, "messages_count", "/messages/count_tokens")
	}))
	mux.HandleFunc("POST /v1beta/models/{spec}", s.withAuth("gemini", s.handleGemini))

	s.handler = s.cors.Wrap(s.logMiddleware(s.guardHost(mux)))
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type authedHandler func(http.ResponseWriter, *http.Request, *policy.Client)

func (s *Server) withAuth(route string, next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		isGemini := route == "gemini"
		isClaude := route == "messages" || route == "messages_count"

		// Enforce exact query boundaries on restricted listeners.
		if s.restricted && r.URL.RawQuery != "" {
			allowedQuery := (isClaude && r.URL.RawQuery == "beta=true") || (isGemini && r.URL.RawQuery == "alt=sse")
			if !allowedQuery {
				writeLocalError(w, route, http.StatusNotFound, "not_found", "Route not found.")
				return
			}
		}

		needAuth := s.requireAuthFlag || s.restricted
		token, conflict := extractClientToken(r, isGemini)
		if conflict {
			writeLocalError(w, route, http.StatusUnauthorized, "authentication_error", "Conflicting authentication headers.")
			return
		}

		var cl *policy.Client
		ok := !needAuth
		if s.policies != nil {
			cl, ok = s.policies.ResolveRequest(token, needAuth)
		}
		if !ok {
			s.recordRefusal(time.Now(), r, "unknown", "", "", "http", "", http.StatusUnauthorized, "authentication")
			message := "Conduit does not recognize this client key."
			if token == "" {
				message = "This request has no client key, and Conduit needs one."
			}
			writeLocalError(w, route, http.StatusUnauthorized, "authentication_error", message)
			return
		}

		// Session headers can drive SDK affinity and service-tier lookup as
		// well as traffic attribution. Apply the policy at the common ingress.
		if cl != nil && !cl.AllowThreadHeader {
			for _, name := range threadKeyHeaders {
				r.Header.Del(name)
			}
		}
		if cl != nil && !cl.AllowsRoute(route) {
			s.recordRefusal(time.Now(), r, cl.Name, extractDevice(r, cl), extractThreadKey(r, cl), "http", "", http.StatusNotFound, "policy")
			writeLocalError(w, route, http.StatusNotFound, "not_found", "Route is not permitted for this client.")
			return
		}

		next(w, r, cl)
	}
}

type ssePooledReader struct {
	br *bufio.Reader
	ir idleResetReader
}

var (
	sseReaderPool = sync.Pool{
		New: func() any {
			return &ssePooledReader{
				br: bufio.NewReaderSize(nil, 16*1024),
			}
		},
	}
	copyBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 32*1024)
			return &b
		},
	}
	sniffBufPool = sync.Pool{
		New: func() any {
			return new(bytes.Buffer)
		},
	}
	sseDataPrefix = []byte("data:")
	// Canonical MIME header names avoid textproto.CanonicalMIMEHeaderKey allocations on the hot path.
	safeForwardHeaders = []string{
		"X-Conduit-Session",
		"Anthropic-Version",
		"Anthropic-Beta",
		"Anthropic-Dangerous-Direct-Browser-Access",
		"X-App",
		"X-Claude-Code-Session-Id",
		"Openai-Beta",
		"Originator",
		"Session_id",
		"Conversation_id",
		"User-Agent",
	}
	sessionIDHeaders = []string{"Session_id", "Conversation_id", "X-Conduit-Session", "X-Loom-Thread-Id"}
	threadKeyHeaders = []string{"X-Loom-Thread-Id", "X-Conduit-Session", "X-Claude-Code-Session-Id", "Session_id", "Conversation_id"}
)

func extractClientToken(r *http.Request, isGemini bool) (token string, conflict bool) {
	var bearer string
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(r.Header.Values("Authorization")) > 1 {
		return "", true
	}
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "bearer ") {
		bearer = strings.TrimSpace(auth[7:])
	}
	altHeader := "X-Api-Key"
	if isGemini {
		altHeader = "X-Goog-Api-Key"
	}
	if len(r.Header.Values(altHeader)) > 1 {
		return "", true
	}
	altKey := strings.TrimSpace(r.Header.Get(altHeader))
	if bearer != "" && altKey != "" && bearer != altKey {
		return "", true
	}
	if bearer != "" {
		return bearer, false
	}
	return altKey, false
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap supports http.ResponseController (e.g., WebSocket hijack & write deadlines).
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func (s *Server) logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		completed := false
		defer func() {
			aborted := !completed || r.Context().Err() != nil
			if rec.status == 0 && !aborted {
				rec.status = http.StatusOK
			}
			s.logRequest(r, rec.status, time.Since(start), aborted)
		}()
		next.ServeHTTP(rec, r)
		completed = true
	})
}

func (s *Server) logRequest(r *http.Request, status int, duration time.Duration, aborted bool) {
	sessionTag := ""
	if raw := strings.TrimSpace(r.Header.Get("X-Conduit-Session")); raw != "" {
		sum := sha256.Sum256([]byte(raw))
		sessionTag = hex.EncodeToString(sum[:4])
	}
	method := r.Method
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
	default:
		method = "other"
	}
	path := "unmatched"
	if _, route, ok := strings.Cut(r.Pattern, " "); ok && !strings.HasPrefix(r.Pattern, "/") {
		path = route
	}
	s.log.Info("proxy_request",
		"method", method,
		"path", path,
		"status", status,
		"aborted", aborted,
		"duration_ms", duration.Milliseconds(),
		"session", sessionTag,
	)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	draining, accounting, activeReqs := false, policy.AccountingOK, 0
	if s.policies != nil {
		draining = s.policies.IsDraining()
		accounting = s.policies.AccountingState()
		activeReqs = s.policies.ActiveRequests()
	}
	ok := !draining && accounting == policy.AccountingOK
	if s.hosts.foreign(r.Host) {
		// Enough for a probe behind a proxy or tunnel, and nothing about the setup.
		writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
		return
	}
	upstreamHost := ""
	if def := s.router.Default(); def != nil {
		upstreamHost = def.OriginLabel()
	}
	upstreams := make([]map[string]any, 0)
	for _, up := range s.router.All() {
		upstreams = append(upstreams, map[string]any{
			"name":   up.Name,
			"kind":   up.Kind,
			"origin": up.OriginLabel(),
		})
	}
	serviceName := "conduit"
	if s.fc != nil && s.fc.Compat.SwitchboardAPI {
		serviceName = "switchboard"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              ok,
		"service":         serviceName,
		"version":         Version,
		"upstreamHost":    upstreamHost,
		"upstreams":       upstreams,
		"authRequired":    s.requiresKey(),
		"activeCooldowns": s.cooldowns.ActiveCount(),
		"activeRequests":  activeReqs,
		"draining":        draining,
		"accounting":      accounting,
	})
}

type modelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by,omitempty"`
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request, client *policy.Client) {
	// Constrained clients with explicit allowedModels receive their exact live
	// allowlist locally without probing upstreams.
	if client != nil && client.AllowedModels != nil {
		list := make([]modelEntry, 0, len(*client.AllowedModels))
		for _, id := range *client.AllowedModels {
			if _, refusal := client.ValidateModel(id); refusal != nil {
				continue
			}
			list = append(list, modelEntry{ID: id, Object: "model", OwnedBy: ownerFromModelID(id)})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		writeJSON(w, http.StatusOK, map[string]any{
			"object": "list",
			"data":   list,
		})
		return
	}

	seen := make(map[string]modelEntry)
	upstreams := s.router.All()
	for _, up := range upstreams {
		for _, m := range up.StaticModels {
			seen[m] = modelEntry{ID: m, Object: "model", OwnedBy: "configured"}
		}
	}

	var firstErr error
	succeededAny := false
	for _, up := range upstreams {
		if err := s.addUpstreamModels(r, up, client, seen); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		} else {
			succeededAny = true
		}
	}

	if !succeededAny && len(seen) == 0 && firstErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": map[string]any{"type": "model_discovery_error", "message": firstErr.Error()},
		})
		return
	}

	list := make([]modelEntry, 0, len(seen))
	for _, entry := range seen {
		if client != nil && len(client.ForbidModelSubstring) > 0 {
			lower := strings.ToLower(entry.ID)
			forbidden := false
			for _, sub := range client.ForbidModelSubstring {
				if s := strings.ToLower(strings.TrimSpace(sub)); s != "" && strings.Contains(lower, s) {
					forbidden = true
					break
				}
			}
			if forbidden {
				continue
			}
		}
		list = append(list, entry)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })

	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   list,
	})
}

func ownerFromModelID(id string) string {
	lower := strings.ToLower(id)
	switch {
	case strings.HasPrefix(lower, "gpt-"):
		return "openai"
	case strings.HasPrefix(lower, "claude-"):
		return "anthropic"
	case strings.HasPrefix(lower, "gemini-"):
		return "google"
	case strings.HasPrefix(lower, "grok-"):
		return "xai"
	default:
		return "configured"
	}
}

// A catalog is quick to read. One silent server must not hold back the models
// of the others for as long as an answer may take.
const catalogTimeout = time.Minute

func (s *Server) addUpstreamModels(r *http.Request, up *router.Upstream, client *policy.Client, seen map[string]modelEntry) error {
	ctx, cancel := context.WithTimeout(r.Context(), catalogTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, up.V1URL("/models"), nil)
	if err != nil {
		return errors.New("Could not construct the upstream model discovery request.")
	}
	s.applyUpstreamHeaders(req, r, up, client, false, false)
	resp, err := up.Client.Do(req)
	if err != nil {
		return errors.New("Could not reach the upstream model catalog. Check your model runner and upstream URL.")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Upstream model discovery returned HTTP %d.", resp.StatusCode)
	}
	var catalog struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&catalog); err != nil || (catalog.Data == nil && catalog.Models == nil) {
		return errors.New("The upstream response did not contain a valid model catalog.")
	}
	for _, item := range catalog.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			owner := item.OwnedBy
			if owner == "" {
				owner = up.Name
			}
			seen[id] = modelEntry{ID: id, Object: "model", OwnedBy: owner}
		}
	}
	for _, item := range catalog.Models {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.Name)
		}
		if id != "" {
			seen[id] = modelEntry{ID: id, Object: "model", OwnedBy: up.Name}
		}
	}
	return nil
}

func (s *Server) handleGemini(w http.ResponseWriter, r *http.Request, client *policy.Client) {
	matches := geminiPathRe.FindStringSubmatch(r.URL.Path)
	if len(matches) != 3 {
		writeLocalError(w, "gemini", http.StatusNotFound, "not_found", "Invalid Gemini model path.")
		return
	}
	modelID := matches[1]
	if client != nil {
		if _, rErr := client.ValidateModel(modelID); rErr != nil {
			s.recordRefusal(time.Now(), r, client.Name, extractDevice(r, client), extractThreadKey(r, client), "http", modelID, rErr.HTTPStatus, rErr.Reason)
			writeLocalError(w, "gemini", rErr.HTTPStatus, rErr.Type, rErr.Message)
			return
		}
	}
	// Never forward credentials or other caller query parameters upstream.
	target := r.URL.Path
	if r.URL.Query().Get("alt") == "sse" {
		target += "?alt=sse"
	}
	s.dispatchHTTP(w, r, client, "gemini", modelID, target, true)
}

func (s *Server) handleInference(w http.ResponseWriter, r *http.Request, client *policy.Client, routeName, upstreamSuffix string) {
	if r.URL.RawQuery == "beta=true" && (routeName == "messages" || routeName == "messages_count") {
		upstreamSuffix += "?beta=true"
	}
	s.dispatchHTTP(w, r, client, routeName, "", upstreamSuffix, false)
}

func (s *Server) dispatchHTTP(w http.ResponseWriter, r *http.Request, client *policy.Client, routeName, presetModel, upstreamTarget string, rootRelative bool) {
	start := time.Now()
	clientName := clientLabel(client)
	device := extractDevice(r, client)
	threadKey := extractThreadKey(r, client)

	maxBody := s.maxBodyBytes
	if client != nil && client.MaxBodyBytes > 0 && client.MaxBodyBytes < maxBody {
		maxBody = client.MaxBodyBytes
	}

	var rc *http.ResponseController
	if s.fc != nil && s.fc.Timeouts.BodyRead.Duration > 0 {
		rc = http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(s.fc.Timeouts.BodyRead.Duration))
	}
	var bodyBytes []byte
	var err error
	if r.ContentLength <= maxBody {
		bodyBytes, err = readBoundedBody(r.Body, r.ContentLength, maxBody)
	}
	if rc != nil {
		_ = rc.SetReadDeadline(time.Time{})
	}
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", presetModel, http.StatusRequestTimeout, "policy")
			writeLocalError(w, routeName, http.StatusRequestTimeout, "request_timeout", "Timed out reading request body.")
			return
		}
		writeLocalError(w, routeName, http.StatusBadRequest, "invalid_request_error", "Could not read request body.")
		return
	}
	if r.ContentLength > maxBody || int64(len(bodyBytes)) > maxBody {
		s.recordRefusal(start, r, clientName, device, threadKey, "http", presetModel, http.StatusRequestEntityTooLarge, "policy")
		writeLocalError(w, routeName, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request payload exceeds proxy size limit.")
		return
	}

	forwardBody := bodyBytes
	modelKey := presetModel
	requestedTier := ""
	if !rootRelative {
		var rErr *policy.RefusalError
		forwardBody, modelKey, rErr = client.ProcessJSONBody(bodyBytes, routeName)
		if rErr != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, rErr.HTTPStatus, rErr.Reason)
			writeLocalError(w, routeName, rErr.HTTPStatus, rErr.Type, rErr.Message)
			return
		}
		if routeName == "responses" || routeName == "chat" {
			requestedTier = telemetry.ExtractServiceTier(forwardBody)
		}
	}

	up, err := s.router.Resolve(modelKey)
	if err != nil {
		writeLocalError(w, routeName, http.StatusBadGateway, "proxy_error", "No configured upstream matches the requested model.")
		return
	}

	if rootRelative && client != nil {
		forwarded, _ := client.ValidateModel(modelKey)
		// External Gemini paths cannot express a provider prefix.
		if forwarded != modelKey && !up.Embedded {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, 403, "policy")
			writeLocalError(w, routeName, 403, "policy_denied", "The required provider pin cannot be applied to this Gemini route.")
			return
		}
		forwardBody, err = geminiBody(bodyBytes, client.MaxOutputTokens, strings.HasSuffix(r.URL.Path, ":countTokens"))
		if err != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, 400, "policy")
			writeLocalError(w, routeName, 400, "invalid_request_error", "Invalid Gemini request or conflicting generation settings.")
			return
		}
	}

	var turn *engine.Turn
	if up.Embedded {
		forwardBody, turn, err = embeddedRequest(forwardBody, modelKey, routeName, client, false)
		if err != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", "", 400, "policy")
			writeLocalError(w, routeName, 400, "invalid_request_error", "Invalid model, provider or billing tier.")
			return
		}
		requestedTier = turn.Tier
		ready := s.pool.WaitForInitialCheck(r.Context())
		if r.Context().Err() != nil {
			return
		}
		status, reason, code, message := 503, "maintenance", poolStarting, ""
		headers := http.Header{"Retry-After": {"1"}}
		if ready {
			status, reason, code, headers = 400, "policy", modelNotFound, nil
			message = s.missingAccount(modelKey)
		}
		if !ready || message != "" {
			s.recordTelemetry(telemetry.RequestRecord{
				StartedAt: start.UTC().Format(time.RFC3339), CompletedAt: time.Now().UTC().Format(time.RFC3339),
				LatencyMs: time.Since(start).Milliseconds(), Client: clientName, Device: device, ThreadKey: threadKey,
				Method: r.Method, Route: registeredRouteLabel(r), Transport: "http", Model: modelKey,
				Status: "refused", HTTPStatus: status, Reason: reason, ErrorCode: code,
			})
			writeHTTPFailure(w, status, headers, routeName, code, message)
			return
		}
	}

	// Enforce active cooldown immediately without hammering upstream or falling
	// back silently to another paid provider.
	if active, retrySec, until, reason := s.cooldowns.Active(modelKey); active {
		s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, http.StatusTooManyRequests, "cooldown")
		if up.Embedded && claudeRoute(routeName) {
			w.Header().Set("X-Conduit-Cooldown-Until", until.UTC().Format(time.RFC3339Nano))
			hdr := http.Header{"Retry-After": {strconv.Itoa(retrySec)}}
			safeHTTPError(w, 429, hdr, routeName)
			return
		}
		writeCooldownError(w, routeName, modelKey, retrySec, until, reason)
		return
	}

	// A reading that ran out is no reason to refuse. Get a new one, and say so if that takes
	// longer than a request can wait.
	if turn != nil {
		retry, waiting := s.pool.WaitForReading(r.Context(), turn.Route())
		if r.Context().Err() != nil {
			return
		}
		if waiting {
			s.recordTelemetry(telemetry.RequestRecord{
				StartedAt: start.UTC().Format(time.RFC3339), CompletedAt: time.Now().UTC().Format(time.RFC3339),
				LatencyMs: time.Since(start).Milliseconds(), Client: clientName, Device: device, ThreadKey: threadKey,
				Method: r.Method, Route: registeredRouteLabel(r), Transport: "http", Model: modelKey,
				Status: "refused", HTTPStatus: http.StatusServiceUnavailable, Reason: "maintenance", ErrorCode: usageCheckPending,
			})
			headers := http.Header{"Retry-After": {strconv.Itoa(retrySeconds(retry))}}
			writeHTTPFailure(w, http.StatusServiceUnavailable, headers, routeName, usageCheckPending, "")
			return
		}
	}

	// Enforce client credits="preserve" fail-closed against credit-only pooled models.
	if blocked, retrySec := s.creditPreserveBlocked(client, modelKey, up); blocked {
		s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, http.StatusTooManyRequests, "policy")
		if retrySec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		}
		writeLocalError(w, routeName, http.StatusTooManyRequests, "credits_preserve",
			"No account has confirmed allowance left for this model, and this client may not spend credits.")
		return
	}

	// Enforce concurrency limits, interactive slot reservations, and UTC daily budgets.
	var lease *policy.Lease
	if s.policies != nil {
		reserve := client.TokenReserve(len(forwardBody))
		var rErr *policy.RefusalError
		lease, rErr = s.policies.Admit(client, reserve)
		if rErr != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, rErr.HTTPStatus, rErr.Reason)
			writeLocalError(w, routeName, rErr.HTTPStatus, rErr.Type, rErr.Message)
			return
		}
		defer func() {
			if lease != nil {
				lease.Settle(nil, false)
			}
		}()
	}

	if up.Embedded && routeName == "responses" {
		forwardBody = compressToolImages(r.Context(), client, forwardBody)
	}
	targetURL := up.V1URL(upstreamTarget)
	if rootRelative {
		targetURL = up.RootURL(upstreamTarget)
	}

	upCtx, upCancel := context.WithCancel(r.Context())
	defer upCancel()

	if turn != nil {
		turn.Check = s.dispatchCheck(lease, modelKey, up)
		session := &engine.Session{}
		session.Set(turn)
		defer session.Set(nil)
		upCtx = engine.WithSession(upCtx, session)
	}
	upReq, err := http.NewRequestWithContext(upCtx, http.MethodPost, targetURL, bytes.NewReader(forwardBody))
	if err != nil {
		writeLocalError(w, routeName, http.StatusBadGateway, "proxy_error", "Could not construct upstream request.")
		return
	}
	if lease != nil {
		if refusal := lease.Revalidate(modelKey); refusal != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, refusal.HTTPStatus, refusal.Reason)
			writeLocalError(w, routeName, refusal.HTTPStatus, refusal.Type, refusal.Message)
			return
		}
	}
	if current, err := s.router.Resolve(modelKey); err != nil || current != up {
		s.recordRefusal(start, r, clientName, device, threadKey, "http", modelKey, 503, "maintenance")
		writeLocalError(w, routeName, 503, "route_changed", "The model route changed. Retry the request.")
		return
	}
	s.applyUpstreamHeaders(upReq, r, up, client, true, rootRelative)

	rec := telemetry.RequestRecord{
		StartedAt: start.UTC().Format(time.RFC3339), Client: clientName, Device: device, ThreadKey: threadKey,
		Method: r.Method, Route: registeredRouteLabel(r), Transport: "http", Upstream: up.Name, Model: modelKey,
	}
	resp, err := up.Client.Do(upReq)
	if err != nil {
		rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
		rec.Status, rec.Reason, rec.HTTPStatus = "failed", "upstream", http.StatusBadGateway
		rec.ErrorCode = "upstream_unreachable"
		if r.Context().Err() != nil {
			rec.Status, rec.Reason, rec.HTTPStatus, rec.ErrorCode = "aborted", "aborted", 0, "client_disconnected"
		}
		if turn != nil {
			turn.Finish(&rec)
		} else {
			rec.Attempts = 1
		}
		s.recordTelemetry(rec)
		if rec.Status == "aborted" {
			return
		}
		writeLocalError(w, routeName, http.StatusBadGateway, "upstream_unreachable", s.unreachableMessage(up, err))
		return
	}
	defer func() { _ = resp.Body.Close() }()

	received := s.cooldowns.nowFn()
	retryHint := responseRetryDelay(resp, turn, received)
	// The accounts are waiting, and not the model. Nothing was sent to a provider.
	unread := false
	if turn != nil && resp.StatusCode == http.StatusServiceUnavailable {
		if retry, waiting := turn.AwaitsReading(); waiting {
			retryHint, unread = retry, true
		}
	}
	if !unread && (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) {
		retrySec, until := s.recordCooldown(modelKey, up.Name, resp.StatusCode, received, retryHint)
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		w.Header().Set("X-Conduit-Cooldown-Until", until.UTC().Format(time.RFC3339Nano))
	} else if retryHint >= 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retrySeconds(retryHint)))
	}

	embeddedError := up.Embedded && resp.StatusCode >= 300
	ct := ""
	if !embeddedError {
		if session := strings.TrimSpace(r.Header.Get("X-Conduit-Session")); session != "" {
			w.Header().Set("X-Conduit-Session", session)
		}
		ct = resp.Header.Get("Content-Type")
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	isSSE := containsASCIIFold(ct, "text/event-stream")
	if isSSE {
		w.Header().Set("X-Accel-Buffering", "no")
	}

	var usage telemetry.TokenUsage
	var observedTier string
	var streamIdle time.Duration
	if s.fc != nil {
		streamIdle = s.fc.Timeouts.StreamIdle.Duration
	}
	var upstreamAborted, clientClosed bool
	var outcome eventResult
	if embeddedError {
		rec.ErrorCode = httpFailureCode(resp.StatusCode, routeName, resp.Body)
		if unread {
			rec.ErrorCode = usageCheckPending
		}
		writeHTTPFailure(w, resp.StatusCode, w.Header(), routeName, rec.ErrorCode, signedOutMessage(resp.StatusCode, modelKey))
	} else {
		w.WriteHeader(resp.StatusCode)
		if isSSE {
			src := safeEventStream(resp.Body, routeName)
			src.passthrough = !up.Embedded
			upstreamAborted, clientClosed = streamBodyWithUsage(w, src, &usage, &observedTier, streamIdle, upCancel)
			outcome = src.result
			if up.Embedded && outcome.status == 0 && !outcome.complete && !clientClosed {
				upstreamAborted = true
			}
		} else {
			upstreamAborted, clientClosed = copyJSONWithUsage(w, resp.Body, &usage, &observedTier, streamIdle, upCancel, &outcome)
		}
	}
	rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
	rec.HTTPStatus = resp.StatusCode
	rec.InputTokens, rec.OutputTokens = usage.InputTokens, usage.OutputTokens
	rec.CacheReadTokens, rec.CacheWriteTokens = usage.CacheReadTokens, usage.CacheWriteTokens
	switch {
	case clientClosed || r.Context().Err() != nil:
		rec.Status, rec.Reason = "aborted", "aborted"
		rec.ErrorCode = "client_disconnected"
	// On external failures the HTTP status and its hint take precedence.
	// An error body must not reset a short cooldown to the default.
	case outcome.status != 0 && resp.StatusCode >= 200 && resp.StatusCode < 300:
		rec.Status, rec.Reason = "failed", telemetry.FailureReason(outcome.status)
		rec.ErrorCode = outcome.code
		s.eventCooldown(modelKey, up.Name, outcome)
	case upstreamAborted:
		rec.Status, rec.Reason = "aborted", "aborted"
		rec.ErrorCode = "upstream_interrupted"
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		rec.Status, rec.Reason = "failed", telemetry.FailureReason(resp.StatusCode)
	default:
		rec.Status, rec.Reason = "success", "none"
	}

	effectiveTier := requestedTier
	if turn != nil {
		_, effectiveTier = turn.Finish(&rec)
	} else {
		status := "failed"
		if rec.Status == "success" {
			status = "success"
		}
		rec.Attempts = 1
		rec.RouteAttempts = []telemetry.RouteAttempt{{
			Upstream: up.Name, Status: status, Transport: "http", Reason: rec.Reason, ErrorCode: rec.ErrorCode,
			HTTPStatus: resp.StatusCode, LatencyMs: rec.LatencyMs, InputTokens: usage.InputTokens,
			OutputTokens: usage.OutputTokens, CacheReadTokens: usage.CacheReadTokens, CacheWriteTokens: usage.CacheWriteTokens,
		}}
	}
	if lease != nil {
		settleTurn(lease, usage, &rec)
		lease = nil
	}
	if rec.Attempts > 0 && (turn != nil || routeName == "responses" || routeName == "chat") {
		s.recordTier(r, modelKey, requestedTier, effectiveTier, observedTier)
	}
	s.recordTelemetry(rec)

	if upstreamAborted {
		panic(http.ErrAbortHandler)
	}
}

// Check the live route as well as the lease. A config reload can move a
// model without changing its client's profile during a refresh or retry.
func (s *Server) dispatchCheck(lease *policy.Lease, model string, original *router.Upstream) func() bool {
	return func() bool {
		if lease == nil || lease.Revalidate(model) != nil {
			return false
		}
		current, err := s.router.Resolve(model)
		return err == nil && current == original
	}
}

func (s *Server) recordTier(r *http.Request, model, requested, effective, observed string) {
	if s.telemetry == nil || model == "" || (requested == "" && observed == "") {
		return
	}
	if requested == "" {
		requested = "default"
	}
	d := telemetry.ServiceTierDecision{Model: model, Requested: requested, Effective: effective, At: time.Now().UnixMilli()}
	if observed != "" {
		d.Observed = &observed
	}
	for _, sid := range extractSessionIDs(r) {
		s.telemetry.RecordServiceTier(sid, d)
	}
}

func (s *Server) eventCooldown(model, upstream string, result eventResult) {
	if result.status != http.StatusTooManyRequests && result.status != http.StatusServiceUnavailable {
		return
	}
	delay := s.fc.Cooldowns.Default.Duration
	if result.retry > 0 {
		delay = time.Duration(result.retry) * time.Second
	}
	s.recordCooldown(model, upstream, result.status, s.cooldowns.nowFn(), delay)
}

func (s *Server) recordCooldown(model, upstream string, status int, now time.Time, delay time.Duration) (int, time.Time) {
	if delay < 0 {
		delay = s.fc.Cooldowns.Default.Duration
	}
	seconds, until := s.cooldowns.record(model, now, delay, fmt.Sprintf("Upstream returned HTTP %d", status))
	if s.telemetry != nil {
		title, detail := cooldownEvent(model, status, seconds)
		s.telemetry.RecordActivity(telemetry.ActivityEvent{
			Severity: "warn", Category: "cooldown", Title: title, Detail: detail, Model: model, Upstream: upstream,
		})
	}
	return seconds, until
}

// cooldownEvent says that a model was put on hold, for how long and why. The activity log is
// read hours later, so it is told in the past tense.
func cooldownEvent(model string, status, seconds int) (title, detail string) {
	why := "The provider could not take the request"
	if status == http.StatusTooManyRequests {
		why = "The provider asked for a break after too many requests"
	}
	wait := fmt.Sprintf("%d seconds", seconds)
	switch {
	case seconds == 1:
		wait = "a second"
	case seconds >= 120:
		wait = fmt.Sprintf("%d minutes", (seconds+59)/60)
	}
	return fmt.Sprintf("%s had to cool down for %s", model, wait), fmt.Sprintf("%s (HTTP %d).", why, status)
}

func (s *Server) creditPreserveBlocked(client *policy.Client, modelKey string, up *router.Upstream) (blocked bool, retryAfterSec int) {
	if client == nil || client.Credits != "preserve" || s.pool == nil || modelKey == "" {
		return false, 0
	}
	// A controller can also be supplied directly with a single external proxy.
	if !up.Pooled && !(up.Kind == "cliproxyapi" && len(s.fc.Upstreams) == 1) {
		return false, 0
	}
	return s.pool.CreditPreserveBlocked(modelKey, time.Now())
}

func (s *Server) applyUpstreamHeaders(upReq, incoming *http.Request, up *router.Upstream, client *policy.Client, hasJSONBody, isGemini bool) {
	if hasJSONBody {
		ct := incoming.Header.Get("Content-Type")
		if ct == "" {
			ct = "application/json"
		}
		upReq.Header.Set("Content-Type", ct)
	}
	if accept := incoming.Header.Get("Accept"); accept != "" {
		upReq.Header.Set("Accept", accept)
	}

	// Forward safe protocol & session headers; never forward x-forwarded-*,
	// forwarded, x-switchboard-*, x-conduit-device, or x-loom-thread-id.
	for _, h := range safeForwardHeaders {
		if v := strings.TrimSpace(incoming.Header.Get(h)); v != "" {
			// Constrained non-interactive app clients don't pass session hierarchy headers.
			if client != nil && !client.Interactive && (h == "X-Claude-Code-Session-Id" || h == "Session_id" || h == "Conversation_id") {
				continue
			}
			upReq.Header.Set(h, v)
		}
	}
	for name, vals := range incoming.Header {
		if len(name) >= 12 && strings.EqualFold(name[:12], "x-stainless-") && len(vals) > 0 {
			upReq.Header.Set(name, vals[0])
		}
	}

	// Resolve outbound upstream credential (client override -> upstream config -> passthrough when auth disabled).
	outKey := ""
	if client != nil && client.UpstreamKey != "" {
		outKey = client.UpstreamKey
	} else if up != nil && up.APIKey != "" {
		outKey = up.APIKey
	}

	signedIdentity(upReq.Header, incoming, up, client)
	if outKey != "" {
		upReq.Header.Set("Authorization", "Bearer "+outKey)
		if isGemini {
			upReq.Header.Set("X-Goog-Api-Key", outKey)
		} else if strings.HasSuffix(upReq.URL.Path, "/messages") ||
			strings.HasSuffix(upReq.URL.Path, "/messages/count_tokens") ||
			upReq.Header.Get("Anthropic-Version") != "" {
			upReq.Header.Set("X-Api-Key", outKey)
		}
	} else if !s.requireAuthFlag && (s.policies == nil || !s.policies.HasAuthClients()) {
		if auth := strings.TrimSpace(incoming.Header.Get("Authorization")); auth != "" {
			upReq.Header.Set("Authorization", auth)
		}
		if xKey := strings.TrimSpace(incoming.Header.Get("X-Api-Key")); xKey != "" {
			upReq.Header.Set("X-Api-Key", xKey)
		}
		if isGemini {
			if gKey := strings.TrimSpace(incoming.Header.Get("X-Goog-Api-Key")); gKey != "" {
				upReq.Header.Set("X-Goog-Api-Key", gKey)
			}
		}
	}
}

type idleResetReader struct {
	src         io.Reader
	timer       *time.Timer
	idleTimeout time.Duration
}

func (ir *idleResetReader) Read(p []byte) (int, error) {
	n, err := ir.src.Read(p)
	if n > 0 && ir.timer != nil {
		ir.timer.Reset(ir.idleTimeout)
	}
	return n, err
}

func readBoundedBody(r io.Reader, contentLength, maxBody int64) ([]byte, error) {
	limit := min(maxBody, int64(math.MaxInt64-1)) + 1
	initCap := int64(512)
	if contentLength > 0 {
		initCap = min(contentLength, 256<<10) + 1
		if initCap > limit {
			initCap = limit
		}
		if initCap > 256<<10 {
			initCap = 256 << 10
		}
	}
	buf := make([]byte, 0, int(initCap))
	for {
		if int64(len(buf)) >= limit {
			return buf, nil
		}
		if len(buf) == cap(buf) {
			nextCap := cap(buf) * 2
			if nextCap < 512 {
				nextCap = 512
			}
			// Leave room for the final EOF probe without doubling a large known body.
			if int64(len(buf)) <= contentLength && contentLength < int64(nextCap) {
				nextCap = int(contentLength) + 1
			}
			if int64(nextCap) > limit {
				nextCap = int(limit)
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		avail := cap(buf) - len(buf)
		rem := limit - int64(len(buf))
		if int64(avail) > rem {
			avail = int(rem)
		}
		n, err := r.Read(buf[len(buf) : len(buf)+avail])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return buf, err
		}
	}
}

func trimASCIISpace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
}

func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(s) < n {
		return false
	}
	first := lowerNeedle[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	for i := 0; i <= len(s)-n; i++ {
		c := s[i]
		if (c == first || c == firstUpper) && strings.EqualFold(s[i:i+n], lowerNeedle) {
			return true
		}
	}
	return false
}

// For filtered streams, the scanner has already assembled and inspected
// each frame. Write it directly instead of splitting it back into lines.
// Plain readers still need line-by-line usage extraction.
func streamBodyWithUsage(w http.ResponseWriter, src io.Reader, usage *telemetry.TokenUsage, observedTier *string, idleTimeout time.Duration, cancel context.CancelFunc) (upstreamAborted, clientClosed bool) {
	var timer *time.Timer
	if idleTimeout > 0 && cancel != nil {
		timer = time.AfterFunc(idleTimeout, cancel)
		defer timer.Stop()
	}
	if stream, ok := src.(*safeStreamReader); ok {
		stream.usage, stream.observedTier = usage, observedTier
		defer stream.release()
		flusher, canFlush := w.(http.Flusher)
		for {
			if err := stream.nextFrame(); err != nil {
				return err != io.EOF, false
			}
			if timer != nil {
				timer.Reset(idleTimeout)
			}
			n, err := w.Write(stream.pending)
			if err != nil || n != len(stream.pending) {
				return false, true
			}
			stream.pending = nil
			if canFlush {
				flusher.Flush()
			}
		}
	}

	pooled := sseReaderPool.Get().(*ssePooledReader)
	if timer != nil {
		pooled.ir = idleResetReader{src: src, timer: timer, idleTimeout: idleTimeout}
		pooled.br.Reset(&pooled.ir)
	} else {
		pooled.br.Reset(src)
	}
	defer func() {
		pooled.ir = idleResetReader{}
		pooled.br.Reset(nil)
		sseReaderPool.Put(pooled)
	}()
	flusher, canFlush := w.(http.Flusher)
	reader := pooled.br

	var longLine []byte
	for {
		frag, err := reader.ReadSlice('\n')
		var line []byte
		if err == bufio.ErrBufferFull {
			longLine = append(longLine[:0], frag...)
			for err == bufio.ErrBufferFull {
				frag, err = reader.ReadSlice('\n')
				if len(frag) > maxSafeEventBytes-len(longLine) {
					return true, false
				}
				longLine = append(longLine, frag...)
			}
			line = longLine
		} else {
			line = frag
		}

		if len(line) > 0 {
			if len(line) > len(sseDataPrefix) && bytes.HasPrefix(line, sseDataPrefix) {
				payload := trimASCIISpace(line[len(sseDataPrefix):])
				if len(payload) > 0 && payload[0] == '{' {
					wantTier := observedTier != nil && *observedTier == ""
					if t := telemetry.ExtractUsageAndServiceTier(payload, usage, wantTier); t != "" && wantTier {
						*observedTier = t
					}
				}
			}
			if _, wErr := w.Write(line); wErr != nil {
				return false, true
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if err != nil {
			if err != io.EOF {
				return true, false
			}
			return false, false
		}
	}
}

func copyJSONWithUsage(w http.ResponseWriter, src io.Reader, usage *telemetry.TokenUsage, observedTier *string, idleTimeout time.Duration, cancel context.CancelFunc, outcome *eventResult) (upstreamAborted, clientClosed bool) {
	var timer *time.Timer
	if idleTimeout > 0 && cancel != nil {
		timer = time.AfterFunc(idleTimeout, cancel)
		defer timer.Stop()
	}
	flusher, canFlush := w.(http.Flusher)
	bufPtr := copyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyBufPool.Put(bufPtr)

	// Keep only a bounded transient buffer (<= 256 KiB) strictly in-memory for
	// JSON usage and service_tier extraction; never logged or stored.
	sniff := sniffBufPool.Get().(*bytes.Buffer)
	sniff.Reset()
	const maxSniff = 256 << 10
	defer func() {
		sniff.Reset()
		if sniff.Cap() <= maxSniff {
			sniffBufPool.Put(sniff)
		}
	}()

	overflowed := false
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if timer != nil {
				timer.Reset(idleTimeout)
			}
			if !overflowed {
				if sniff.Len()+n <= maxSniff {
					sniff.Write(buf[:n])
				} else {
					overflowed = true
				}
			}
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return false, true
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if err != nil {
			if err != io.EOF {
				return true, false
			}
			if !overflowed && sniff.Len() > 0 {
				if outcome != nil {
					*outcome = reportedFailure(sniff.Bytes(), "")
				}
				wantTier := observedTier != nil && *observedTier == ""
				if t := telemetry.ExtractUsageAndServiceTier(sniff.Bytes(), usage, wantTier); t != "" && wantTier {
					*observedTier = t
				}
			}
			return false, false
		}
	}
}

func extractSessionIDs(r *http.Request) []string {
	var out []string
	for _, h := range sessionIDHeaders {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			dup := false
			for _, existing := range out {
				if existing == v {
					dup = true
					break
				}
			}
			if !dup {
				if out == nil {
					out = make([]string, 0, len(sessionIDHeaders))
				}
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Server) recordTelemetry(rec telemetry.RequestRecord) {
	if s.log != nil && (rec.ErrorCode != "" || rec.Recovery != "") {
		// The traffic ring is short. Keep terminal classifications beyond
		// it, without identifiers, account names or provider text.
		s.log.Info("proxy_outcome", "transport", rec.Transport, "outcome", rec.Status,
			"status", rec.HTTPStatus, "code", rec.ErrorCode, "continuation", rec.Continuation,
			"recovery", rec.Recovery, "attempts", rec.Attempts, "duration_ms", rec.LatencyMs)
	}
	if s.telemetry != nil {
		s.telemetry.RecordRequest(rec)
	}
}

func (s *Server) recordRefusal(start time.Time, r *http.Request, clientName, device, threadKey, transport, model string, httpStatus int, reason string) {
	s.recordTelemetry(telemetry.RequestRecord{
		StartedAt:   start.UTC().Format(time.RFC3339),
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
		LatencyMs:   time.Since(start).Milliseconds(),
		Client:      clientName,
		Device:      device,
		ThreadKey:   threadKey,
		Method:      r.Method,
		Route:       registeredRouteLabel(r),
		Transport:   transport,
		Model:       model,
		Status:      "refused",
		HTTPStatus:  httpStatus,
		Reason:      reason,
		Attempts:    0,
	})
}

func clientLabel(c *policy.Client) string {
	if c == nil || c.Name == "" {
		return policy.Keyless
	}
	return c.Name
}

func extractDevice(r *http.Request, c *policy.Client) string {
	if c != nil && c.Device != "" {
		return c.Device
	}
	if c != nil && !c.AllowDeviceHeader {
		return ""
	}
	// Loom strips inbound legacy headers before setting its own attribution.
	for _, name := range []string{"X-Switchboard-Device", "X-Conduit-Device"} {
		if values := r.Header.Values(name); len(values) > 0 {
			if len(values) != 1 {
				return ""
			}
			return policy.SanitizeDevice(values[0])
		}
	}
	return ""
}

func extractThreadKey(r *http.Request, c *policy.Client) string {
	if c != nil && !c.AllowThreadHeader {
		return ""
	}
	for _, h := range threadKeyHeaders {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return telemetry.HashThreadKey(v)
		}
	}
	return ""
}

func registeredRouteLabel(r *http.Request) string {
	if _, route, ok := strings.Cut(r.Pattern, " "); ok && !strings.HasPrefix(r.Pattern, "/") {
		return route
	}
	return "unmatched"
}

// unreachableMessage separates a server that was never reached, where nothing can
// have run, from one that went silent after the request was sent.
func (s *Server) unreachableMessage(up *router.Upstream, err error) string {
	name := up.Name
	if up.Embedded {
		name = "The provider"
	} else if name == "default" {
		name = "The model server" // the single server of a setup without config.yaml
	}
	var network *net.OpError
	if errors.As(err, &network) && network.Op == "dial" && !up.Embedded {
		return fmt.Sprintf("Conduit could not connect to %s. Nothing was sent. Check that it is running.", strings.Replace(name, "The ", "the ", 1))
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		message := name + " took too long to respond. Check for completed work before retrying."
		// A slow handshake is a timeout too, and waiting longer does not help it.
		if strings.Contains(err.Error(), "awaiting response headers") {
			message += " To wait longer, raise " + s.setting("timeouts.response_header", "CONDUIT_TIMEOUT_SEC") + "."
		}
		return message
	}
	return name + " did not respond. Check for completed work before retrying."
}

func writeCooldownError(w http.ResponseWriter, route, model string, retryAfterSec int, until time.Time, reason string) {
	deadline := until.UTC().Format(time.RFC3339Nano)
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	w.Header().Set("X-Conduit-Cooldown-Until", deadline)
	cause := ""
	switch {
	case strings.Contains(reason, "HTTP 429"):
		cause = " after a rate limit (HTTP 429)"
	case strings.Contains(reason, "HTTP 503"):
		cause = " because its provider was unavailable (HTTP 503)"
	}
	writeLocalDetail(w, route, http.StatusTooManyRequests, map[string]any{
		"message":          fmt.Sprintf("%s is cooling down%s. Try again in %ds.", model, cause, retryAfterSec),
		"type":             "rate_limit_cooldown",
		"retry_after_secs": retryAfterSec,
		"cooldown_until":   deadline,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
