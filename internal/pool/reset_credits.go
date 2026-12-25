package pool

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The provider is asked at most this often. What it said is trusted for as long as a usage
// reading, because only a usage check asks again.
const resetCreditInterval = 10 * time.Minute

const codexConsumeURL = codexCreditsURL + "/consume"

// resetsIncomplete: OpenAI counts resets and names none of them. The next check asks again.
const resetsIncomplete = "Reset credit metadata incomplete"

// ResetCredits reads the banked resets of an account and uses none. The proxy substitutes the
// same credential and ChatGPT workspace used for quota collection.
//
// Only Codex has any that Conduit can use. Anthropic shows a Claude account's resets to its own
// software alone and forbids others to pass for it. xAI has no public way to ask, and no request
// ID that would make a second try safe. Those are used on the providers' own pages.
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
	info, err := parseCodexResets(raw, now)
	if err != nil {
		return nil, err
	}
	info.CheckedAt, info.AvailableCount = now.UTC().Format(time.RFC3339Nano), len(info.Resets)
	info.nameFirst()
	return info, nil
}

// nameFirst repeats the reset that is lost first, for readers that know no list.
func (info *ResetCreditsInfo) nameFirst() {
	info.NextCreditID, info.NextExpiresAt = "", ""
	if len(info.Resets) > 0 && info.Resets[0].ExpiresAt != "" {
		info.NextCreditID, info.NextExpiresAt = info.Resets[0].ID, info.Resets[0].ExpiresAt
	}
}

