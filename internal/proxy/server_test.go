package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

func TestAccessLogUsesRegisteredRoute(t *testing.T) {
	var logs bytes.Buffer
	srv, err := NewServer(config.Config{
		ListenAddr:  "127.0.0.1:8317",
		UpstreamURL: "http://127.0.0.1:11434/v1",
	}, nil, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method, path           string
		status                 int
		methodLabel, pathLabel string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, "GET", "/healthz"},
		{http.MethodGet, "/sample-missing-route", http.StatusNotFound, "GET", "unmatched"},
		{"sample-method", "/healthz", http.StatusMethodNotAllowed, "other", "unmatched"},
	} {
		logs.Reset()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(tc.method, "http://localhost"+tc.path+"?note=sample-query-value", nil))
		if rec.Code != tc.status {
			t.Fatalf("response status = %d, want %d", rec.Code, tc.status)
		}
		var entry struct{ Method, Path string }
		if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Method != tc.methodLabel || entry.Path != tc.pathLabel {
			t.Errorf("access log should classify request as %s %s", tc.methodLabel, tc.pathLabel)
		}
		if strings.Contains(logs.String(), "sample-") {
			t.Error("access log contains request-specific text")
		}
	}
}

func TestCORSPreflightAndPrivateNetworkAccess(t *testing.T) {
	srv, err := NewServer(config.Config{
		ListenAddr:     "127.0.0.1:8317",
		UpstreamURL:    "http://127.0.0.1:11434/v1",
		AllowedOrigins: []string{"https://app.example.com", "http://localhost:3000"},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Allowed origin with Chrome Private Network Access header
	req := httptest.NewRequest(http.MethodOptions, "/v1/responses", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type, X-Conduit-Session")
	req.Header.Set("Access-Control-Request-Private-Network", "true")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 preflight, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Fatalf("allow origin = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("allow PNA = %q, want true", got)
	}

	// Disallowed origin refused cleanly on preflight
	badReq := httptest.NewRequest(http.MethodOptions, "/v1/responses", nil)
	badReq.Header.Set("Origin", "https://evil.example.com")
	badReq.Header.Set("Access-Control-Request-Method", "POST")
	badRec := httptest.NewRecorder()
	srv.ServeHTTP(badRec, badReq)

	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed origin, got %d", badRec.Code)
	}
	if got := badRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unlisted origin received ACAO header: %q", got)
	}
}

func TestStreamingModelsAuthCooldownAndZeroBodyLogging(t *testing.T) {
	var upstreamHits atomic.Int32
	var receivedSession atomic.Value

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"qwen2.5-coder:14b","owned_by":"ollama"},{"id":"gpt-5.4","owned_by":"gateway"}]}`)
		case "/v1/responses":
			if s := r.Header.Get("X-Conduit-Session"); s != "" {
				receivedSession.Store(s)
			}
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "trigger-429") {
				upstreamHits.Add(1)
				w.Header().Set("Retry-After", "45")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"rate limit hit"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello \"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Conduit\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	srv, err := NewServer(config.Config{
		ListenAddr:      "127.0.0.1:8317",
		UpstreamURL:     upstream.URL + "/v1",
		UpstreamAPIKey:  "upstream-secret-token-xyz",
		ClientAPIKey:    "local-client-key-987",
		AllowedOrigins:  config.DefaultAllowedOrigins,
		StaticModels:    []string{"local-default"},
		DefaultCooldown: 30 * time.Second,
		RequestTimeout:  10 * time.Second,
	}, upstream.Client(), logger)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Health endpoint works without auth and leaks no keys
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "987") {
		t.Fatalf("healthz = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Auth enforcement
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}

	// 3. Model discovery merges upstream + static models
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer local-client-key-987")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("models = %d body=%s", rec.Code, rec.Body.String())
	}
	var modelsResp struct {
		Data []modelEntry `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &modelsResp); err != nil || len(modelsResp.Data) != 3 {
		t.Fatalf("unexpected models: %+v err=%v", modelsResp, err)
	}

	// 4. Streaming SSE passthrough on /v1/responses + session affinity
	secretPrompt := "SECRET_PROMPT_MUST_NOT_APPEAR_IN_LOGS"
	req = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","stream":true,"input":"`+secretPrompt+`"}`))
	req.Header.Set("Authorization", "Bearer local-client-key-987")
	req.Header.Set("X-Conduit-Session", "sess-conduit-42")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello ") || !strings.Contains(rec.Body.String(), "Conduit") {
		t.Fatalf("responses stream = %d body=%s", rec.Code, rec.Body.String())
	}
	if got, _ := receivedSession.Load().(string); got != "sess-conduit-42" {
		t.Fatalf("session affinity header not forwarded: %q", got)
	}

	// 5. Streaming SSE passthrough on /v1/chat/completions
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"qwen2.5-coder:14b","stream":true}`))
	req.Header.Set("Authorization", "Bearer local-client-key-987")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "[DONE]") {
		t.Fatalf("chat completions stream = %d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Structured 429 cooldown with zero silent fallback
	req1 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"cool-model","input":"trigger-429"}`))
	req1.Header.Set("Authorization", "Bearer local-client-key-987")
	rec1 := httptest.NewRecorder()
	srv.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusTooManyRequests || rec1.Header().Get("Retry-After") != "45" || rec1.Header().Get("X-Conduit-Cooldown-Until") == "" {
		t.Fatalf("first 429 = %d retry=%q until=%q", rec1.Code, rec1.Header().Get("Retry-After"), rec1.Header().Get("X-Conduit-Cooldown-Until"))
	}

	// Immediate retry for same model is short-circuited by cooldown tracker (upstreamHits remains 1)
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"cool-model","input":"trigger-429"}`))
	req2.Header.Set("Authorization", "Bearer local-client-key-987")
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusTooManyRequests || upstreamHits.Load() != 1 || !strings.Contains(rec2.Body.String(), "cool-model is cooling down after a rate limit (HTTP 429). Try again in 45s.") {
		t.Fatalf("second 429 = %d hits=%d body=%s", rec2.Code, upstreamHits.Load(), rec2.Body.String())
	}

	// 7. Zero prompt/secret logging guarantee
	logs := logBuf.String()
	for _, sensitive := range []string{secretPrompt, "local-client-key-987", "upstream-secret-token-xyz", "sess-conduit-42"} {
		if strings.Contains(logs, sensitive) {
			t.Fatalf("sensitive string %q leaked into logs:\n%s", sensitive, logs)
		}
	}
}

func TestOriginPolicyBeforeDispatch(t *testing.T) {
	const editor = "http://localhost:3000"
	for _, tc := range []struct {
		name   string
		origin string
		allow  bool
	}{
		{"configured editor", editor, true},
		{"native client", "", true},
		{"unlisted origin", "https://unlisted.invalid", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			NewCORSConfig([]string{editor}).Wrap(next).ServeHTTP(rec, req)
			if called != tc.allow {
				t.Fatalf("handler called = %v, want %v", called, tc.allow)
			}
			if !tc.allow && (rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "") {
				t.Fatalf("unlisted origin got status %d and allow-origin %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
			}
		})
	}
}

func TestAnthropicModelDiscoveryWithProxyCredentials(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("anthropic-version") != "2023-06-01" || r.Header.Get("X-API-Key") != "fixture-upstream" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
	}))
	defer upstream.Close()
	srv, err := NewServer(config.Config{
		ListenAddr: "127.0.0.1:0", UpstreamURL: upstream.URL + "/v1",
		AllowedOrigins: config.DefaultAllowedOrigins, ClientAPIKey: "fixture-client", UpstreamAPIKey: "fixture-upstream",
	}, upstream.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("X-API-Key", "fixture-client")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var catalog struct{ Data []modelEntry }
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(catalog.Data) != 1 || catalog.Data[0].ID != "fixture-model" {
		t.Fatalf("model discovery = %d %s", rec.Code, rec.Body.String())
	}
}

func TestModelDiscoveryDistinguishesAnEmptyCatalogFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		body       string
		status     int
		stop       bool
		configured []string
		want       int
	}{
		{name: "empty list", status: 200, body: `{"data":[]}`, want: 200},
		{name: "empty alternative list", status: 200, body: `{"models":[]}`, want: 200},
		{name: "upstream unavailable", stop: true, want: 502},
		{name: "upstream rejected connection settings", status: 401, want: 502},
		{name: "invalid response", status: 200, body: "<html>", want: 502},
		{name: "missing catalog", status: 200, body: `{"message":"unexpected"}`, want: 502},
		{name: "configured fallback", status: 503, configured: []string{"manual-model"}, want: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			if tc.stop {
				upstream.Close()
			}
			srv, err := NewServer(config.Config{
				ListenAddr: "127.0.0.1:0", UpstreamURL: upstream.URL, StaticModels: tc.configured,
			}, upstream.Client(), nil)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/v1/models", nil))
			if rec.Code != tc.want {
				t.Fatalf("model discovery = %d %s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
			var result struct {
				Data  []modelEntry
				Error struct{ Message string }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if tc.want == 200 && (result.Data == nil || len(result.Data) != len(tc.configured)) {
				t.Fatalf("catalog = %s", rec.Body.String())
			}
			if len(tc.configured) != 0 && result.Data[0].ID != tc.configured[0] {
				t.Fatalf("missing configured model in %s", rec.Body.String())
			}
			if tc.want != 200 && result.Error.Message == "" {
				t.Fatalf("missing discovery error in %s", rec.Body.String())
			}
		})
	}
}

func TestInterruptedUpstreamStreamReachesClientAsReadError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, "data: first\n\n")
	}))
	defer upstream.Close()
	var logs bytes.Buffer
	srv, err := NewServer(config.Config{
		ListenAddr: "127.0.0.1:0", UpstreamURL: upstream.URL,
	}, upstream.Client(), slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(srv)
	defer gateway.Close()
	req, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/chat/completions?note=sample-query",
		strings.NewReader(`{"model":"sample-model","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Conduit-Session", "sample-session")
	resp, err := gateway.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if string(body) != "data: first\n\n" || err == nil {
		t.Fatalf("interrupted stream read %q, err %v", body, err)
	}
	gateway.Close() // Wait for the handler before inspecting its log.
	var entry struct {
		Path, Session string
		Status        int
		Aborted       bool
	}
	decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	var outcome struct{ Msg, Code string }
	if err := decoder.Decode(&outcome); err != nil || outcome.Msg != "proxy_outcome" || outcome.Code != "upstream_interrupted" {
		t.Fatalf("unexpected interruption diagnostic: %+v, %v", outcome, err)
	}
	if err := decoder.Decode(&entry); err != nil {
		t.Fatalf("reading the interrupted request's access log: %v", err)
	}
	if !entry.Aborted || entry.Status != resp.StatusCode || entry.Path != "/v1/chat/completions" || entry.Session != "ffdff1e1" {
		t.Error("access log should identify the aborted request, registered route and hashed session")
	}
	if strings.Contains(logs.String(), "sample-") {
		t.Error("interrupted request log contains request-specific text")
	}
}

