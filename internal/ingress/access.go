package ingress

import (
	"context"
	"errors"
	"net/http"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/secrets"
)

// ProtectControl applies the same access checks to the SPA, assets, API and
// any future endpoints. Basic authentication is allowed over TLS or loopback.
func ProtectControl(ctx context.Context, cfg config.ControlListenerConfig, next http.Handler) (http.Handler, error) {
	if cfg.ReadOnly {
		inner := next
		next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "This control listener is read-only.", http.StatusForbidden)
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	if cf := cfg.CloudflareAccess; cf != nil {
		access, err := NewCloudflareAccess(CloudflareAccessConfig{TeamOrigin: cf.TeamOrigin, Audience: cf.Audience, AllowedSubjects: cf.AllowedSubjects})
		if err != nil {
			return nil, err
		}
		next = access.Wrap(next)
	}
	if cfg.BasicAuthKey == "" {
		return next, nil
	}
	password, err := secrets.Resolve(ctx, cfg.BasicAuthKey)
	if err != nil || len(password) < 16 {
		return nil, errors.New("basic_auth_key must resolve to a password of at least 16 bytes")
	}
	digest := secrets.HashKey(password)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		user, provided, ok := r.BasicAuth()
		if !ok || len(r.Header.Values("Authorization")) != 1 || user != "conduit" || !secrets.EqualDigest(secrets.HashKey(provided), digest) {
			w.Header().Set("WWW-Authenticate", `Basic realm="Conduit", charset="UTF-8"`)
			http.Error(w, "Authentication required.", http.StatusUnauthorized)
			return
		}
		r.Header.Del("Authorization")
		next.ServeHTTP(w, r)
	}), nil
}
