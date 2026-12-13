package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

type discardResponseWriter struct {
	hdr    http.Header
	status int
	bytes  int64
}

func (d *discardResponseWriter) Header() http.Header        { return d.hdr }
func (d *discardResponseWriter) WriteHeader(statusCode int) { d.status = statusCode }
func (d *discardResponseWriter) Write(p []byte) (int, error) {
	d.bytes += int64(len(p))
	return len(p), nil
}
func (d *discardResponseWriter) Flush() {}

func buildSampleSSEStream(events int) []byte {
	var b bytes.Buffer
	for i := 0; i < events; i++ {
		fmt.Fprintf(&b, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"token-%04d \"}\n\n", i)
	}
	b.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_bench\",\"service_tier\":\"priority\",\"usage\":{\"input_tokens\":4200,\"output_tokens\":850,\"input_tokens_details\":{\"cached_tokens\":3100}}}}\n\n")
	b.WriteString("data: [DONE]\n\n")
	return b.Bytes()
}

func buildSampleJSONResponse(sizeBytes int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"id":"chatcmpl-bench","object":"chat.completion","model":"gpt-6.2-sol","service_tier":"priority","choices":[{"index":0,"message":{"role":"assistant","content":"`)
	pad := max(64, sizeBytes-256)
	b.WriteString(strings.Repeat("The quick brown fox jumps over the lazy dog. ", pad/45+1)[:pad])
	b.WriteString(`"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8192,"completion_tokens":1024,"prompt_tokens_details":{"cached_tokens":6000}}}`)
	return b.Bytes()
}

func buildSampleRequestBody(model string, sizeBytes int) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"model":%q,"service_tier":"priority","stream":true,"max_output_tokens":2048,"input":[{"role":"user","content":"`, model)
	pad := max(64, sizeBytes-200)
	b.WriteString(strings.Repeat("Context line for benchmark request payload. ", pad/44+1)[:pad])
	b.WriteString(`"}]}`)
	return b.Bytes()
}

type staticRoundTripper struct {
	contentType string
	payload     []byte
}

func (s *staticRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_, _ = io.Copy(io.Discard, req.Body)
		_ = req.Body.Close()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {s.contentType}},
		Body:       io.NopCloser(bytes.NewReader(s.payload)),
		Request:    req,
	}, nil
}

func BenchmarkStreamBodyWithUsage(b *testing.B) {
	payload := buildSampleSSEStream(250)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	w := &discardResponseWriter{hdr: make(http.Header)}
	var reader bytes.Reader
	cancel := func() {}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader.Reset(payload)
		var usage telemetry.TokenUsage
		var tier string
		upAborted, clientClosed := streamBodyWithUsage(w, &reader, &usage, &tier, 15*time.Minute, cancel)
		if upAborted || clientClosed || usage.InputTokens == nil || *usage.InputTokens != 4200 || tier != "priority" {
			b.Fatalf("unexpected result: up=%v cl=%v usage=%+v tier=%q", upAborted, clientClosed, usage, tier)
		}
	}
}

func BenchmarkEmbeddedSafeSSEStream250(b *testing.B) {
	payload := buildSampleSSEStream(250)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	w := &discardResponseWriter{hdr: make(http.Header)}
	var reader bytes.Reader
	cancel := func() {}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader.Reset(payload)
		var usage telemetry.TokenUsage
		var tier string
		src := safeEventStream(&reader, "responses")
		src.passthrough = false
		upAborted, clientClosed := streamBodyWithUsage(w, src, &usage, &tier, 15*time.Minute, cancel)
		if upAborted || clientClosed || !src.result.complete || usage.InputTokens == nil || *usage.InputTokens != 4200 || tier != "priority" {
			b.Fatalf("unexpected result: up=%v cl=%v res=%+v usage=%+v tier=%q", upAborted, clientClosed, src.result, usage, tier)
		}
	}
}

func BenchmarkExternalSafeSSEStream250(b *testing.B) {
	payload := buildSampleSSEStream(250)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	w := &discardResponseWriter{hdr: make(http.Header)}
	var reader bytes.Reader
	cancel := func() {}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader.Reset(payload)
		var usage telemetry.TokenUsage
		var tier string
		src := safeEventStream(&reader, "responses")
		src.passthrough = true
		upAborted, clientClosed := streamBodyWithUsage(w, src, &usage, &tier, 15*time.Minute, cancel)
		if upAborted || clientClosed || usage.InputTokens == nil || *usage.InputTokens != 4200 || tier != "priority" {
			b.Fatalf("unexpected result: up=%v cl=%v usage=%+v tier=%q", upAborted, clientClosed, usage, tier)
		}
	}
}

