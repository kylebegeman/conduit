package proxy

import (
	"net/http"
	"strings"
)

const (
	corsAllowMethods = "GET, POST, OPTIONS"
	corsAllowHeaders = "Authorization, Content-Type, X-Conduit-Session, X-Conduit-Device, X-Switchboard-Device, X-Loom-Thread-Id, X-API-Key, x-goog-api-key, anthropic-version, anthropic-beta, anthropic-dangerous-direct-browser-access, OpenAI-Beta"
	corsExposeHeader = "Retry-After, X-Conduit-Cooldown-Until, X-Conduit-Session"
)

// CORSConfig manages explicit browser origin allowlisting and Chrome Private
// Network Access (PNA) preflight headers for loopback browser-direct access.
type CORSConfig struct {
	allowed  map[string]struct{}
	allowAll bool
	allowPNA bool
}

func NewCORSConfig(origins []string) CORSConfig {
	return NewCORSConfigWithOptions(origins, nil)
}

func NewCORSConfigWithOptions(origins []string, allowPrivateNetwork *bool) CORSConfig {
	m := make(map[string]struct{}, len(origins))
	allowAll := false
	for _, raw := range origins {
		trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
		if trimmed == "*" {
			allowAll = true
			continue
		}
		if trimmed != "" {
			m[trimmed] = struct{}{}
		}
	}
	allowPNA := true
	if allowPrivateNetwork != nil {
		allowPNA = *allowPrivateNetwork
	}
	return CORSConfig{allowed: m, allowAll: allowAll, allowPNA: allowPNA}
}

func (c CORSConfig) IsAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	if c.allowAll {
		return true
	}
	_, ok := c.allowed[strings.TrimRight(strings.TrimSpace(origin), "/")]
	return ok
}

// Wrap applies strict CORS and Private Network Access headers. Unlisted origins
// receive 403 before their requests reach a route.
func (c CORSConfig) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		h := w.Header()
		h["Vary"] = append(h["Vary"], "Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers", "Access-Control-Request-Private-Network")

		if len(r.Header.Values("Origin")) > 1 || !c.IsAllowed(origin) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Expose-Headers", corsExposeHeader)
			if c.allowPNA && strings.EqualFold(r.Header.Get("Access-Control-Request-Private-Network"), "true") {
				w.Header().Set("Access-Control-Allow-Private-Network", "true")
			}
		}

		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
