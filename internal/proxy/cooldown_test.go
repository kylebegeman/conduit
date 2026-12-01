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

func TestRetryAfterRespectsValidDeltaAndDateAtPolicyBounds(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header string
		want   int
	}{
		{"0", 1},
		{"Tue, 01 Dec 2026 12:00:00 GMT", 1},
		{"Tue, 01 Dec 2026 12:00:12 GMT", 12},
		{"9999999999", 900},
		{"later", 30},
	} {
		t.Run(tc.header, func(t *testing.T) {
			tracker := NewCooldownTracker(func() time.Time { return now })
			seconds, _ := tracker.Record("model", tc.header, 30*time.Second, "rate limit")
			if seconds != tc.want {
				t.Fatalf("retry after %q = %d seconds, want %d", tc.header, seconds, tc.want)
			}
		})
	}
}

func TestCooldownAppliesOnlyToTheRequestedModelID(t *testing.T) {
	tracker := NewCooldownTracker(nil)
	tracker.Record("local/Model-A", "30", time.Minute, "busy")
	if active, _, _, _ := tracker.Active("local/model-a"); active {
		t.Fatal("a different model in the catalog inherited the cooldown")
	}
	tracker.Record("", "30", time.Minute, "default model busy")
	if active, _, _, _ := tracker.Active("_default"); active {
		t.Fatal("a named model inherited the unspecified model's cooldown")
	}
}