func BenchmarkEmbeddedRequest64KB(b *testing.B) {
	raw := buildSampleRequestBody("gpt-6.2-sol", 64*1024)
	allowed := []string{"gpt-6.2-sol", "gpt-6-luna", "gemini-4-neon"}
	cl := &policy.Client{
		Name:          "personal",
		AllowedModels: &allowed,
		Credits:       "preserve",
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, turn, err := embeddedRequest(raw, "gpt-6.2-sol", "responses", cl, false)
		if err != nil || turn == nil || turn.Model != "gpt-6.2-sol" || turn.Tier != "priority" || len(out) == 0 {
			b.Fatalf("embeddedRequest failed: err=%v turn=%+v len=%d", err, turn, len(out))
		}
	}
}

func BenchmarkCopyJSONWithUsage(b *testing.B) {
	payload := buildSampleJSONResponse(64 * 1024)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	w := &discardResponseWriter{hdr: make(http.Header)}
	var reader bytes.Reader
	cancel := func() {}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader.Reset(payload)
		var usage telemetry.TokenUsage
		var tier string
		upAborted, clientClosed := copyJSONWithUsage(w, &reader, &usage, &tier, 15*time.Minute, cancel, nil)
		if upAborted || clientClosed || usage.InputTokens == nil || *usage.InputTokens != 8192 || tier != "priority" {
			b.Fatalf("unexpected result: up=%v cl=%v usage=%+v tier=%q", upAborted, clientClosed, usage, tier)
		}
	}
}

