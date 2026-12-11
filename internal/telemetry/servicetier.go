package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const maxServiceTierRecords = 256

// ServiceTierDecision records bounded service_tier routing & response metadata
// under a hashed session identity (never storing prompts or credentials).
type ServiceTierDecision struct {
	SessionHash    string  `json:"-"`
	Model          string  `json:"model"`
	Requested      string  `json:"requested"`
	Effective      string  `json:"effective"`
	Observed       *string `json:"observed"`
	MetadataStatus string  `json:"metadataStatus"` // matched | differed | unobserved
	At             int64   `json:"at"`             // epoch ms
}

// HashSessionID derives an opaque session fingerprint for service-tier lookup.
func HashSessionID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("conduit-tier-session:" + trimmed))
	return hex.EncodeToString(sum[:12])
}

// RecordServiceTier appends a bounded service_tier decision to the store.
func (s *Store) RecordServiceTier(sessionID string, dec ServiceTierDecision) {
	hash := HashSessionID(sessionID)
	if hash == "" || dec.Model == "" || dec.Requested == "" {
		return
	}
	dec.SessionHash = hash
	if dec.Effective == "" {
		dec.Effective = dec.Requested
	}
	switch {
	case dec.Observed == nil || *dec.Observed == "":
		dec.Observed = nil
		dec.MetadataStatus = "unobserved"
	case *dec.Observed == dec.Effective:
		dec.MetadataStatus = "matched"
	default:
		dec.MetadataStatus = "differed"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.serviceTiers = append(s.serviceTiers, dec)
	if len(s.serviceTiers) > maxServiceTierRecords {
		s.serviceTiers = s.serviceTiers[len(s.serviceTiers)-maxServiceTierRecords:]
	}
}

// LookupServiceTier returns the most recent service_tier decision for sessionID
// recorded at or after sinceMs (epoch ms), or nil if none exists.
func (s *Store) LookupServiceTier(sessionID string, sinceMs int64) *ServiceTierDecision {
	hash := HashSessionID(sessionID)
	if hash == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.serviceTiers) - 1; i >= 0; i-- {
		d := s.serviceTiers[i]
		if d.SessionHash == hash && d.At >= sinceMs {
			cp := d
			return &cp
		}
	}
	return nil
}

// ExtractServiceTier reads the top-level or nested response "service_tier" string
// from an OpenAI JSON payload without retaining any message content.
func ExtractServiceTier(raw []byte) string {
	if len(raw) == 0 || !strings.Contains(string(raw), "service_tier") {
		return ""
	}
	var env struct {
		ServiceTier string `json:"service_tier"`
		Response    *struct {
			ServiceTier string `json:"service_tier"`
		} `json:"response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	if t := normalizeTier(env.ServiceTier); t != "" {
		return t
	}
	if env.Response != nil {
		return normalizeTier(env.Response.ServiceTier)
	}
	return ""
}

func normalizeTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "default", "priority", "ultrafast", "flex", "scale", "auto":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}
