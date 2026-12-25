package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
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

func TestReleaseEndsOnlyTheHoldsOfAResetLimit(t *testing.T) {
	dir := t.TempDir()
	tracker := NewPersistentCooldownTracker(dir, nil)
	for model, status := range map[string]int{"limited": 429, "other": 429, "overloaded": 503} {
		tracker.Record(model, "600", time.Minute, holdReason(status))
	}
	tracker.Release([]string{"limited", "overloaded", "unknown"})
	for _, tracker := range []*CooldownTracker{tracker, NewPersistentCooldownTracker(dir, nil)} {
		for model, want := range map[string]bool{"limited": false, "other": true, "overloaded": true} {
			if active, _, _, _ := tracker.Active(model); active != want {
				t.Errorf("%s on hold = %v", model, active)
			}
		}
	}
}

func TestGeminiTransientFailures(t *testing.T) {
	for _, embedded := range []bool{true, false} {
		for _, status := range []int{429, 503, 502} {
			t.Run(fmt.Sprintf("embedded=%t/%d", embedded, status), func(t *testing.T) {
				var calls atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Retry-After", "7")
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					fmt.Fprintf(w, `{"error":{"code":%d,"message":"provider-marker"}}`, status)
				}))
				defer up.Close()
				gw := embeddedTestGateway(t, up)
				gw.router.Default().Embedded = embedded
				now := time.Date(2026, 12, 19, 14, 0, 0, 654321000, time.UTC)
				gw.cooldowns = NewPersistentCooldownTracker(t.TempDir(), func() time.Time { return now })
				request := func(model string) *httptest.ResponseRecorder {
					r := httptest.NewRequest("POST", "/v1beta/models/"+model+":streamGenerateContent?alt=sse", strings.NewReader(`{"contents":[]}`))
					r.Header.Set("X-Goog-Api-Key", "synthetic")
					w := httptest.NewRecorder()
					gw.ServeHTTP(w, r)
					return w
				}
				w := request("gemini-neon-high")
				if w.Code != status || w.Header().Get("Retry-After") != "7" || calls.Load() != 1 || embedded && strings.Contains(w.Body.String(), "provider-marker") {
					t.Fatalf("first response: %d %v %s", w.Code, w.Header(), w.Body)
				}
				if status == 502 {
					if gw.cooldowns.ActiveCount() != 0 || w.Header().Get("X-Conduit-Cooldown-Until") != "" {
						t.Fatal("502 created a quota cooldown")
					}
					return
				}
				deadline := now.Add(7 * time.Second).Format(time.RFC3339Nano)
				if got := w.Header().Get("X-Conduit-Cooldown-Until"); got != deadline || gw.cooldowns.ListActive()[0].Until != deadline {
					t.Fatalf("deadline %s want %s", got, deadline)
				}
				now = now.Add(5100 * time.Millisecond)
				w = request("gemini-neon-high")
				var reply struct {
					Error struct {
						Code                  int
						Status, Type, Message string
						Seconds               int    `json:"retry_after_secs"`
						Until                 string `json:"cooldown_until"`
					}
				}
				if json.Unmarshal(w.Body.Bytes(), &reply) != nil || w.Code != 429 || reply.Error.Code != 429 || reply.Error.Status != "RESOURCE_EXHAUSTED" || reply.Error.Type != "rate_limit_cooldown" || reply.Error.Seconds != 2 || reply.Error.Until != deadline || !strings.Contains(reply.Error.Message, fmt.Sprintf("HTTP %d", status)) || w.Header().Get("Retry-After") != "2" || w.Header().Get("X-Conduit-Cooldown-Until") != deadline {
					t.Fatalf("local cooldown: %d %v %s", w.Code, w.Header(), w.Body)
				}
				if r := gw.telemetry.Records()[0]; r.Status != "refused" || r.Reason != "cooldown" || r.Attempts != 0 || calls.Load() != 1 {
					t.Fatalf("early retry reached upstream: %+v", r)
				}
				request("gemini-neon-xhigh")
				if calls.Load() != 2 {
					t.Fatal("sibling inherited cooldown")
				}
				now = now.Add(1900 * time.Millisecond)
				request("gemini-neon-high")
				if calls.Load() != 3 {
					t.Fatal("cooldown survived its deadline")
				}
			})
		}
	}
}