func TestUpstreamRedirectsStayOnConfiguredOrigin(t *testing.T) {
	cfg := config.Config{ListenAddr: "127.0.0.1:8317", UpstreamURL: "https://provider.example/v1"}
	server, err := NewServer(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if server.client.CheckRedirect == nil {
		t.Fatal("no upstream origin policy installed")
	}
	start := httptest.NewRequest(http.MethodGet, cfg.UpstreamURL+"/models", nil)
	for _, tc := range []struct {
		target string
		allow  bool
	}{
		{"https://PROVIDER.example:443/catalog", true},
		{"https://provider.example:8443/catalog", false},
		{"http://provider.example/catalog", false},
		{"https://other.example/catalog", false},
		{"https://unconfigured@provider.example/catalog", false},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		if err := server.client.CheckRedirect(req, []*http.Request{start}); (err == nil) != tc.allow {
			t.Errorf("redirect policy for %s: %v", tc.target, err)
		}
	}
}

func TestModelDiscoveryPreservesConfiguredBasicAuthOnRelativeRedirect(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "fixture-user" || password != "fixture-password" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			http.Redirect(w, r, "/v1/models/", http.StatusTemporaryRedirect)
		case "/v1/models/":
			_, _ = io.WriteString(w, `{"data":[{"id":"fixture-model"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	base, err := url.Parse(upstream.URL + "/v1")
	if err != nil {
		t.Fatal(err)
	}
	base.User = url.UserPassword("fixture-user", "fixture-password")
	srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: base.String()}, upstream.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/v1/models", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fixture-model") {
		t.Fatalf("redirected discovery returned HTTP %d, body %s", rec.Code, rec.Body.String())
	}

	start := httptest.NewRequest(http.MethodGet, base.String()+"/models", nil)
	for _, changedUser := range []*url.Userinfo{
		url.UserPassword("different-user", "fixture-password"),
		url.UserPassword("fixture-user", "different-password"),
	} {
		redirect := start.Clone(t.Context())
		redirect.URL.User = changedUser
		if srv.client.CheckRedirect(redirect, []*http.Request{start}) == nil {
			t.Error("redirect accepted changed user information")
		}
	}
}

func TestStreamBodyWithUsageLongSSELineExceedingBuffer(t *testing.T) {
	largeDelta := strings.Repeat("x", 32*1024)
	stream := "data: {\"type\":\"response.completed\",\"payload\":\"" + largeDelta + "\",\"response\":{\"service_tier\":\"priority\",\"usage\":{\"input_tokens\":777,\"output_tokens\":88}}}\n\n"
	rec := httptest.NewRecorder()
	var usage telemetry.TokenUsage
	var tier string
	upAborted, clientClosed := streamBodyWithUsage(rec, strings.NewReader(stream), &usage, &tier, time.Second, func() {})
	if upAborted || clientClosed {
		t.Fatalf("unexpected abort: up=%v client=%v", upAborted, clientClosed)
	}
	if rec.Body.String() != stream {
		t.Fatalf("forwarded bytes mismatch: got len=%d want len=%d", rec.Body.Len(), len(stream))
	}
	if usage.InputTokens == nil || *usage.InputTokens != 777 || usage.OutputTokens == nil || *usage.OutputTokens != 88 || tier != "priority" {
		t.Fatalf("unexpected usage=%+v tier=%q", usage, tier)
	}
}

func TestOriginPolicyRequiresSingleOrigin(t *testing.T) {
	const origin = "http://localhost:3000"
	req := httptest.NewRequest(http.MethodOptions, "/v1/responses", nil)
	req.Header.Add("Origin", origin)
	req.Header.Add("Origin", "http://localhost:3001")
	rec := httptest.NewRecorder()
	NewCORSConfig([]string{origin}).Wrap(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 403 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("accepted ambiguous browser origin")
	}
}

func TestOversizedRequestStoppedBeforeDispatch(t *testing.T) {
	srv, err := NewServer(config.Config{
		ListenAddr: "127.0.0.1:8317", UpstreamURL: "http://127.0.0.1:11434/v1", MaxBodyBytes: 1024,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, length := range []int64{-1, 1025} {
		body := bytes.NewReader(make([]byte, 1025))
		req := httptest.NewRequest("POST", "http://localhost/v1/responses", body)
		req.ContentLength = length
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge || (length > 0 && body.Len() != 1025) {
			t.Fatalf("length %d: code=%d unread=%d", length, rec.Code, body.Len())
		}
	}
}

func TestInferenceRedirectStopsAfterOneDispatch(t *testing.T) {
	for _, code := range []int{301, 302, 303, 307, 308} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					http.Redirect(w, r, "/other", code)
				}
			}))
			defer up.Close()
			srv, err := NewServer(config.Config{ListenAddr: "127.0.0.1:0", UpstreamURL: up.URL + "/v1"}, up.Client(), nil)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/v1beta/models/gemini-fixture:generateContent", strings.NewReader(`{"contents":[]}`)))
			if calls.Load() != 1 || w.Code != 502 || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "Check for completed work") {
				t.Fatalf("redirect yielded %d requests and HTTP %d, want one request and an ambiguous failure", calls.Load(), w.Code)
			}
		})
	}
}
