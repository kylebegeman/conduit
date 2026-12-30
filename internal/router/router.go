package router

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/secrets"
)

// Upstream is a validated, ready-to-dispatch backend target.
type Upstream struct {
	Embedded      bool
	Pooled        bool
	Name          string
	Kind          string
	RawURL        string
	ParsedURL     *url.URL
	APIKey        string
	ManagementKey string
	StaticModels  []string
	Client        *http.Client
	Managed       bool
}

// Router resolves model IDs to configured upstreams and manages per-upstream
// HTTP clients with strict origin-pinned redirects and streaming-safe timeouts.
type Router struct {
	upstreams   map[string]*Upstream
	orderedName []string
	table       atomic.Pointer[routeTable]
}

// New builds a Router from a FileConfig, resolving upstream secrets.
// If customClient is non-nil (for example in unit tests), its Transport and
// CheckRedirect hook are preserved while enforcing Conduit's same-origin guard.
func New(ctx context.Context, fc *config.FileConfig, customClient *http.Client) (*Router, error) {
	if fc == nil {
		return nil, errors.New("config is required")
	}
	r := &Router{
		upstreams: make(map[string]*Upstream, len(fc.Upstreams)),
	}
	names := make([]string, 0, len(fc.Upstreams))
	for name := range fc.Upstreams {
		names = append(names, name)
	}
	sort.Strings(names)
	r.orderedName = names

	for _, name := range names {
		uc := fc.Upstreams[name]
		if uc.Embedded {
			// This origin is only a routing label. Never resolve it over DNS,
			// even if the embedded service has not been attached yet.
			uc.URL = "http://engine.invalid/v1"
		}
		parsed, err := config.ParseUpstreamURL(uc.URL)
		if err != nil {
			return nil, fmt.Errorf("upstream %q: %w", name, err)
		}
		apiKey, err := secrets.Resolve(ctx, uc.APIKey)
		if err != nil {
			return nil, fmt.Errorf("resolve api_key for upstream %q: %w", name, err)
		}
		mgmtKey, err := secrets.Resolve(ctx, uc.ManagementKey)
		if err != nil {
			return nil, fmt.Errorf("resolve management_key for upstream %q: %w", name, err)
		}

		client := buildUpstreamClient(parsed, fc.Timeouts, customClient)
		if uc.Embedded {
			client.Transport = unavailableEngine{}
		}
		r.upstreams[name] = &Upstream{
			Embedded:      uc.Embedded,
			Pooled:        uc.Embedded || (uc.PoolController != nil && uc.PoolController.Enabled),
			Name:          name,
			Kind:          uc.Kind,
			RawURL:        strings.TrimRight(parsed.String(), "/"),
			ParsedURL:     parsed,
			APIKey:        apiKey,
			ManagementKey: mgmtKey,
			StaticModels:  append([]string(nil), uc.StaticModels...),
			Client:        client,
			Managed:       uc.Managed,
		}
	}

	r.ReplaceRoutes(fc.Routes)
	return r, nil
}

type unavailableEngine struct{}

func (unavailableEngine) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("embedded engine is not running")
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func buildUpstreamClient(upstream *url.URL, timeouts config.TimeoutsConfig, custom *http.Client) *http.Client {
	var base http.Client
	if custom != nil {
		base = *custom
	} else {
		respHeaderTimeout := timeouts.ResponseHeader.Duration
		if respHeaderTimeout <= 0 {
			respHeaderTimeout = config.DefaultResponseHeader
		}
		tr := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			// Crucial: NO http.Client.Timeout so long SSE turns are never killed
			// mid-stream. ResponseHeaderTimeout guards stalled upstream headers,
			// after the short limits above have dealt with a dead upstream;
			// stream reads are bounded separately by StreamIdle.
			ResponseHeaderTimeout: respHeaderTimeout,
		}
		base = http.Client{Transport: tr}
	}

	prevCheck := base.CheckRedirect
	base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// A generation may already have run. Never resend an inference
		// POST or turn it into an unrelated GET, even on the same origin.
		if len(via) > 0 && via[0].Method == http.MethodPost {
			return errors.New("upstream inference redirect refused")
		}
		redirectUser := req.URL.User
		changedUser := redirectUser != nil && (upstream.User == nil || *redirectUser != *upstream.User)
		if req.URL.Scheme != upstream.Scheme || !strings.EqualFold(req.URL.Hostname(), upstream.Hostname()) ||
			effectivePort(req.URL) != effectivePort(upstream) || changedUser {
			return errors.New("upstream redirect changed origin or credentials")
		}
		if len(via) >= 10 {
			return errors.New("too many upstream redirects")
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		return nil
	}
	return &base
}

