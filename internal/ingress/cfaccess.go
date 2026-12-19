package ingress

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

const (
	clockSkewTolerance = 30 * time.Second
	jwksCacheTTL       = 10 * time.Minute
	jwksMinRefreshWait = 30 * time.Second
	maxJWKSBytes       = 256 << 10
	maxAssertionBytes  = 64 << 10
)

// CloudflareAccessConfig configures fail-closed RS256 Cloudflare Access JWT
// verification on the dashboard control listener.
type CloudflareAccessConfig struct {
	TeamOrigin      string   // e.g. https://myteam.cloudflareaccess.com
	Audience        string   // Application Audience (AUD) tag
	AllowedSubjects []string // Optional explicit subject allowlist
	HTTPClient      *http.Client
	NowFn           func() time.Time
}

// CloudflareAccess verifies Cf-Access-Jwt-Assertion JWTs using pure Go stdlib
// crypto/rsa + JWKS caching, stripping Access headers/cookies before calling next.
type CloudflareAccess struct {
	teamOrigin      string
	certsURL        string
	audience        string
	allowedSubjects map[string]struct{}
	client          *http.Client
	nowFn           func() time.Time

	mu          sync.Mutex
	fetchMu     sync.Mutex
	keys        map[string]*rsa.PublicKey
	fetchedAt   time.Time
	lastAttempt time.Time
}

func NewCloudflareAccess(cfg CloudflareAccessConfig) (*CloudflareAccess, error) {
	origin := strings.TrimSuffix(strings.TrimSpace(cfg.TeamOrigin), "/")
	aud := strings.TrimSpace(cfg.Audience)
	if team, ok := config.ParseHTTPOrigin(cfg.TeamOrigin); !ok || team.Scheme != "https" {
		return nil, errors.New("cloudflare_access.team_origin must be an https:// origin")
	}
	if aud == "" {
		return nil, errors.New("cloudflare_access.audience is required")
	}
	var allowed map[string]struct{}
	if len(cfg.AllowedSubjects) > 0 {
		allowed = make(map[string]struct{}, len(cfg.AllowedSubjects))
		for _, s := range cfg.AllowedSubjects {
			if t := strings.TrimSpace(s); t != "" {
				allowed[t] = struct{}{}
			}
		}
		if len(allowed) == 0 {
			return nil, errors.New("cloudflare_access.allowed_subjects cannot contain only empty entries")
		}
	}
	client := http.Client{Timeout: 5 * time.Second}
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	nowFn := cfg.NowFn
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CloudflareAccess{
		teamOrigin:      origin,
		certsURL:        origin + "/cdn-cgi/access/certs",
		audience:        aud,
		allowedSubjects: allowed,
		client:          &client,
		nowFn:           nowFn,
		keys:            make(map[string]*rsa.PublicKey),
	}, nil
}

// Wrap enforces valid Cloudflare Access JWT assertions before dispatching to next.
func (ca *CloudflareAccess) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Access can send both an assertion and a browser cookie. Prefer
		// the assertion, but never choose among repeated credentials.
		var token string
		switch assertions := r.Header.Values("Cf-Access-Jwt-Assertion"); len(assertions) {
		case 0:
			if cookies := r.CookiesNamed("CF_Authorization"); len(cookies) == 1 {
				token = strings.TrimSpace(cookies[0].Value)
			}
		case 1:
			token = strings.TrimSpace(assertions[0])
		}
		if token == "" {
			writeUnauthorized(w, "missing Cloudflare Access assertion")
			return
		}
		if _, err := ca.Verify(r.Context(), token); err != nil {
			writeUnauthorized(w, "invalid Cloudflare Access assertion")
			return
		}
		// Never forward Access tokens or browser cookies to the control backend.
		clean := r.Clone(r.Context())
		clean.Header.Del("Cf-Access-Jwt-Assertion")
		clean.Header.Del("Cf-Access-Client-Id")
		clean.Header.Del("Cf-Access-Client-Secret")
		clean.Header.Del("Cookie")
		next.ServeHTTP(w, clean)
	})
}

