package engine

import (
	"context"
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type unauthorized struct {
	auth.ProviderExecutor
	calls, refreshes int
	onRefresh        func()
}

func (*unauthorized) Identifier() string { return "codex" }
func (p *unauthorized) Execute(ctx context.Context, a *auth.Auth, r executor.Request, o executor.Options) (executor.Response, error) {
	p.calls++
	if a.Metadata["access_token"] == "expired" {
		return executor.Response{}, &auth.Error{HTTPStatus: 401, Message: "unauthorized detail"}
	}
	return executor.Response{Payload: []byte(`{"id":"private-response","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3}}`)}, nil
}
func (p *unauthorized) Refresh(ctx context.Context, a *auth.Auth) (*auth.Auth, error) {
	p.refreshes++
	if p.onRefresh != nil {
		p.onRefresh()
	}
	fresh := a.Clone()
	fresh.Metadata["access_token"] = "renewed"
	return fresh, nil
}

func TestRefreshRequiresFreshPermission(t *testing.T) {
	for _, name := range []string{"permitted", "revoked"} {
		t.Run(name, func(t *testing.T) {
			m := auth.NewManager(nil, nil, nil)
			e := &Engine{manager: m, allowFixtureKeys: true}
			p := &unauthorized{}
			m.RegisterExecutor(e.wrap("codex", p))
			m.SetPluginScheduler(e)
			const model = "refresh-model"
			a := &auth.Auth{ID: name, Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"source": "config:codex"}, Metadata: map[string]any{"access_token": "expired", "refresh_token": "synthetic"}}
			reg := cliproxy.GlobalModelRegistry()
			reg.RegisterClient(a.ID, "codex", []*cliproxy.ModelInfo{{ID: model}})
			defer reg.UnregisterClient(a.ID)
			if _, err := m.Register(t.Context(), a); err != nil {
				t.Fatal(err)
			}
			session := &Session{}
			turn := &Turn{Model: model, Provider: "codex", Check: func() bool { return name == "permitted" || p.refreshes == 0 }}
			session.Set(turn)
			result, err := m.Execute(WithSession(t.Context(), session), []string{"codex"}, executor.Request{Model: model, Payload: []byte(`{"model":"refresh-model"}`)}, executor.Options{})
			if p.refreshes != 1 {
				t.Fatalf("refresh count %d err %v", p.refreshes, err)
			}
			if name == "revoked" {
				if err == nil || p.calls != 1 {
					t.Fatalf("revoked retry sent, calls %d err %v", p.calls, err)
				}
			} else if err != nil || p.calls != 2 || len(result.Payload) == 0 {
				t.Fatalf("valid retry failed, calls %d err %v", p.calls, err)
			}
		})
	}
}

func TestNoPublicEngineAccess(t *testing.T) {
	change, _ := http.NewRequest(http.MethodPatch, "http://localhost/v8/management/credentials/status", nil)
	if permitted(change) || permitted(change.WithContext(WithSession(t.Context(), &Session{}))) {
		t.Fatal("credential status can be changed outside the private management transport")
	}
	for _, path := range []string{"/v1/models", "/v1/responses", "/v8/management/credentials", "/v8/management/requests/api-call", "/v8/management/oauth/callback"} {
		req, _ := http.NewRequest("GET", "http://localhost"+path, nil)
		req.Header.Set("Authorization", "Bearer synthetic")
		if permitted(req) {
			t.Fatalf("allowed raw route %s", path)
		}
	}
}
