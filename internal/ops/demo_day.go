package ops

import (
	"fmt"
	"sort"
	"time"

	"github.com/kylebegeman/conduit/internal/telemetry"
)

// demoDay is the morning behind the demo's hand-written requests: enough of them to show who
// works when, how long answers take, and the odd one that goes wrong. The same every time.
func demoDay(now time.Time) []telemetry.RequestRecord {
	// A small fixed sequence, so a screenshot taken twice is the same screenshot.
	seed := uint32(20240607)
	next := func(n int) int {
		seed = seed*1664525 + 1013904223
		return int(seed>>8) % n
	}
	type call struct{ model, account, route, transport string }
	streams := []struct {
		client, device string
		thread         int
		// starts and gap are minutes ago, and minutes between two requests.
		starts, gap, count int
		// fast and slow bound the answer's time, in milliseconds.
		fast, slow int
		calls      []call
	}{
		{"t3-code", "workstation", 1, 26, 2, 24, 1300, 14000, []call{{"claude-opus-5-5", "auth-1", "/v1/messages", "http"}, {"claude-opus-5-5", "auth-1", "/v1/messages", "http"}, {"claude-haiku-5-5", "auth-1", "/v1/messages", "http"}}},
		{"t3-code", "macbook-air", 2, 118, 3, 22, 1600, 19000, []call{{"gpt-6.2-sol", "auth-4", "/v1/responses", "websocket"}}},
		{"t3-code", "workstation", 3, 214, 2, 18, 1300, 12000, []call{{"claude-sonnet-5-5", "auth-3", "/v1/messages", "http"}}},
		{"personal", "workstation", 4, 31, 9, 9, 900, 8000, []call{{"grok-4-code", "auth-8", "/v1/chat/completions", "http"}, {"gpt-6-astra", "auth-4", "/v1/responses", "http"}}},
		{"personal", "macbook-air", 5, 168, 5, 11, 1100, 9000, []call{{"gpt-6-astra", "auth-5", "/v1/responses", "http"}}},
		{"app-assistant", "", 0, 24, 17, 14, 500, 1700, []call{{"gemini-4-neon-xhigh", "auth-7", "/v1/chat/completions", "http"}}},
		{"ci-runner", "", 0, 74, 1, 7, 900, 3600, []call{{"claude-sonnet-5-5", "auth-1", "/v1/messages", "http"}}},
		{"ci-runner", "", 0, 193, 1, 6, 900, 3600, []call{{"claude-haiku-5-5", "auth-3", "/v1/messages", "http"}}},
	}

	var out []telemetry.RequestRecord
	ended := make(map[string]time.Time)
	for s, stream := range streams {
		ago := float64(stream.starts)
		for i := range stream.count {
			c := stream.calls[next(len(stream.calls))]
			// Most answers are quick and a few are long.
			spread := next(1000) * next(1000) / 1000
			took := int64(stream.fast + (stream.slow-stream.fast)*spread/1000)
			done := now.Add(-time.Duration(ago * float64(time.Minute)))
			r := telemetry.RequestRecord{
				ID: fmt.Sprintf("req-day-%d-%d", s+1, i+1), StartedAt: done.Add(-time.Duration(took) * time.Millisecond).UTC().Format(time.RFC3339), CompletedAt: done.UTC().Format(time.RFC3339),
				LatencyMs: took, Client: stream.client, Device: stream.device, Method: "POST", Route: c.route, Transport: c.transport,
				Upstream: "cliproxy", Account: c.account, Model: c.model, Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
				InputTokens: ptrI64(int64(900 + next(16000))), OutputTokens: ptrI64(int64(120 + next(2600))), CacheReadTokens: ptrI64(int64(next(52000))),
			}
			if c.transport == "websocket" {
				r.Method, r.HTTPStatus = "GET", 101
			}
			if stream.thread > 0 {
				r.ThreadKey = telemetry.HashThreadKey(fmt.Sprintf("demo-thread-%d", stream.thread))
			}
			switch r.ID {
			case "req-day-1-9":
				// One account was full for a moment, and the next one answered.
				r.Attempts, r.Failovers, r.Account = 2, 1, "auth-2"
				r.RouteAttempts = []telemetry.RouteAttempt{
					{Upstream: "cliproxy", Account: "auth-1", Status: "failed", Transport: "http", Reason: "rate-limit", HTTPStatus: 429, LatencyMs: 280},
					{Upstream: "cliproxy", Account: "auth-2", Status: "success", Transport: "http", Reason: "none", HTTPStatus: 200, LatencyMs: took - 280, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens},
				}
			case "req-day-2-14":
				r.Status, r.Reason, r.HTTPStatus = "aborted", "aborted", 101
				r.InputTokens, r.OutputTokens, r.CacheReadTokens = nil, nil, nil
			case "req-day-6-6":
				// The answer behind the cooldown in the activity log.
				r.Status, r.Reason, r.HTTPStatus, r.Model = "failed", "rate-limit", 429, "gemini-4-flash"
				r.InputTokens, r.OutputTokens, r.CacheReadTokens = nil, nil, nil
				r.RouteAttempts = []telemetry.RouteAttempt{{Upstream: "cliproxy", Account: "auth-7", Status: "failed", Transport: "http", Reason: "rate-limit", HTTPStatus: 429, LatencyMs: took}}
			}
			ended[r.ID] = done
			out = append(out, r)
			ago += float64(stream.gap) * (0.4 + float64(next(120))/100)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return ended[out[i].ID].After(ended[out[j].ID]) })
	return out
}
