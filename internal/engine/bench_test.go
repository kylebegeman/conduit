package engine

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

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func buildBenchPayload64KB(model, tier string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"model":%q,"stream":true,"max_output_tokens":2048`, model)
	if tier != "" {
		fmt.Fprintf(&b, `,"service_tier":%q`, tier)
	}
	b.WriteString(`,"input":[`)
	chunk := strings.Repeat("Structured multi-turn coding prompt payload for embedded engine benchmark. ", 14)
	for i := 0; i < 60; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		fmt.Fprintf(&b, `{"role":%q,"content":%q}`, role, chunk)
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

func buildBenchResponse64KB() []byte {
	var b bytes.Buffer
	b.WriteString(`{"id":"resp_bench","status":"completed","model":"gpt-6.2-sol","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"`)
	b.WriteString(strings.Repeat("Generated code and explanation output text for embedded response validation. ", 850))
	b.WriteString(`"}]}],"usage":{"input_tokens":8192,"output_tokens":1024}}`)
	return b.Bytes()
}

func newBenchEngine64(b *testing.B) (*Engine, []pluginapi.SchedulerAuthCandidate, *auth.Auth) {
	b.Helper()
	now := time.Now()
	provs := []string{"claude", "codex", "antigravity", "xai"}
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			var files []string
			for i := 0; i < 64; i++ {
				prov := provs[i%4]
				files = append(files, fmt.Sprintf(`{"name":"%s-%02d.json","auth_index":"idx-%02d","provider":"%s","email":"u%02d@example.test"}`, prov, i, i, prov, i))
			}
			_, _ = io.WriteString(w, `{"files":[`+strings.Join(files, ",")+`]}`)
		case "/v8/management/credentials/models":
			q := r.URL.Query().Get("name")
			switch {
			case strings.HasPrefix(q, "codex-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gpt-6.2-sol"},{"id":"gpt-6-astra"},{"id":"gpt-6-luna"},{"id":"gpt-5.4"}]}`)
			case strings.HasPrefix(q, "claude-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"claude-opus-4-6"},{"id":"claude-sonnet-4-6"},{"id":"claude-haiku-4-5"}]}`)
			case strings.HasPrefix(q, "antigravity-"):
				_, _ = io.WriteString(w, `{"models":[{"id":"gemini-4-neon"},{"id":"gemini-4-flash"}]}`)
			default:
				_, _ = io.WriteString(w, `{"models":[{"id":"grok-4"},{"id":"grok-4-fast"}]}`)
			}
		case "/v8/management/requests/api-call":
			resetUnix := now.Add(48 * time.Hour).Unix()
			sessUnix := now.Add(3 * time.Hour).Unix()
			_, _ = fmt.Fprintf(w, `{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":25,"reset_at":%d,"limit_window_seconds":18000},"secondary_window":{"used_percent":35,"reset_at":%d,"limit_window_seconds":604800}},"credits":{"has_credits":true,"balance":40},"five_hour":{"utilization":25,"resets_at":%q},"seven_day":{"utilization":35,"resets_at":%q},"extra_usage":{"is_enabled":false},"models":{"gemini-4-neon":{"quotaInfo":{"remainingFraction":0.6,"resetTime":%q}},"gemini-4-flash":{"quotaInfo":{"remainingFraction":0.8,"resetTime":%q}}},"remaining_quota":70,"quota_reset_at":%d}}`,
				sessUnix, resetUnix,
				now.Add(3*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				now.Add(48*time.Hour).UTC().Format(time.RFC3339),
				resetUnix)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	b.Cleanup(mgmtSrv.Close)

	mgmt := pool.NewManagementClient(mgmtSrv.URL, "k", mgmtSrv.Client())
	ps := pool.DefaultPolicySettings()
	ps.DryRun = true
	ctrl := pool.NewController(mgmt, ps, "", false, nil, nil)
	e := &Engine{manager: auth.NewManager(nil, nil, nil)}
	e.BindPool(ctrl)
	if err := ctrl.RunPass(context.Background(), true); err != nil {
		b.Fatal(err)
	}

	candidates := make([]pluginapi.SchedulerAuthCandidate, 0, 16)
	var firstCodex *auth.Auth
	for i := 0; i < 64; i++ {
		prov := provs[i%4]
		name := fmt.Sprintf("%s-%02d.json", prov, i)
		a, err := e.manager.Register(context.Background(), &auth.Auth{
			ID:       name,
			FileName: name,
			Index:    fmt.Sprintf("idx-%02d", i),
			Provider: prov,
			Status:   auth.StatusActive,
		})
		if err != nil {
			b.Fatal(err)
		}
		if prov == "codex" {
			candidates = append(candidates, pluginapi.SchedulerAuthCandidate{ID: a.ID, Provider: prov})
			if firstCodex == nil {
				firstCodex = a
			}
		}
	}
	return e, candidates, firstCodex
}

func BenchmarkEnginePickAuth64Accounts(b *testing.B) {
	e, candidates, _ := newBenchEngine64(b)
	s := &Session{}
	turn := &Turn{Model: "gpt-6.2-sol", Tier: "default", Preserve: true, Check: func() bool { return true }}
	s.Set(turn)
	ctx := WithSession(context.Background(), s)
	req := pluginapi.SchedulerPickRequest{Candidates: candidates}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, ok, err := e.PickAuth(ctx, req)
		if err != nil || !ok || resp.Reject || resp.AuthID == "" {
			b.Fatalf("pick failed: resp=%+v ok=%v err=%v", resp, ok, err)
		}
	}
}

func BenchmarkEngineAuthorizeAndResponse64KB(b *testing.B) {
	e, _, firstCodex := newBenchEngine64(b)
	reqPayload := buildBenchPayload64KB("gpt-6.2-sol", "default")
	respPayload := buildBenchResponse64KB()
	s := &Session{}
	ctx := WithSession(context.Background(), s)
	meta := map[string]any{executor.SelectedAuthMetadataKey: firstCodex.ID}
	hdr := http.Header{"Content-Type": {"application/json"}}

	b.SetBytes(int64(len(reqPayload) + len(respPayload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		turn := &Turn{Model: "gpt-6.2-sol", Tier: "default", Preserve: true, Check: func() bool { return true }}
		s.Set(turn)
		r := executor.Request{Model: "gpt-6.2-sol", Payload: reqPayload}
		o := executor.Options{OriginalRequest: reqPayload, Metadata: meta, Headers: hdr}
		att, err := e.authorize(ctx, firstCodex, &r, &o)
		if err != nil {
			b.Fatalf("authorize: %v", err)
		}
		if _, err := att.response(executor.Response{Payload: respPayload}, nil); err != nil {
			b.Fatalf("response: %v", err)
		}
	}
}

func BenchmarkEngineAttemptObserve250Chunks(b *testing.B) {
	chunkPayload := []byte(`data: {"type":"response.output_text.delta","delta":"token-0001 "}` + "\n\n")
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		turn := &Turn{Model: "gpt-6.2-sol"}
		att := turn.begin("codex-01.json", "default", "http")
		in := make(chan executor.StreamChunk, 16)
		go func() {
			for j := 0; j < 250; j++ {
				in <- executor.StreamChunk{Payload: chunkPayload}
			}
			close(in)
		}()
		out := att.observe(ctx, &executor.StreamResult{Chunks: in})
		count := 0
		for range out.Chunks {
			count++
		}
		if count != 250 {
			b.Fatalf("count=%d", count)
		}
	}
}
