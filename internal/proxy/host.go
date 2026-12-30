package proxy

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/kylebegeman/conduit/internal/config"
)

// hostNames are the DNS names a listener is known by.
type hostNames struct {
	names map[string]struct{}
	any   bool
}

// The listener's own address and the pages it already trusts name its hosts.
func newHostNames(addr string, origins []string) hostNames {
	h := hostNames{names: make(map[string]struct{})}
	h.names[hostName(addr)] = struct{}{}
	for _, raw := range origins {
		if strings.TrimSpace(raw) == "*" {
			h.any = true
		} else if origin, ok := config.ParseHTTPOrigin(raw); ok {
			h.names[strings.TrimSuffix(origin.Hostname, ".")] = struct{}{}
		}
	}
	return h
}

func hostName(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
}

// foreign reports a Host header with a name that belongs to someone else. An
// IP address is nobody's name, and no public site can have a name that ends
// in .localhost or .internal.
func (h hostNames) foreign(host string) bool {
	name := hostName(host)
	if h.any || name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost") || strings.HasSuffix(name, ".internal") {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	_, known := h.names[name]
	return !known
}

func (s *Server) requiresKey() bool {
	return s.requireAuthFlag || s.restricted || s.policies != nil && s.policies.RequiresCredential()
}

// A web page can point its own name at 127.0.0.1 (DNS rebinding). The browser
// then takes this gateway for part of that page, and sends no Origin when it
// reads. Without a key, only the Host header tells such a page from a tool.
func (s *Server) guardHost(next http.Handler) http.Handler {
	if !s.loopback {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.hosts.foreign(r.Host) && !s.requiresKey() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
				"type": "host_not_allowed",
				"message": "This gateway needs no key, so it refuses host names it does not know. To allow this one, add its address, such as https://conduit.example.org, to " +
					s.setting("listeners.local.cors.allowed_origins", "CONDUIT_ALLOWED_ORIGINS") + " and restart Conduit.",
			}})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// setting names an option where this Conduit reads it: the config file, or the
// environment when it runs without one.
func (s *Server) setting(file, env string) string {
	if s.fc.ConfigPath != "" {
		return file + " in config.yaml"
	}
	return env
}
