package proxy

import (
	"testing"
	"time"
)

func TestOverlappingResponsesPreserveLongestActiveCooldown(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	tracker := NewCooldownTracker(func() time.Time { return now })

	_, deadline := tracker.Record("model", "90", 30*time.Second, "long window")
	now = now.Add(10 * time.Second)
	seconds, until := tracker.Record("model", "5", 30*time.Second, "short window")
	if seconds != 80 || !until.Equal(deadline) {
		t.Fatalf("second response advertises %d seconds until %v, want 80 until %v", seconds, until, deadline)
	}
	now = now.Add(6 * time.Second)
	active, remaining, _, reason := tracker.Active("model")
	if !active || remaining != 74 || reason != "long window" {
		t.Fatalf("active = %v, remaining = %d, reason = %q", active, remaining, reason)
	}

	seconds, extended := tracker.Record("model", "120", 30*time.Second, "extended window")
	if seconds != 120 || !extended.Equal(now.Add(120*time.Second)) {
		t.Fatalf("longer response returned %d seconds until %v", seconds, extended)
	}
	now = extended
	if active, _, _, _ := tracker.Active("model"); active {
		t.Fatal("cooldown remained after its deadline")
	}
}
