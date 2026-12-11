package ingress

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// CertReloader provides dynamic TLS certificate reloading for net/http servers
// via tls.Config.GetCertificate without restarting active connections.
// It supports either separate PEM files (certFile + keyFile) or a combined JSON
// bundle (tlsJSONFile with {"certPem":"...","keyPem":"..."}).
type CertReloader struct {
	certFile    string
	keyFile     string
	tlsJSONFile string
	nowFn       func() time.Time

	reloadMu    sync.Mutex
	mu          sync.RWMutex
	cert        *tls.Certificate
	notAfter    time.Time
	lastMod     time.Time
	lastChecked time.Time
}

// NewCertReloader loads the initial certificate pair and validates its expiry.
func NewCertReloader(certFile, keyFile, tlsJSONFile string, nowFn func() time.Time) (*CertReloader, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	r := &CertReloader{
		certFile:    certFile,
		keyFile:     keyFile,
		tlsJSONFile: tlsJSONFile,
		nowFn:       nowFn,
	}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// TLSConfig returns a hardened tls.Config (TLS 1.2+) backed by GetCertificate.
func (r *CertReloader) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: r.GetCertificate,
	}
}

// GetCertificate satisfies tls.Config.GetCertificate, checking file mtimes at
// most once every 30 seconds and refusing expired certificates fail-closed.
func (r *CertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	now := r.nowFn()
	r.mu.RLock()
	needCheck := now.Sub(r.lastChecked) >= 30*time.Second
	cert := r.cert
	notAfter := r.notAfter
	r.mu.RUnlock()

	if needCheck {
		// Retain last valid cert if a transient file read fails; only reject if expired.
		_ = r.Reload()
		r.mu.RLock()
		cert = r.cert
		notAfter = r.notAfter
		r.mu.RUnlock()
	}

	if cert == nil {
		return nil, errors.New("no TLS certificate loaded")
	}
	if !notAfter.IsZero() && now.After(notAfter) {
		return nil, errors.New("TLS certificate has expired")
	}
	return cert, nil
}

// Reload inspects the underlying certificate file(s) and atomically swaps the
// active tls.Certificate if modified or not yet loaded.
func (r *CertReloader) Reload() error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()

	now := r.nowFn()
	mod, err := r.currentModTime()
	if err != nil {
		return err
	}

	r.mu.Lock()
	if r.cert != nil && mod.Equal(r.lastMod) {
		r.lastChecked = now
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	cert, notAfter, err := r.loadPair(now)
	if err != nil {
		return err
	}

	r.mu.Lock()
	r.cert = cert
	r.notAfter = notAfter
	r.lastMod = mod
	r.lastChecked = now
	r.mu.Unlock()
	return nil
}

func (r *CertReloader) currentModTime() (time.Time, error) {
	if r.tlsJSONFile != "" {
		info, err := os.Stat(r.tlsJSONFile)
		if err != nil {
			return time.Time{}, fmt.Errorf("stat TLS JSON file: %w", err)
		}
		return info.ModTime(), nil
	}
	ci, err := os.Stat(r.certFile)
	if err != nil {
		return time.Time{}, fmt.Errorf("stat TLS cert file: %w", err)
	}
	ki, err := os.Stat(r.keyFile)
	if err != nil {
		return time.Time{}, fmt.Errorf("stat TLS key file: %w", err)
	}
	if ki.ModTime().After(ci.ModTime()) {
		return ki.ModTime(), nil
	}
	return ci.ModTime(), nil
}

func (r *CertReloader) loadPair(now time.Time) (*tls.Certificate, time.Time, error) {
	var certPEM, keyPEM []byte
	var err error

	if r.tlsJSONFile != "" {
		raw, err := os.ReadFile(r.tlsJSONFile)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("read TLS JSON file: %w", err)
		}
		var bundle struct {
			CertPEM string `json:"certPem"`
			KeyPEM  string `json:"keyPem"`
			Cert    string `json:"cert"`
			Key     string `json:"key"`
		}
		if err := json.Unmarshal(raw, &bundle); err != nil {
			return nil, time.Time{}, fmt.Errorf("parse TLS JSON file: %w", err)
		}
		if bundle.CertPEM != "" {
			certPEM = []byte(bundle.CertPEM)
			keyPEM = []byte(bundle.KeyPEM)
		} else {
			certPEM = []byte(bundle.Cert)
			keyPEM = []byte(bundle.Key)
		}
	} else {
		certPEM, err = os.ReadFile(r.certFile)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("read TLS cert file: %w", err)
		}
		keyPEM, err = os.ReadFile(r.keyFile)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("read TLS key file: %w", err)
		}
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("parse TLS key pair: %w", err)
	}
	var notAfter time.Time
	if len(pair.Certificate) > 0 {
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("parse leaf certificate: %w", err)
		}
		pair.Leaf = leaf
		notAfter = leaf.NotAfter
		if now.After(leaf.NotAfter) {
			return nil, notAfter, errors.New("TLS certificate is already expired")
		}
	}
	return &pair, notAfter, nil
}