func TestGeminiTransportErrorIsAmbiguous(t *testing.T) {
	up := httptest.NewServer(http.NotFoundHandler())
	gw := embeddedTestGateway(t, up)
	up.Close()
	r := httptest.NewRequest("POST", "/v1beta/models/gemini-neon-xhigh:generateContent", strings.NewReader(`{"contents":[]}`))
	r.Header.Set("X-Goog-Api-Key", "synthetic")
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, r)
	var reply struct {
		Error struct {
			Code                  int
			Status, Type, Message string
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil || w.Code != 502 || reply.Error.Code != 502 || reply.Error.Status != "UNAVAILABLE" || reply.Error.Type != "upstream_unreachable" || !strings.Contains(reply.Error.Message, "Check for completed work") || w.Header().Get("Retry-After") != "" || gw.cooldowns.ActiveCount() != 0 {
		t.Fatalf("transport error: %d %v %s", w.Code, w.Header(), w.Body)
	}
}

func TestExternalSocketCooldown(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	const refusal = `{"type":"error","status":429,"headers":{"Retry-After":"7"},"error":{"type":"rate_limit_error"}}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
			calls.Add(1)
			if err := ws.Write(ctx, websocket.MessageText, []byte(refusal)); err != nil {
				return
			}
		}
	}))
	defer up.Close()
	gw := embeddedTestGateway(t, up)
	gw.router.Default().Embedded = false
	now := time.Date(2026, 12, 19, 14, 0, 0, 654321000, time.UTC)
	gw.cooldowns = NewCooldownTracker(func() time.Time { return now })
	finished := make(chan struct{})
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		gw.ServeHTTP(w, r)
	}))
	defer front.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(front.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer synthetic"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	turn := func() string {
		t.Helper()
		if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"fixture","input":[]}`)); err != nil {
			t.Fatal(err)
		}
		_, frame, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return string(frame)
	}
	if first := turn(); first != refusal {
		t.Fatalf("changed external response: %s", first)
	}
	second := turn()
	if calls.Load() != 1 || !strings.Contains(second, `"Retry-After":"7"`) || !strings.Contains(second, `"type":"cooldown"`) || !strings.Contains(second, `"cooldown_until":"2026-12-19T14:00:07.654321Z"`) {
		t.Fatalf("local refusal: %s, attempts %d", second, calls.Load())
	}
	ws.CloseNow()
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if rows := gw.telemetry.Records(); len(rows) != 2 || rows[0].Reason != "cooldown" || rows[0].Attempts != 0 || rows[1].Attempts != 1 || rows[1].Status != "failed" {
		t.Fatalf("wrong session accounting: %+v", rows)
	}
}

func TestHTTPDateCooldownKeepsAbsoluteDeadline(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 0, 0, 654321000, time.UTC)
	until := now.Truncate(time.Second).Add(10 * time.Second)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", until.Format(http.TimeFormat))
		w.WriteHeader(503)
	}))
	defer up.Close()
	gw := embeddedTestGateway(t, up)
	gw.cooldowns = NewCooldownTracker(func() time.Time { return now })
	req := httptest.NewRequest("POST", "/v1beta/models/gemini-test:generateContent", strings.NewReader(`{"contents":[]}`))
	req.Header.Set("X-Goog-Api-Key", "synthetic")
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, req)
	if w.Code != 503 || w.Header().Get("Retry-After") != "10" || w.Header().Get("X-Conduit-Cooldown-Until") != until.Format(time.RFC3339Nano) {
		t.Fatalf("rounded the absolute deadline: %d %v", w.Code, w.Header())
	}
}

func TestRestoredCooldownBoundAndFilePrivacy(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	c := NewPersistentCooldownTracker(dir, clock)
	c.entries["fixture"] = cooldownEntry{Until: now.Add(24 * time.Hour)}
	c.saveLocked()
	if active, seconds, _, _ := NewPersistentCooldownTracker(dir, clock).Active("fixture"); !active || seconds != 900 {
		t.Error("restored cooldown exceeded live limit")
	}
	other := c.persistPath + ".other"
	if err := os.Rename(c.persistPath, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, c.persistPath); err != nil {
		t.Skip("symlinks unavailable")
	}
	if NewPersistentCooldownTracker(dir, clock).ActiveCount() != 0 {
		t.Error("accepted linked cooldowns")
	}
}
