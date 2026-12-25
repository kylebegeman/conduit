package proxy

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/retryafter"
	"github.com/kylebegeman/conduit/internal/statefile"
)

// CooldownInfo describes an active cooldown for health/dashboard inspection.
type CooldownInfo struct {
	Model         string `json:"model"`
	Until         string `json:"until"`
	RetryAfterSec int    `json:"retryAfterSec"`
	Reason        string `json:"reason"`
}

// CooldownTracker records temporary upstream rate-limit or overload windows per
// model key. Requests arriving while a model is cooling down receive an
// explicit 429 + Retry-After response immediately, with strictly zero silent
// fallback to any paid provider.
type CooldownTracker struct {
	mu          sync.Mutex
	entries     map[string]cooldownEntry
	nowFn       func() time.Time
	persistPath string
}

type cooldownEntry struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
}

func NewCooldownTracker(nowFn func() time.Time) *CooldownTracker {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CooldownTracker{
		entries: make(map[string]cooldownEntry),
		nowFn:   nowFn,
	}
}

// NewPersistentCooldownTracker loads and saves active cooldowns in stateDir/state/cooldowns.json.
func NewPersistentCooldownTracker(stateDir string, nowFn func() time.Time) *CooldownTracker {
	t := NewCooldownTracker(nowFn)
	if stateDir != "" {
		dir := filepath.Join(stateDir, "state")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			t.persistPath = filepath.Join(dir, "cooldowns.json")
			t.loadLocked()
		}
	}
	return t
}

// Active reports whether the given model key is currently in cooldown and how
// many seconds remain.
func (t *CooldownTracker) Active(model string) (active bool, retryAfterSec int, until time.Time, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.nowFn()
	entry, ok := t.entries[model]
	if !ok {
		return false, 0, time.Time{}, ""
	}
	remaining := entry.Until.Sub(now)
	if remaining <= 0 {
		delete(t.entries, model)
		t.saveLocked()
		return false, 0, time.Time{}, ""
	}
	secs := int(math.Ceil(remaining.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return true, secs, entry.Until, entry.Reason
}

// Record stores a cooldown window derived from Retry-After or defaultDur.
func (t *CooldownTracker) Record(model, retryAfterHeader string, defaultDur time.Duration, reason string) (int, time.Time) {
	now := t.nowFn()
	return t.record(model, now, ParseRetryAfter(retryAfterHeader, now, defaultDur), reason)
}

func (t *CooldownTracker) record(model string, now time.Time, dur time.Duration, reason string) (int, time.Time) {
	dur = min(max(dur, time.Second), retryafter.MaxInferenceDelay)
	until := now.Add(dur)

	t.mu.Lock()
	defer t.mu.Unlock()
	if previous, ok := t.entries[model]; ok && previous.Until.After(until) {
		return int(math.Ceil(previous.Until.Sub(now).Seconds())), previous.Until
	}
	t.entries[model] = cooldownEntry{Until: until, Reason: reason}
	t.saveLocked()
	return int(math.Ceil(dur.Seconds())), until
}

// Release ends the rate-limit holds of models that can run again before the time their
// provider named, because the limit itself was reset. Other holds keep theirs.
func (t *CooldownTracker) Release(models []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	released := false
	for _, model := range models {
		if e, ok := t.entries[model]; ok && e.Reason == holdReason(http.StatusTooManyRequests) {
			delete(t.entries, model)
			released = true
		}
	}
	if released {
		t.saveLocked()
	}
}

func holdReason(status int) string { return fmt.Sprintf("Upstream returned HTTP %d", status) }

// ActiveCount returns the number of non-expired cooldown entries for health checks.
func (t *CooldownTracker) ActiveCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowFn()
	count := 0
	pruned := false
	for k, e := range t.entries {
		if e.Until.After(now) {
			count++
		} else {
			delete(t.entries, k)
			pruned = true
		}
	}
	if pruned {
		t.saveLocked()
	}
	return count
}

// ListActive returns all non-expired cooldowns sorted by model ID.
func (t *CooldownTracker) ListActive() []CooldownInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.nowFn()
	out := make([]CooldownInfo, 0, len(t.entries))
	pruned := false
	for model, e := range t.entries {
		rem := e.Until.Sub(now)
		if rem <= 0 {
			delete(t.entries, model)
			pruned = true
			continue
		}
		secs := int(math.Ceil(rem.Seconds()))
		if secs < 1 {
			secs = 1
		}
		out = append(out, CooldownInfo{
			Model:         model,
			Until:         e.Until.UTC().Format(time.RFC3339Nano),
			RetryAfterSec: secs,
			Reason:        e.Reason,
		})
	}
	if pruned {
		t.saveLocked()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

func (t *CooldownTracker) loadLocked() {
	if t.persistPath == "" {
		return
	}
	raw, err := statefile.Read(t.persistPath, 0)
	if err != nil {
		return
	}
	var saved map[string]cooldownEntry
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	now := t.nowFn()
	latest := now.Add(retryafter.MaxInferenceDelay)
	for k, e := range saved {
		if e.Until.After(latest) {
			e.Until = latest
		}
		if e.Until.After(now) {
			t.entries[k] = e
		}
	}
}

func (t *CooldownTracker) saveLocked() {
	if t.persistPath == "" {
		return
	}
	b, err := json.Marshal(t.entries)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(t.persistPath), ".conduit-cd-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(name, t.persistPath)
}

// ParseRetryAfter parses an HTTP Retry-After header (delta-seconds or HTTP-date).
func ParseRetryAfter(raw string, now time.Time, fallback time.Duration) time.Duration {
	if delay, ok := retryafter.Parse(raw, now, retryafter.MaxInferenceDelay); ok {
		return delay
	}
	return fallback
}