// Verify validates the RS256 signature, issuer, audience, expiry, nbf/iat skew,
// and human subject of a Cloudflare Access JWT, returning the verified subject.
func (ca *CloudflareAccess) Verify(ctx context.Context, rawToken string) (string, error) {
	// Bound parsing and decoding before fetching keys or verifying a signature.
	if len(rawToken) > maxAssertionBytes || strings.Count(rawToken, ".") != 2 {
		return "", errors.New("malformed JWT structure")
	}
	parts := strings.Split(rawToken, ".")
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", errors.New("invalid JWT header encoding")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return "", errors.New("unsupported JWT algorithm or missing kid")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("invalid JWT payload encoding")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", errors.New("invalid JWT signature encoding")
	}

	pubKey, err := ca.publicKey(ctx, hdr.Kid)
	if err != nil {
		return "", err
	}

	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return "", errors.New("JWT signature verification failed")
	}

	var claims struct {
		Iss        string `json:"iss"`
		Sub        string `json:"sub"`
		Type       string `json:"type"`
		CommonName string `json:"common_name"`
		Aud        any    `json:"aud"`
		Exp        int64  `json:"exp"`
		Nbf        int64  `json:"nbf"`
		Iat        int64  `json:"iat"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return "", errors.New("invalid JWT claims JSON")
	}

	if strings.TrimRight(claims.Iss, "/") != ca.teamOrigin {
		return "", errors.New("JWT issuer mismatch")
	}
	if !audienceMatches(claims.Aud, ca.audience) {
		return "", errors.New("JWT audience mismatch")
	}
	// Reject service tokens (which have common_name or empty human sub).
	if strings.TrimSpace(claims.Sub) == "" || claims.CommonName != "" {
		return "", errors.New("JWT missing human subject")
	}
	if ca.allowedSubjects != nil {
		if _, ok := ca.allowedSubjects[claims.Sub]; !ok {
			return "", errors.New("JWT subject not permitted")
		}
	}

	now := ca.nowFn()
	if claims.Exp <= 0 || now.Unix() >= claims.Exp {
		return "", errors.New("JWT expired")
	}
	skew := int64(clockSkewTolerance.Seconds())
	if claims.Nbf > 0 && now.Unix()+skew < claims.Nbf {
		return "", errors.New("JWT not yet valid")
	}
	if claims.Iat > 0 && now.Unix()+skew < claims.Iat {
		return "", errors.New("JWT issued in the future")
	}

	return claims.Sub, nil
}

func audienceMatches(aud any, want string) bool {
	switch v := aud.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func (ca *CloudflareAccess) publicKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	ca.mu.Lock()
	k := ca.keys[kid]
	fresh := ca.nowFn().Sub(ca.fetchedAt) < jwksCacheTTL
	ca.mu.Unlock()
	if k != nil && fresh {
		return k, nil
	}

	ca.fetchMu.Lock()
	defer ca.fetchMu.Unlock()

	// A preceding waiter may have refreshed or failed. Apply both limits
	// here, including when there are no cached keys yet.
	now := ca.nowFn()
	ca.mu.Lock()
	if k := ca.keys[kid]; k != nil && now.Sub(ca.fetchedAt) < jwksCacheTTL {
		ca.mu.Unlock()
		return k, nil
	}
	lastSuccess := ca.fetchedAt
	ca.mu.Unlock()
	if (!lastSuccess.IsZero() && now.Sub(lastSuccess) < jwksMinRefreshWait) ||
		(!ca.lastAttempt.IsZero() && now.Sub(ca.lastAttempt) < 5*time.Second) {
		return nil, errors.New("signing key not found in cache")
	}

	keys, err := ca.fetchJWKS(ctx)
	ca.lastAttempt = ca.nowFn()
	if err != nil {
		return nil, err
	}
	ca.mu.Lock()
	ca.keys = keys
	ca.fetchedAt = ca.lastAttempt
	ca.mu.Unlock()
	if keys[kid] == nil {
		return nil, errors.New("signing key not found in JWKS")
	}
	return keys[kid], nil
}

func (ca *CloudflareAccess) fetchJWKS(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ca.certsURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := ca.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch Access JWKS: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Access JWKS returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSBytes+1))
	if err != nil || len(raw) > maxJWKSBytes {
		return nil, errors.New("Access JWKS response unreadable or too large")
	}
	var payload struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("malformed Access JWKS JSON")
	}
	out := make(map[string]*rsa.PublicKey, len(payload.Keys))
	for _, jwk := range payload.Keys {
		if jwk.Kty != "RSA" || jwk.Kid == "" || jwk.N == "" || jwk.E == "" {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 4 {
			continue
		}
		var e int
		for _, b := range eBytes {
			e = (e << 8) | int(b)
		}
		if e < 3 || e%2 == 0 {
			continue
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < 1024 {
			continue
		}
		out[jwk.Kid] = &rsa.PublicKey{
			N: n,
			E: e,
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Access JWKS contained no usable RSA keys")
	}
	return out, nil
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
