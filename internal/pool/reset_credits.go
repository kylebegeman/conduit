package pool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const resetCreditInterval = 10 * time.Minute

// ResetCredits reads metadata only. The proxy substitutes the same credential
// and ChatGPT workspace used for quota collection. No redemption is performed.
func (m *ManagementClient) ResetCredits(ctx context.Context, cred Credential, now time.Time) (*ResetCreditsInfo, error) {
	if cred.Provider != ProviderCodex || cred.AuthIndex == "" {
		return nil, errors.New("reset credits require a Codex credential")
	}
	ctx, cancel := context.WithTimeout(ctx, mgmtTimeout)
	defer cancel()
	raw, err := m.apiCall(ctx, cred, http.MethodGet, codexCreditsURL, codexHeaders(cred), "")
	if err != nil {
		return nil, err
	}
	var body struct {
		Credits []json.RawMessage `json:"credits"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Credits == nil {
		return nil, errors.New("malformed reset credits")
	}
	info := &ResetCreditsInfo{CheckedAt: now.UTC().Format(time.RFC3339Nano)}
	seen := make(map[string]bool)
	var next time.Time
	for _, entry := range body.Credits {
		var c struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Type    string `json:"reset_type"`
			Expires string `json:"expires_at"`
		}
		if json.Unmarshal(entry, &c) != nil || c.Status != "available" || c.Type != "codex_rate_limits" ||
			c.ID == "" || len(c.ID) > 256 || strings.TrimSpace(c.ID) != c.ID || seen[c.ID] {
			continue
		}
		expiry, ok := providerTime(c.Expires)
		if !ok || !expiry.After(now) {
			continue
		}
		seen[c.ID] = true
		info.AvailableCount++
		if next.IsZero() || expiry.Before(next) {
			next = expiry
			info.NextCreditID = c.ID
			info.NextExpiresAt = expiry.UTC().Format(time.RFC3339Nano)
		}
	}
	return info, nil
}

func currentResetCredits(info *ResetCreditsInfo, now time.Time) bool {
	if info == nil {
		return false
	}
	checked, ok := providerTime(info.CheckedAt)
	if !ok || checked.After(now) || now.Sub(checked) >= resetCreditInterval {
		return false
	}
	if info.NextExpiresAt == "" {
		return info.AvailableCount == 0 || info.Error != ""
	}
	expiry, ok := providerTime(info.NextExpiresAt)
	return ok && expiry.After(now)
}

// A metadata failure must not invalidate a valid allowance reading. Never
// attach a previous deadline to a changed count or a failed metadata read.
func (m *ManagementClient) collectResetCredits(ctx context.Context, cred Credential, now time.Time, banked int, previous *ResetCreditsInfo) *ResetCreditsInfo {
	info := &ResetCreditsInfo{CheckedAt: now.UTC().Format(time.RFC3339Nano)}
	if banked == 0 {
		return info
	}
	if currentResetCredits(previous, now) {
		return previous
	}
	details, err := m.ResetCredits(ctx, cred, now)
	if err != nil {
		info.AvailableCount = banked
		info.Error = "Reset credit metadata unavailable"
		return info
	}
	details.AvailableCount = min(details.AvailableCount, banked)
	return details
}
