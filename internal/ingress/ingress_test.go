package ingress

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func generateSelfSignedCert(t *testing.T, notBefore, notAfter time.Time) (certPEM, keyPEM []byte) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
	return certPEM, keyPEM
}

func TestCertReloaderJSONAndReload(t *testing.T) {
	now := time.Now()
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "dashboard-tls.json")

	c1, k1 := generateSelfSignedCert(t, now.Add(-time.Hour), now.Add(24*time.Hour))
	b1, _ := json.Marshal(map[string]string{"certPem": string(c1), "keyPem": string(k1)})
	if err := os.WriteFile(jsonPath, b1, 0o600); err != nil {
		t.Fatal(err)
	}

	curTime := now
	reloader, err := NewCertReloader("", "", jsonPath, func() time.Time { return curTime })
	if err != nil {
		t.Fatalf("NewCertReloader: %v", err)
	}
	cert, err := reloader.GetCertificate(nil)
	if err != nil || cert == nil {
		t.Fatalf("GetCertificate: %v", err)
	}

	// Replace with an extended cert and advance clock past 30s refresh check
	c2, k2 := generateSelfSignedCert(t, now.Add(-time.Hour), now.Add(48*time.Hour))
	b2, _ := json.Marshal(map[string]string{"certPem": string(c2), "keyPem": string(k2)})
	if err := os.WriteFile(jsonPath, b2, 0o600); err != nil {
		t.Fatal(err)
	}
	futureMod := now.Add(time.Minute)
	_ = os.Chtimes(jsonPath, futureMod, futureMod)
	curTime = now.Add(time.Minute)

	cert2, err := reloader.GetCertificate(nil)
	if err != nil || cert2 == nil || !cert2.Leaf.NotAfter.After(cert.Leaf.NotAfter) {
		t.Fatalf("expected reloaded certificate with later NotAfter, err=%v", err)
	}

	// Advance past expiry -> fail closed
	curTime = now.Add(72 * time.Hour)
	if _, err := reloader.GetCertificate(nil); err == nil {
		t.Fatal("expected error for expired certificate")
	}
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
	pay, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCloudflareAccessVerifyAndStripHeaders(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
	jwks := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cdn-cgi/access/certs" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kid": "k1",
					"kty": "RSA",
					"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		})
	}))
	defer jwks.Close()

	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	ca, err := NewCloudflareAccess(CloudflareAccessConfig{
		TeamOrigin:      jwks.URL,
		Audience:        "aud-conduit-123",
		AllowedSubjects: []string{"user-owner-sub"},
		HTTPClient:      jwks.Client(),
		NowFn:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := ca.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"Cf-Access-Jwt-Assertion", "Cf-Access-Client-Id", "Cf-Access-Client-Secret", "Cookie"} {
			if r.Header.Get(name) != "" {
				t.Errorf("control handler received %s", name)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))

	// 1. Missing assertion -> 401
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 401 {
		t.Fatalf("missing assertion = %d, want 401", rec.Code)
	}

	// 2. Valid assertion -> 200 and headers stripped
	validTok := signTestJWT(t, priv, "k1", map[string]any{
		"iss": jwks.URL,
		"aud": []string{"aud-conduit-123"},
		"sub": "user-owner-sub",
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	})
	req := httptest.NewRequest(http.MethodGet, "/api/dashboard", nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", validTok)
	req.Header.Set("Cookie", "CF_Authorization="+validTok)
	req.Header.Set("Cf-Access-Client-Id", "fixture-id")
	req.Header.Set("Cf-Access-Client-Secret", "fixture-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("valid assertion = %d %s", rec.Code, rec.Body.String())
	}
	oversized := signTestJWT(t, priv, "k1", map[string]any{
		"iss": jwks.URL, "aud": "aud-conduit-123", "sub": "user-owner-sub",
		"exp": now.Add(time.Hour).Unix(), "extra": strings.Repeat("a", 64<<10),
	})
	for _, tc := range []struct {
		name    string
		headers []string
		cookie  string
		want    int
	}{
		{"cookie fallback", nil, "CF_Authorization=" + validTok, 200},
		{"duplicate assertions", []string{validTok, "other"}, "", 401},
		{"duplicate cookies", nil, "CF_Authorization=" + validTok + "; CF_Authorization=other", 401},
		{"oversized assertion", []string{oversized}, "", 401},
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/dashboard", nil)
		for _, h := range tc.headers {
			r.Header.Add("Cf-Access-Jwt-Assertion", h)
		}
		if tc.cookie != "" {
			r.Header.Set("Cookie", tc.cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, w.Code, tc.want)
		}
	}

	// 3. Wrong subject -> 401
	wrongSub := signTestJWT(t, priv, "k1", map[string]any{
		"iss": jwks.URL,
		"aud": []string{"aud-conduit-123"},
		"sub": "other-user",
		"exp": now.Add(time.Hour).Unix(),
	})
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", wrongSub)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("wrong subject = %d, want 401", rec.Code)
	}

	// 4. Expired token -> 401
	expired := signTestJWT(t, priv, "k1", map[string]any{
		"iss": jwks.URL,
		"aud": []string{"aud-conduit-123"},
		"sub": "user-owner-sub",
		"exp": now.Add(-time.Second).Unix(),
	})
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Cf-Access-Jwt-Assertion", expired)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("expired token = %d, want 401", rec.Code)
	}
}

