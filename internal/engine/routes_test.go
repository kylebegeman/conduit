package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/telemetry"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// Use the same embedded service as the other gateway checks. Every catalog,
// inference URL and credential in this test belongs to a loopback fixture.
type routeFixture struct {
	config []sdk.OpenAICompatibility
	mu     sync.Mutex
	calls  map[string]int
	first  map[string]string
}

func newRouteFixture(t *testing.T) *routeFixture {
	f := &routeFixture{calls: map[string]int{}, first: map[string]string{}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model         string
			Stream        bool
			MaxTokens     int `json:"max_tokens"`
			MaxCompletion int `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/v1/chat/completions" {
			t.Error("unexpected provider request")
			w.WriteHeader(400)
			return
		}
		key := r.Header.Get("Authorization")
		if key != "Bearer fixture-attempt-a" && key != "Bearer fixture-attempt-b" {
			t.Error("request escaped provider pin or used the wrong credential")
			w.WriteHeader(400)
			return
		}
		f.mu.Lock()
		f.calls[req.Model]++
		n := f.calls[req.Model]
		if n == 1 {
			f.first[req.Model] = key
		} else if f.first[req.Model] == key {
			t.Error("retried failed credential instead of trying the eligible alternate")
		}
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch req.Model {
		case "ci-model":
			if max(req.MaxTokens, req.MaxCompletion) != 24 {
				t.Error("CI output limit did not reach provider")
			}
		case "error-model":
			fmt.Fprint(w, `{"error":{"message":"secret-provider-marker"}}`)
			return
		case "empty-stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			return
		case "ambiguous-model", "ambiguous-stream":
			w.Header().Set("Retry-After", "48")
			w.WriteHeader(502)
			fmt.Fprint(w, `{"error":{"message":"secret-provider-marker"}}`)
			return
		case "quota-model", "pinned-model":
			w.Header().Set("Retry-After", "54")
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":{"message":"secret-provider-marker","type":"rate_limit_error"}}`)
			return
		default:
			if n == 1 {
				w.WriteHeader(503)
				fmt.Fprint(w, `{"error":{"message":"secret-provider-marker"}}`)
				return
			}
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: "+`{"id":"private-response","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"fixture-answer"},"finish_reason":null}]}`+"\n\n", req.Model)
			fmt.Fprintf(w, "data: "+`{"id":"private-response","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":3},"service_tier":"priority"}`+"\n\ndata: [DONE]\n\n", req.Model)
			return
		}
		fmt.Fprintf(w, `{"id":"private-response","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"fixture-answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":3},"service_tier":"priority"}`, req.Model)
	}))
	t.Cleanup(backend.Close)
	provider := sdk.OpenAICompatibility{Name: "sample", BaseURL: backend.URL + "/v1",
		APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: "fixture-attempt-a", ProxyURL: "direct"}, {APIKey: "fixture-attempt-b", ProxyURL: "direct"}}}
	for _, model := range []string{"json-model", "sse-model", "socket-model", "pinned-model", "quota-model", "ci-model", "error-model", "ambiguous-model", "ambiguous-stream", "empty-stream"} {
		provider.Models = append(provider.Models, sdk.OpenAICompatibilityModel{Name: model, Alias: model})
	}
	f.config = []sdk.OpenAICompatibility{provider, {
		Name: "excluded", Priority: 100, BaseURL: backend.URL + "/v1",
		APIKeyEntries: []sdk.OpenAICompatibilityAPIKey{{APIKey: "excluded-key", ProxyURL: "direct"}},
		Models:        []sdk.OpenAICompatibilityModel{{Name: "pinned-model", Alias: "pinned-model"}},
	}}
	return f
}

