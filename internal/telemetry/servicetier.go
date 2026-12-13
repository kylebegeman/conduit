package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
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
	const prefix = "conduit-tier-session:"
	var sum [32]byte
	if len(prefix)+len(trimmed) <= 128 {
		var buf [128]byte
		n := copy(buf[:], prefix)
		n += copy(buf[n:], trimmed)
		sum = sha256.Sum256(buf[:n])
	} else {
		h := sha256.New()
		_, _ = h.Write([]byte(prefix))
		_, _ = h.Write([]byte(trimmed))
		h.Sum(sum[:0])
	}
	var out [24]byte
	hex.Encode(out[:], sum[:12])
	return string(out[:])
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
	if s.tierCount < maxServiceTierRecords {
		if len(s.serviceTiers) < maxServiceTierRecords {
			s.serviceTiers = append(s.serviceTiers, dec)
		} else {
			idx := (s.tierHead + s.tierCount) % maxServiceTierRecords
			s.serviceTiers[idx] = dec
		}
		s.tierCount++
	} else {
		s.serviceTiers[s.tierHead] = dec
		s.tierHead++
		if s.tierHead == maxServiceTierRecords {
			s.tierHead = 0
		}
	}
}

// LookupServiceTier returns the most recent service_tier decision for sessionID
// recorded at or after sinceMs (epoch ms), or nil if none exists.
func (s *Store) LookupServiceTier(sessionID string, sinceMs int64) *ServiceTierDecision {
	return s.lookupTier(sessionID, sinceMs, false)
}

// LookupLoomTier reports only decisions understood by the legacy hub.
func (s *Store) LookupLoomTier(sessionID string, sinceMs int64) *ServiceTierDecision {
	return s.lookupTier(sessionID, sinceMs, true)
}

func (s *Store) lookupTier(sessionID string, sinceMs int64, compat bool) *ServiceTierDecision {
	hash := HashSessionID(sessionID)
	if hash == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ringLen := len(s.serviceTiers)
	for i := s.tierCount - 1; i >= 0; i-- {
		idx := s.tierHead + i
		if idx >= ringLen {
			idx -= ringLen
		}
		d := s.serviceTiers[idx]
		if d.SessionHash == hash && d.At >= sinceMs {
			cp := d
			if compat {
				if d.Requested != "ultrafast" || (d.Effective != "ultrafast" && d.Effective != "priority") {
					continue
				}
				if cp.Observed != nil {
					switch *cp.Observed {
					case "default", "priority", "ultrafast", "flex", "scale":
					default:
						cp.Observed = nil
						cp.MetadataStatus = "unobserved"
					}
				}
			}
			return &cp
		}
	}
	return nil
}

// ExtractServiceTier reads the top-level or nested response "service_tier" string
// from an OpenAI JSON payload without retaining any message content.
func ExtractServiceTier(raw []byte) string {
	return ExtractUsageAndServiceTier(raw, nil, true)
}

func normalizeTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "default", "priority", "ultrafast", "flex", "scale", "auto":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}
