// Package retryafter normalizes HTTP retry hints without retaining header text.
package retryafter

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxInferenceDelay bounds model cooldowns and client-facing inference hints.
const MaxInferenceDelay = 15 * time.Minute

// Parse accepts a single delay in seconds or HTTP date. A valid zero (or
// elapsed date) differs from a missing or invalid hint. Callers choose caps.
func Parse(raw string, now time.Time, limit time.Duration) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if strings.Trim(raw, "0123456789") == "" {
		seconds, err := strconv.ParseUint(raw, 10, 64)
		if errors.Is(err, strconv.ErrRange) || seconds > uint64(limit/time.Second) {
			return limit, true
		}
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(raw)
	if err != nil {
		return 0, false
	}
	return min(max(0, when.Sub(now)), limit), true
}

// Header rejects conflicting values, including multiple field lines.
func Header(h http.Header, now time.Time, limit time.Duration) (time.Duration, bool) {
	if values := h.Values("Retry-After"); len(values) == 1 {
		return Parse(values[0], now, limit)
	}
	return 0, false
}