func TestCloudflareKeysStayAtConfiguredEndpoint(t *testing.T) {
	if _, err := NewCloudflareAccess(CloudflareAccessConfig{TeamOrigin: "https://team.test/path", Audience: "fixture"}); err == nil {
		t.Error("accepted a path instead of an origin")
	}
	var redirected atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cdn-cgi/access/certs" {
			http.Redirect(w, r, "/other", http.StatusFound)
			return
		}
		redirected.Store(true)
	}))
	defer srv.Close()
	client := srv.Client()
	ca, err := NewCloudflareAccess(CloudflareAccessConfig{TeamOrigin: srv.URL + "/", Audience: "fixture", HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.fetchJWKS(t.Context()); err == nil || redirected.Load() || client.CheckRedirect != nil {
		t.Fatal("redirect followed or shared HTTP client changed")
	}
}

func TestCertificateValidityAndFailedReloadInterval(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	path := filepath.Join(t.TempDir(), "pair.json")
	writePair := func(start time.Time, modified time.Time) {
		c, k := generateSelfSignedCert(t, start, start.Add(time.Hour))
		raw, _ := json.Marshal(map[string]string{"certPem": string(c), "keyPem": string(k)})
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	writePair(now, now)
	cur := now
	clock := func() time.Time { return cur }
	r, err := NewCertReloader("", "", path, clock)
	if err != nil {
		t.Fatal(err)
	}
	cur = now.Add(-time.Second)
	if _, err := r.GetCertificate(nil); err == nil {
		t.Error("served certificate before validity began")
	}
	cur = now.Add(time.Minute)
	writePair(now.Add(2*time.Minute), cur)
	if _, err := NewCertReloader("", "", path, clock); err == nil {
		t.Error("started with a future certificate")
	}
	if cert, err := r.GetCertificate(nil); err != nil || !cert.Leaf.NotBefore.Equal(now) {
		t.Error("future certificate displaced current certificate")
	}
	if !r.lastChecked.Equal(cur) {
		t.Error("failed check did not advance refresh interval")
	}
	cur = now.Add(2 * time.Minute)
	if cert, err := r.GetCertificate(nil); err != nil || !cert.Leaf.NotBefore.Equal(cur) {
		t.Error("did not pick up certificate after activation")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	cur = cur.Add(time.Minute)
	if _, err := r.GetCertificate(nil); err != nil || !r.lastChecked.Equal(cur) {
		t.Error("failed read did not retain certificate and bound the next refresh")
	}
}
