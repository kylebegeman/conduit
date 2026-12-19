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
	lastMod     time.Time
	lastChecked time.Time
}

// NewCertReloader loads the initial certificate pair and validates its validity period.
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

// GetCertificate checks the files at most once every 30 seconds. A failed
// rotation keeps the last pair only while its leaf is valid.
func (r *CertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	now := r.nowFn()
	r.mu.RLock()
	due := now.Sub(r.lastChecked) >= 30*time.Second
	r.mu.RUnlock()
	if due {
		_ = r.reload(false)
	}
	r.mu.RLock()
	cert := r.cert
	r.mu.RUnlock()
	if err := checkValidity(cert, r.nowFn()); err != nil {
		return nil, err
	}
	return cert, nil
}

func checkValidity(cert *tls.Certificate, now time.Time) error {
	if cert == nil || cert.Leaf == nil {
		return errors.New("no TLS certificate loaded")
	}
	if now.Before(cert.Leaf.NotBefore) {
		return errors.New("TLS certificate is not yet valid")
	}
	if now.After(cert.Leaf.NotAfter) {
		return errors.New("TLS certificate has expired")
	}
	return nil
}

// Reload checks for changed files immediately, independent of the polling interval.
func (r *CertReloader) Reload() error {
	return r.reload(true)
}

func (r *CertReloader) reload(force bool) error {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	now := r.nowFn()
	r.mu.Lock()
	// Another handshake may have completed the check while we waited.
	if !force && now.Sub(r.lastChecked) < 30*time.Second {
		r.mu.Unlock()
		return nil
	}
	r.lastChecked = now
	r.mu.Unlock()

	mod, err := r.currentModTime()
	if err != nil {
		return err
	}
	if r.cert != nil && mod.Equal(r.lastMod) {
		return checkValidity(r.cert, now)
	}
	cert, err := r.loadPair()
	if err != nil {
		return err
	}
	if err := checkValidity(cert, now); err != nil {
		return err
	}
	r.mu.Lock()
	r.cert = cert
	r.lastMod = mod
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

func (r *CertReloader) loadPair() (*tls.Certificate, error) {
	var certPEM, keyPEM []byte
	var err error

	if r.tlsJSONFile != "" {
		raw, err := os.ReadFile(r.tlsJSONFile)
		if err != nil {
			return nil, fmt.Errorf("read TLS JSON file: %w", err)
		}
		var bundle struct {
			CertPEM string `json:"certPem"`
			KeyPEM  string `json:"keyPem"`
			Cert    string `json:"cert"`
			Key     string `json:"key"`
		}
		if err := json.Unmarshal(raw, &bundle); err != nil {
			return nil, fmt.Errorf("parse TLS JSON file: %w", err)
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
			return nil, fmt.Errorf("read TLS cert file: %w", err)
		}
		keyPEM, err = os.ReadFile(r.keyFile)
		if err != nil {
			return nil, fmt.Errorf("read TLS key file: %w", err)
		}
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse TLS key pair: %w", err)
	}
	if pair.Leaf == nil {
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, fmt.Errorf("parse leaf certificate: %w", err)
		}
	}
	return &pair, nil
}