// parseCodexResets lists what can be used, the one that is lost first in front and those
// without an end last. It counts the available ones that this plan cannot use as well, because
// OpenAI's own count does too.
func parseCodexResets(raw []byte, now time.Time) (*ResetCreditsInfo, error) {
	var body struct {
		Credits []json.RawMessage `json:"credits"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Credits == nil {
		return nil, errors.New("malformed reset credits")
	}
	info, ends := &ResetCreditsInfo{}, make(map[string]int64)
	for _, entry := range body.Credits {
		var c struct {
			ID        string  `json:"id"`
			Status    string  `json:"status"`
			Type      string  `json:"reset_type"`
			Expires   *string `json:"expires_at"` // null for one that does not expire
			Supported *bool   `json:"is_supported_by_plan"`
		}
		if json.Unmarshal(entry, &c) != nil {
			continue
		}
		if c.Status == "redeeming" {
			info.going = append(info.going, c.ID)
		}
		if c.Status != "available" {
			continue
		}
		info.named++
		if c.Type != "codex_rate_limits" || c.Supported != nil && !*c.Supported ||
			c.ID == "" || len(c.ID) > 256 || strings.TrimSpace(c.ID) != c.ID {
			continue
		}
		if _, seen := ends[c.ID]; seen {
			continue
		}
		r, end := BankedReset{ID: c.ID}, neverReset
		if c.Expires != nil {
			expiry, ok := providerTime(*c.Expires)
			if !ok || !expiry.After(now) {
				continue
			}
			r.ExpiresAt, end = expiry.UTC().Format(time.RFC3339Nano), expiry.UnixMilli()
		}
		ends[c.ID] = end
		info.Resets = append(info.Resets, r)
	}
	slices.SortStableFunc(info.Resets, func(a, b BankedReset) int { return cmp.Compare(ends[a.ID], ends[b.ID]) })
	return info, nil
}

func currentResetCredits(info *ResetCreditsInfo, now time.Time) bool {
	if info == nil {
		return false
	}
	checked, ok := providerTime(info.CheckedAt)
	if !ok || !freshReading(&checked, now) {
		return false
	}
	if info.NextExpiresAt == "" {
		return info.AvailableCount == 0 || info.Error != "" || len(info.Resets) > 0
	}
	expiry, ok := providerTime(info.NextExpiresAt)
	return ok && expiry.After(now)
}

// askedRecently is about the last attempt, which can be later than what is still trusted.
func askedRecently(info *ResetCreditsInfo, now time.Time) bool {
	if info == nil {
		return false
	}
	asked := info.askedAt
	if checked, ok := providerTime(info.CheckedAt); ok && checked.After(asked) {
		asked = checked
	}
	return !asked.After(now) && now.Sub(asked) < resetCreditInterval
}

// balance reads the resets that belong to a usage reading, or knows from it that there are none.
func (m *ManagementClient) balance(ctx context.Context, cred Credential, now time.Time, u *Usage) (*ResetCreditsInfo, error) {
	if !u.ResetCountUnknown && u.BankedResets == 0 {
		return &ResetCreditsInfo{CheckedAt: now.UTC().Format(time.RFC3339Nano), whole: true}, nil
	}
	info, err := m.ResetCredits(ctx, cred, now)
	if err == nil && !u.ResetCountUnknown {
		info.whole = u.BankedResets <= info.named
		info.AvailableCount = min(info.AvailableCount, u.BankedResets)
		if info.AvailableCount == 0 && !info.whole {
			info.Error = resetsIncomplete
		}
	}
	return info, err
}

// collectResetCredits finds the balance for a usage check. A metadata failure must not
// invalidate a valid allowance reading, nor what was read a moment ago. The caller drops
// previous when the count changed, so a deadline is never attached to another count.
func (m *ManagementClient) collectResetCredits(ctx context.Context, cred Credential, now time.Time, u *Usage, previous *ResetCreditsInfo) *ResetCreditsInfo {
	trusted := currentResetCredits(previous, now)
	if u.ResetCountUnknown {
		// A reading that names no count is not one that says zero.
		if trusted && previous.Error == "" {
			u.BankedResets = previous.AvailableCount
			return previous
		}
		return &ResetCreditsInfo{CheckedAt: now.UTC().Format(time.RFC3339Nano)}
	}
	if u.BankedResets > 0 && trusted && previous.Error != resetsIncomplete && askedRecently(previous, now) {
		return previous
	}
	info, err := m.balance(ctx, cred, now, u)
	if err == nil {
		return info
	}
	if trusted && previous.Error == "" {
		kept := *previous
		kept.askedAt = now
		return &kept
	}
	return &ResetCreditsInfo{CheckedAt: now.UTC().Format(time.RFC3339Nano), AvailableCount: u.BankedResets, Error: "Reset credit metadata unavailable"}
}

// resetAnswer is what came of asking OpenAI to use a reset.
type resetAnswer int

const (
	// resetUnknown: the reply got lost or makes no sense. Only the balance can tell.
	resetUnknown resetAnswer = iota
	resetUsed
	resetNothing // Too little is used. OpenAI keeps the reset for later.
	resetGone    // Used before, expired or withdrawn.
	resetWait    // OpenAI wants some time first.
	resetSignIn
	resetRefused
)

// redeemReset uses one reset. That cannot be undone, so it is always named, and the request
// has an ID that belongs to it for good: asking twice cannot use two.
func (m *ManagementClient) redeemReset(ctx context.Context, cred Credential, id string) resetAnswer {
	ctx, cancel := context.WithTimeout(ctx, mgmtTimeout)
	defer cancel()
	body, err := json.Marshal(map[string]string{"credit_id": id, "redeem_request_id": resetRequestID(cred, id)})
	if err != nil {
		return resetRefused
	}
	headers := map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json"}
	if cred.ChatGPTAccountID != "" {
		headers["Chatgpt-Account-Id"] = cred.ChatGPTAccountID
	}
	reply, err := m.send(ctx, cred, http.MethodPost, codexConsumeURL, headers, string(body))
	switch {
	case err != nil:
		return resetUnknown
	case reply.status == http.StatusTooManyRequests:
		return resetWait
	case reply.status == http.StatusUnauthorized, reply.status == http.StatusForbidden:
		return resetSignIn
	case reply.status >= 400 && reply.status < 500:
		return resetRefused
	case reply.status < 200 || reply.status > 299:
		return resetUnknown
	}
	// Refusals arrive with a good status as well. Only the code counts.
	var said struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(reply.body, &said) != nil {
		return resetUnknown
	}
	switch said.Code {
	case "reset", "already_redeemed": // OpenAI says the second about this very request ID.
		return resetUsed
	case "nothing_to_reset":
		return resetNothing
	case "no_credit":
		return resetGone
	}
	return resetUnknown
}

// resetRequestID names the request to use a reset: a version 5 UUID of the account and the
// reset, which stays the same across tries and restarts.
func resetRequestID(cred Credential, id string) string {
	sum := sha1.Sum([]byte(strings.Join([]string{"conduit banked reset", cmp.Or(cred.ChatGPTAccountID, cred.Name), id}, "\x00")))
	sum[6], sum[8] = sum[6]&0x0f|0x50, sum[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ClearCooldown ends the holds that a used up allowance put on an account. Without it the SDK
// goes on skipping the account until the date its limit would have reset.
func (m *ManagementClient) ClearCooldown(ctx context.Context, cred Credential) error {
	_, err := m.doJSON(ctx, http.MethodPost, "/routing/cooldown/reset", map[string]string{"auth_index": cred.AuthIndex})
	return err
}
