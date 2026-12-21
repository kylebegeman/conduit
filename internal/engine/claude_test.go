package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// Redirect only at the provider boundary, after discovery has checked the
// official origin and Conduit has authorized the original file credential.
type localClaude struct {
	auth.ProviderExecutor
	auth.RequestAuthPreparer
	base *url.URL
}

func (p localClaude) local(a *auth.Auth) *auth.Auth {
	a = a.Clone()
	a.ProxyURL = "direct"
	a.Attributes["base_url"] = p.base.String()
	return a
}

func (p localClaude) HttpRequest(ctx context.Context, a *auth.Auth, r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Host != "api.anthropic.com" || r.URL.Path != "/v1/models" {
		return nil, fmt.Errorf("unexpected Claude discovery request")
	}
	r = r.Clone(ctx)
	r.URL.Scheme, r.URL.Host, r.Host = p.base.Scheme, p.base.Host, p.base.Host
	return p.ProviderExecutor.HttpRequest(ctx, p.local(a), r)
}

func (p localClaude) Execute(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (executor.Response, error) {
	return p.ProviderExecutor.Execute(ctx, p.local(a), r, o)
}

func (p localClaude) ExecuteStream(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (*executor.StreamResult, error) {
	return p.ProviderExecutor.ExecuteStream(ctx, p.local(a), r, o)
}

const futureClaude = "claude-opus-99"

type claudeFixture struct {
	up           *httptest.Server
	lists, sends atomic.Int32
}

func (f *claudeFixture) wrap(provider string, inner auth.ProviderExecutor) auth.ProviderExecutor {
	if provider != "claude" {
		return inner
	}
	base, _ := url.Parse(f.up.URL)
	return localClaude{inner, inner.(auth.RequestAuthPreparer), base}
}

func newClaudeFixture(t *testing.T) *claudeFixture {
	f := &claudeFixture{}
	f.up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			fmt.Fprint(w, `{"files":[{"name":"claude.json","auth_index":"fixture-index","provider":"claude"}]}`)
		case "/v8/management/credentials/models":
			// This snapshot predates the release. No usage refresh should be needed.
			fmt.Fprint(w, `{"models":[{"id":"claude-opus-5-5"}]}`)
		case "/v8/management/requests/api-call":
			fmt.Fprint(w, `{"status_code":200,"body":{"five_hour":{"utilization":10},"seven_day":{"utilization":20},"extra_usage":{"is_enabled":false}}}`)
		case "/v1/models":
			f.lists.Add(1)
			if r.Header.Get("Anthropic-Beta") != "oauth-2025-04-20" || r.Header.Get("Authorization") != "Bearer sk-ant-oat-synthetic" {
				t.Error("discovery lost OAuth headers")
			}
			fmt.Fprint(w, `{"data":[{"id":"claude-opus-99","lifecycle":"active"}],"has_more":false}`)
		case "/v1/messages":
			f.sends.Add(1)
			var body struct {
				Model    string
				Stream   bool
				Thinking struct {
					Type    string
					Binding struct {
						Mismatch string `json:"prefix_mismatch_behavior"`
					} `json:"block_binding"`
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Model != futureClaude {
				if body.Thinking.Type != "adaptive" || body.Thinking.Binding.Mismatch != "drop_block" {
					t.Errorf("%s missing adaptive binding: %+v", body.Model, body.Thinking)
				}
				betas := strings.Split(r.Header.Get("Anthropic-Beta"), ",")
				for _, beta := range []string{"per-turn-control-2026-07-01", "mid-conversation-tool-changes-2026-07-01", "mid-conversation-system-clear-at-2026-08-21", "effort-2025-11-24", "thinking-binding-controls-2026-08-01"} {
					if !slices.Contains(betas, beta) {
						t.Errorf("%s missing %s in %v", body.Model, beta, betas)
					}
				}
			}
			if body.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_test","model":%q,"type":"message","role":"assistant","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`, body.Model)
				return
			}
			fmt.Fprintf(w, `{"id":"msg_test","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":"fixture-answer"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":1}}`, body.Model)
		default:
			t.Error("unexpected provider route")
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(f.up.Close)
	return f
}

func (f *claudeFixture) check(t *testing.T, e *engine.Engine, front string, traffic *telemetry.Store) {
	mgr := e.FixtureManager()
	a, err := mgr.Register(auth.WithSkipPersist(t.Context()), &auth.Auth{
		ID: "claude.json", FileName: "claude.json", Index: "fixture-index", Provider: "claude", Status: auth.StatusActive,
		Attributes: map[string]string{auth.AttributeAuthKind: auth.AuthKindOAuth},
		Metadata:   map[string]any{"type": "claude", "claude_device_ids": []string{strings.Repeat("1", 64)}, "access_token": "sk-ant-oat-synthetic", "account_uuid": "00000000-0000-4000-8000-000000000099"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cliproxy.GlobalModelRegistry().UnregisterClient(a.ID)
	defer mgr.Remove(t.Context(), a.ID)
	c := pool.NewController(pool.NewManagementClient(f.up.URL, "fixture", f.up.Client()), pool.DefaultPolicySettings(), t.TempDir(), false, nil, nil)
	e.BindPool(c)
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	const payload = `{"model":%q,"max_tokens":1024,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"redacted_thinking","data":"synthetic-block"},{"type":"text","text":"hi"}]},{"role":"user","content":"continue"}]}`
	for _, model := range []string{futureClaude, "claude-opus-5-6", "claude-sonnet-5-6"} {
		out := request(t, front, "/v1/messages", "restricted-key", fmt.Sprintf(payload, model), 200)
		if !bytes.Contains(out, []byte("fixture-answer")) || !bytes.Contains(out, []byte(model)) || traffic.Records()[0].Attempts != 1 {
			t.Fatalf("wrong result for %s: %.300s", model, out)
		}
	}
	stream := fmt.Sprintf(`{"model":%q,"max_tokens":32,"stream":true,"messages":[{"role":"user","content":"hi"}]}`, futureClaude)
	out := request(t, front, "/v1/messages", "restricted-key", stream, 200)
	if !bytes.Contains(out, []byte("message_stop")) || traffic.Records()[0].Status != "success" {
		t.Fatalf("discovered stream failed: %.300s", out)
	}
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions"} {
		out := request(t, front, path, "restricted-key", fmt.Sprintf(payload, "claude-missing"), 400)
		if !bytes.Contains(out, []byte("not_found_error")) || bytes.Contains(out, []byte("claude-missing")) || traffic.Records()[0].ErrorCode != "model_not_found" {
			t.Fatalf("wrong missing-model error at %s: %s", path, out)
		}
	}
	if err := c.SetOverrides([]pool.Override{{Kind: pool.OverridePause, Provider: pool.ProviderClaude, Account: a.ID}}); err != nil {
		t.Fatal(err)
	}
	request(t, front, "/v1/messages", "restricted-key", fmt.Sprintf(payload, futureClaude), 403)
	guard, _ := mgr.Executor("claude")
	req := executor.Request{Model: futureClaude}
	if _, err := guard.Execute(t.Context(), a, req, executor.Options{}); err == nil {
		t.Error("executor accepted an unadmitted turn")
	}
	if _, err := guard.ExecuteStream(t.Context(), a, req, executor.Options{}); err == nil {
		t.Error("streaming executor accepted an unadmitted turn")
	}
	if f.lists.Load() != 1 || f.sends.Load() != 4 {
		t.Fatalf("got %d catalog reads and %d inference calls", f.lists.Load(), f.sends.Load())
	}
}