func awaitRecords(t *testing.T, traffic *telemetry.Store, count int) []telemetry.RequestRecord {
	t.Helper()
	// Socket accounting runs after delivering the last frame.
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows := traffic.Records()
		if len(rows) >= count {
			return rows
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d traffic records, want %d", len(rows), count)
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *routeFixture) check(t *testing.T, base string, traffic *telemetry.Store, pm *policy.Manager, cooldowns *proxy.CooldownTracker) {
	headers := http.Header{"X-Conduit-Device": {"Laptop-1"}, "X-Loom-Thread-Id": {"raw-session-remote"}}
	for _, model := range []string{"json-model", "sse-model", "socket-model"} {
		before := len(traffic.Records())
		if model == "socket-model" {
			ws := dialSocket(t, base, "remote-key", "raw-session-remote")
			sendTurn(t, ws, []byte(`{"type":"response.create","model":"socket-model","input":[{"role":"user","content":"synthetic-private-prompt"}]}`))
		} else {
			body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"synthetic-private-prompt"}],"service_tier":"fast","stream":%t}`, model, model == "sse-model")
			request(t, base, "/v1/chat/completions", "remote-key", body, 200, headers)
		}
		r := awaitRecords(t, traffic, before+1)[0]
		if r.Status != "success" || r.Model != model || r.Attempts != 2 || r.Failovers != 1 || len(r.RouteAttempts) != 2 || r.ThreadKey != telemetry.HashThreadKey("raw-session-remote") {
			t.Fatalf("wrong failover or attribution: %+v", r)
		}
		a, b := r.RouteAttempts[0], r.RouteAttempts[1]
		if a.Status != "failed" || a.HTTPStatus != 503 || a.Reason != "upstream" || a.Upstream != "pool" || a.InputTokens != nil || b.Status != "success" || b.HTTPStatus != 200 || b.Reason != "none" || b.Upstream != "pool" || b.Transport != "http" {
			t.Fatalf("wrong attempts: %+v", r.RouteAttempts)
		}
		if model != "socket-model" {
			d := traffic.LookupServiceTier("raw-session-remote", 0)
			if r.Device != "laptop-1" || d == nil || d.Model != model || d.Requested != "priority" || d.Effective != "priority" || d.MetadataStatus != "matched" || b.InputTokens == nil || *b.InputTokens != 8 || b.OutputTokens == nil || *b.OutputTokens != 3 {
				t.Fatalf("wrong tier, device or usage: %+v %+v", d, r)
			}
		}
		if active, _, _, _ := cooldowns.Active(model); active {
			t.Fatal("successful failover caused a gateway cooldown")
		}
	}
	_, _, ledger := pm.Snapshot()
	if c := ledger.Clients["remote"]; c.Requests != 3 || c.Active != 0 || c.ReservedTokens != 0 {
		t.Fatalf("retried requests charged more than once: %+v", c)
	}
	ciHeaders := http.Header{"X-Conduit-Device": {"untrusted"}, "X-Loom-Thread-Id": {"raw-session-ci"}, "X-Conduit-Session": {"raw-session-ci"}, "Session_id": {"raw-session-ci"}}
	ciBody := `{"model":"ci-model","messages":[{"role":"user","content":"fixture"}],"max_tokens":999,"service_tier":"priority"}`
	request(t, base, "/v1/messages?beta=true", "ci-key", ciBody, 200, ciHeaders)
	if r := traffic.Records()[0]; r.Client != "ci" || r.Device != "" || r.ThreadKey != "" || r.Attempts != 1 || traffic.LookupServiceTier("raw-session-ci", 0) != nil {
		t.Fatalf("CI supplied attribution: %+v", r)
	}
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages/count_tokens", "/v1/messages?beta=true&extra=1"} {
		request(t, base, path, "ci-key", ciBody, 404)
	}
	request(t, base, "/v1/models", "ci-key", "", 404)
	request(t, base, "/v1/messages", "ci-key", `{"model":"json-model","messages":[]}`, 403)
	request(t, base, "/v1/messages", "ci-key", `{"model":"ci-model","provider":"other"}`, 403)
	_, _, ledger = pm.Snapshot()
	if ledger.Clients["ci"].Requests != 1 {
		t.Fatal("denied CI request admitted")
	}
	data := request(t, base, "/v1/chat/completions", "remote-key", `{"model":"error-model","messages":[]}`, 502)
	if r := traffic.Records()[0]; r.Attempts != 1 || r.Status != "failed" || len(r.RouteAttempts) != 1 || r.RouteAttempts[0].Status != "failed" || bytes.Contains(data, []byte("secret-provider-marker")) {
		t.Fatalf("provider error inside a 200 response was replayed or exposed: %+v", r)
	}
	for _, model := range []string{"ambiguous-model", "ambiguous-stream", "empty-stream"} {
		body := fmt.Sprintf(`{"model":%q,"messages":[],"stream":%t}`, model, model != "ambiguous-model")
		data := request(t, base, "/v1/chat/completions", "remote-key", body, 502)
		if model != "empty-stream" && !bytes.Contains(data, []byte(`"retry_after_secs":48`)) {
			t.Fatalf("lost explicit 502 delay: %s", data)
		}
		if r := traffic.Records()[0]; r.Attempts != 1 || r.Failovers != 0 || r.Status != "failed" || !bytes.Contains(data, []byte("Check for completed work")) || bytes.Contains(data, []byte("secret-provider-marker")) {
			t.Fatalf("ambiguous request replayed or misreported: %+v %s", r, data)
		}
	}
	request(t, base, "/v1/chat/completions", "remote-key", `{"model":"pinned-model","messages":[]}`, 429)
	if r := traffic.Records()[0]; r.Attempts != 2 || r.Failovers != 1 || r.Status != "failed" {
		t.Fatalf("unexpected pinned failure: %+v", r)
	}
	const quota = `{"model":"quota-model","messages":[]}`
	for range 2 {
		data := request(t, base, "/v1/chat/completions", "remote-key", quota, 429)
		if !bytes.Contains(data, []byte(`"retry_after_secs":54`)) {
			t.Fatalf("lost the provider's delay: %s", data)
		}
	}
	if r := traffic.Records()[0]; r.Reason != "cooldown" || r.Attempts != 0 || len(r.RouteAttempts) != 0 {
		t.Fatalf("cooldown reached the engine: %+v", r)
	}
	ws := dialSocket(t, base, "remote-key", "raw-session-remote")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"quota-model","input":[]}`)); err != nil {
		t.Fatal(err)
	}
	_, event, err := ws.Read(ctx)
	if err != nil || !bytes.Contains(event, []byte("cooldown")) || !bytes.Contains(event, []byte(`"Retry-After":"54"`)) || !bytes.Contains(event, []byte(`"retry_after_secs":54`)) || bytes.Contains(event, []byte("secret-provider-marker")) {
		t.Fatalf("socket cooldown: %s %v", event, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls["empty-stream"] != 1 || f.calls["ambiguous-model"] != 1 || f.calls["ambiguous-stream"] != 1 || f.calls["quota-model"] != 2 || f.calls["ci-model"] != 1 || f.calls["pinned-model"] != 2 {
		t.Fatalf("unexpected provider calls: %+v", f.calls)
	}
}