type routeTable struct {
	rules    []config.RouteRule
	fallback *Upstream
}

// ReplaceRoutes publishes validated rules for the existing immutable upstream set.
func (r *Router) ReplaceRoutes(rules []config.RouteRule) {
	t := &routeTable{rules: append([]config.RouteRule(nil), rules...), fallback: r.upstreams["default"]}
	for i, rule := range rules {
		t.rules[i].Match = append([]string(nil), rule.Match...)
	}
	if t.fallback == nil {
		if len(rules) > 0 {
			t.fallback = r.upstreams[rules[len(rules)-1].Upstream]
		} else if len(r.orderedName) > 0 {
			t.fallback = r.upstreams[r.orderedName[0]]
		}
	}
	r.table.Store(t)
}

// Default returns the primary/default upstream.
func (r *Router) Default() *Upstream {
	return r.table.Load().fallback
}

// All returns all configured upstreams in deterministic name order.
func (r *Router) All() []*Upstream {
	out := make([]*Upstream, 0, len(r.orderedName))
	for _, name := range r.orderedName {
		out = append(out, r.upstreams[name])
	}
	return out
}

// Get returns a named upstream if configured.
func (r *Router) Get(name string) (*Upstream, bool) {
	u, ok := r.upstreams[name]
	return u, ok
}

// Resolve selects the upstream matching the given model ID according to ordered
// routing rules.
func (r *Router) Resolve(model string) (*Upstream, error) {
	trimmed := strings.TrimSpace(model)
	table := r.table.Load()
	for _, rule := range table.rules {
		for _, pattern := range rule.Match {
			if MatchGlob(pattern, trimmed) {
				if up, ok := r.upstreams[rule.Upstream]; ok {
					return up, nil
				}
			}
		}
	}
	if up := table.fallback; up != nil {
		return up, nil
	}
	return nil, fmt.Errorf("no upstream matches model %q", model)
}

// MatchGlob performs simple glob matching supporting '*' and '?' wildcards.
func MatchGlob(pattern, value string) bool {
	p := strings.TrimSpace(pattern)
	if p == "*" {
		return true
	}
	if p == "" {
		return value == ""
	}
	// Fast path for prefix* patterns (most model rules are "claude-*", "gpt-*").
	if strings.HasSuffix(p, "*") && !strings.ContainsAny(p[:len(p)-1], "*?[") {
		return strings.HasPrefix(value, p[:len(p)-1])
	}
	ok, err := path.Match(p, value)
	if err != nil {
		return p == value
	}
	return ok
}

// V1URL builds an upstream URL for an OpenAI/Anthropic /v1/* endpoint suffix
// (for example "/responses", "/chat/completions", "/messages", "/models").
func (u *Upstream) V1URL(v1Suffix string) string {
	suffix := v1Suffix
	if !strings.HasPrefix(suffix, "/") {
		suffix = "/" + suffix
	}
	base := strings.TrimRight(u.RawURL, "/")
	// If this is a root CLIProxyAPI URL without /v1, append /v1 automatically.
	if u.Kind == "cliproxyapi" && !strings.HasSuffix(base, "/v1") && (u.ParsedURL.Path == "" || u.ParsedURL.Path == "/") {
		return base + "/v1" + suffix
	}
	return base + suffix
}

// RootURL builds an upstream URL anchored at the upstream origin (stripping a
// trailing /v1 path segment), used for /v1beta/*, /healthz, and /v8/management/*.
func (u *Upstream) RootURL(rawPath string) string {
	p := rawPath
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	base := u.ParsedURL.Scheme + "://" + u.ParsedURL.Host
	if u.ParsedURL.User != nil {
		base = u.ParsedURL.Scheme + "://" + u.ParsedURL.User.String() + "@" + u.ParsedURL.Host
	}
	trimmedPath := strings.TrimRight(u.ParsedURL.EscapedPath(), "/")
	trimmedPath = strings.TrimSuffix(trimmedPath, "/v1")
	return base + trimmedPath + p
}

// WebSocketURL converts a V1URL into ws:// or wss:// for upstream WebSocket dialing.
func (u *Upstream) WebSocketURL(v1Suffix string) string {
	httpURL := u.V1URL(v1Suffix)
	if strings.HasPrefix(httpURL, "https://") {
		return "wss://" + strings.TrimPrefix(httpURL, "https://")
	}
	return "ws://" + strings.TrimPrefix(httpURL, "http://")
}

// OriginLabel returns scheme://host without credentials or path for safe health display.
func (u *Upstream) OriginLabel() string {
	if u != nil && u.Embedded {
		return "embedded"
	}
	if u == nil || u.ParsedURL == nil {
		return ""
	}
	return u.ParsedURL.Scheme + "://" + u.ParsedURL.Host
}
