package config

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// HTTPOrigin is a comparable scheme, host and effective port.
type HTTPOrigin struct {
	Scheme, Hostname string
	Port             uint16
}

// ParseHTTPOrigin permits a trailing slash in configuration, but no user
// information, path, query or fragment. Never include the input in errors.
func ParseHTTPOrigin(raw string) (HTTPOrigin, bool) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || strings.HasSuffix(u.Host, ":") {
		return HTTPOrigin{}, false
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		if !strings.HasPrefix(u.Host, "[") || net.ParseIP(host) == nil || !strings.Contains(host, ":") {
			return HTTPOrigin{}, false
		}
	} else if strings.ContainsAny(host, "[],%*") {
		return HTTPOrigin{}, false
	}
	port := uint16(80)
	if u.Scheme == "https" {
		port = 443
	}
	if u.Port() != "" {
		n, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || n == 0 {
			return HTTPOrigin{}, false
		}
		port = uint16(n)
	}
	return HTTPOrigin{u.Scheme, host, port}, true
}