func newBenchGateway(b *testing.B, ssePayload []byte) *Server {
	b.Helper()
	stateDir := b.TempDir()
	allowed := []string{"gpt-6.2-sol", "gpt-6-luna", "gemini-4-neon"}
	fc := &config.FileConfig{
		Version:  1,
		StateDir: stateDir,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{
				Addr:        "127.0.0.1:8317",
				RequireAuth: true,
				CORS: config.CORSFileConfig{
					AllowedOrigins: []string{"http://localhost:3000"},
				},
			},
		},
		Timeouts: config.TimeoutsConfig{
			StreamIdle: config.Duration{Duration: 15 * time.Minute},
		},
		Resources: config.ResourcesConfig{
			MaxConcurrent:       64,
			InteractiveReserved: 8,
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316", APIKey: "up-key"},
		},
		Routes: []config.RouteRule{
			{Match: []string{"*"}, Upstream: "cliproxy"},
		},
		Clients: map[string]config.ClientConfig{
			"personal": {
				Key:                  "personal-bench-key-001",
				Interactive:          true,
				AllowWebSockets:      true,
				AllowDeviceHeader:    true,
				AllowThreadHeader:    true,
				AllowedModels:        &allowed,
				ForbidModelSubstring: []string{"claude-legacy", "deprecated"},
				ProviderPins:         map[string]string{"gpt-*": "pool-codex/"},
				Credits:              "preserve",
				MaxConcurrent:        64,
				RequestsPerDay:       10_000_000,
				TokensPerDay:         10_000_000_000,
				MaxOutputTokens:      4096,
			},
			"app": {
				Key:                  "app-bench-key-002",
				Interactive:          false,
				AllowedModels:        &allowed,
				ForbidModelSubstring: []string{"claude"},
				Credits:              "preserve",
				MaxConcurrent:        32,
				RequestsPerDay:       10_000_000,
				TokensPerDay:         10_000_000_000,
				MaxOutputTokens:      2048,
			},
		},
	}
	fc.ApplyDefaults()

	upClient := &http.Client{
		Transport: &staticRoundTripper{
			contentType: "text/event-stream",
			payload:     ssePayload,
		},
	}
	rtr, err := router.New(context.Background(), fc, upClient)
	if err != nil {
		b.Fatal(err)
	}
	mgr, err := policy.NewManager(context.Background(), fc, nil)
	if err != nil {
		b.Fatal(err)
	}
	tel := telemetry.NewStore(stateDir)
	// Pre-fill telemetry to steady-state 500 records so persistence reflects real steady-state cost.
	inTok, outTok := int64(1200), int64(300)
	for i := 0; i < telemetry.MaxTrafficRecords; i++ {
		tel.RecordRequest(telemetry.RequestRecord{
			StartedAt:    "2026-12-11T10:00:00Z",
			CompletedAt:  "2026-12-11T10:00:01Z",
			LatencyMs:    120,
			Client:       "personal",
			Method:       http.MethodPost,
			Route:        "/v1/responses",
			Transport:    "http",
			Upstream:     "cliproxy",
			Model:        "gpt-6.2-sol",
			Status:       "success",
			HTTPStatus:   200,
			Reason:       "none",
			Attempts:     1,
			InputTokens:  &inTok,
			OutputTokens: &outTok,
		})
	}

	// Build a realistic 40-account pool controller backed by mock management API.
	now := time.Now()
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			var files []string
			for i := 0; i < 40; i++ {
				prov := []string{"claude", "codex", "antigravity", "xai"}[i%4]
				files = append(files, fmt.Sprintf(`{"name":"%s-%02d.json","auth_index":"%d","provider":"%s","email":"u%02d@example.test"}`, prov, i, i, prov, i))
			}
			_, _ = io.WriteString(w, `{"files":[`+strings.Join(files, ",")+`]}`)
		case "/v8/management/credentials/models":
			q := r.URL.Query().Get("name")
			switch {
			case strings.HasPrefix(q, "codex-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gpt-6.2-sol"},{"id":"gpt-6-luna"},{"id":"gpt-5.4"},{"id":"gpt-5.3-codex"},{"id":"o4-mini"},{"id":"gpt-5-mini"},{"id":"gpt-5-nano"},{"id":"gpt-5.2"}]}`)
			case strings.HasPrefix(q, "claude-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"claude-opus-4-6"},{"id":"claude-sonnet-4-6"},{"id":"claude-haiku-4-5"},{"id":"claude-opus-4-5"},{"id":"claude-sonnet-4-5"},{"id":"claude-3-7-sonnet"},{"id":"claude-3-5-sonnet"},{"id":"claude-3-5-haiku"}]}`)
			case strings.HasPrefix(q, "antigravity-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gemini-4-neon"},{"id":"gemini-4-flash"},{"id":"gemini-3-pro"},{"id":"gemini-3-flash"},{"id":"gemini-2.5-pro"},{"id":"gemini-2.5-flash"},{"id":"gemini-2.5-lite"},{"id":"gemini-2.0-flash"}]}`)
			default:
				_, _ = io.WriteString(w, `{"models":[{"id":"grok-4"},{"id":"grok-4-fast"},{"id":"grok-3"},{"id":"grok-3-mini"},{"id":"grok-code-fast"},{"id":"grok-2"},{"id":"grok-2-vision"},{"id":"grok-2-mini"}]}`)
			}
		case "/v8/management/requests/api-call":
			resetUnix := now.Add(48 * time.Hour).Unix()
			sessUnix := now.Add(3 * time.Hour).Unix()
			_, _ = fmt.Fprintf(w, `{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":25,"reset_at":%d,"limit_window_seconds":18000},"secondary_window":{"used_percent":35,"reset_at":%d,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":40},"five_hour":{"utilization":25,"resets_at":%q},"seven_day":{"utilization":35,"resets_at":%q},"extra_usage":{"is_enabled":false}}}`,
				sessUnix, resetUnix, now.Add(3*time.Hour).UTC().Format(time.RFC3339), now.Add(48*time.Hour).UTC().Format(time.RFC3339))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	b.Cleanup(mgmtSrv.Close)

	mgmt := pool.NewManagementClient(mgmtSrv.URL, "mgmt-key", mgmtSrv.Client())
	ps := pool.DefaultPolicySettings()
	ps.DryRun = true
	poolCtrl := pool.NewController(mgmt, ps, "", false, nil, nil)
	if err := poolCtrl.RunPass(context.Background(), true); err != nil {
		b.Fatal(err)
	}

	srv, err := NewGateway(GatewayOptions{
		Config:         fc,
		Router:         rtr,
		Policies:       mgr,
		Cooldowns:      NewCooldownTracker(nil),
		Telemetry:      tel,
		Pool:           poolCtrl,
		AllowedOrigins: fc.Listeners.Local.CORS.AllowedOrigins,
		RequireAuth:    true,
	})
	if err != nil {
		b.Fatal(err)
	}
	return srv
}

func BenchmarkGatewaySSERequest(b *testing.B) {
	ssePayload := buildSampleSSEStream(100)
	reqBody := buildSampleRequestBody("gpt-6.2-sol", 16*1024)
	srv := newBenchGateway(b, ssePayload)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
		req.ContentLength = int64(len(reqBody))
		req.Header.Set("Authorization", "Bearer personal-bench-key-001")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("X-Conduit-Session", "sess-bench-42")
		req.Header.Set("X-Conduit-Device", "macbook-pro")
		req.Header.Set("X-Loom-Thread-Id", "thread-bench-001")
		w := &discardResponseWriter{hdr: make(http.Header)}
		srv.ServeHTTP(w, req)
		if w.status != http.StatusOK {
			b.Fatalf("unexpected status %d", w.status)
		}
	}
}

func BenchmarkGatewayConcurrentSSERequests(b *testing.B) {
	ssePayload := buildSampleSSEStream(100)
	reqBody := buildSampleRequestBody("gpt-6.2-sol", 16*1024)
	srv := newBenchGateway(b, ssePayload)

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
			req.ContentLength = int64(len(reqBody))
			req.Header.Set("Authorization", "Bearer personal-bench-key-001")
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://localhost:3000")
			req.Header.Set("X-Conduit-Session", "sess-bench-42")
			req.Header.Set("X-Conduit-Device", "macbook-pro")
			req.Header.Set("X-Loom-Thread-Id", "thread-bench-001")
			w := &discardResponseWriter{hdr: make(http.Header)}
			srv.ServeHTTP(w, req)
			if w.status != http.StatusOK {
				b.Fatalf("unexpected status %d", w.status)
			}
		}
	})
}
