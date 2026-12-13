package cliproxy_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const sharedModel = "shared-test-model"

// The SDK owns selection and retries. Only the provider is simulated.
type provider struct {
	name      string
	fail      error
	calls     []string
	refreshes int
}

func (p *provider) Identifier() string { return p.name }

func (p *provider) Execute(_ context.Context, a *auth.Auth, _ executor.Request, _ executor.Options) (executor.Response, error) {
	p.calls = append(p.calls, a.ID)
	if p.fail != nil {
		return executor.Response{}, p.fail
	}
	if a.Metadata["access_token"] == "expired" {
		return executor.Response{}, &auth.Error{HTTPStatus: http.StatusUnauthorized, Message: "unauthorized"}
	}
	return executor.Response{Payload: []byte(a.ID)}, nil
}

func (p *provider) Refresh(_ context.Context, a *auth.Auth) (*auth.Auth, error) {
	p.refreshes++
	fresh := a.Clone()
	fresh.Metadata["access_token"] = "renewed"
	return fresh, nil
}

func (*provider) ExecuteStream(context.Context, *auth.Auth, executor.Request, executor.Options) (*executor.StreamResult, error) {
	return nil, errors.New("unexpected stream")
}

func (*provider) CountTokens(context.Context, *auth.Auth, executor.Request, executor.Options) (executor.Response, error) {
	return executor.Response{}, errors.New("unexpected count")
}

func (*provider) HttpRequest(context.Context, *auth.Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected HTTP request")
}

func manager() *auth.Manager {
	m := auth.NewManager(nil, &auth.FillFirstSelector{}, nil)
	m.SetConfig(&sdk.Config{})
	return m
}

func register(t *testing.T, m *auth.Manager, p auth.ProviderExecutor, accounts ...*auth.Auth) {
	t.Helper()
	m.RegisterExecutor(p)
	reg := cliproxy.GlobalModelRegistry()
	for _, a := range accounts {
		a.Provider = p.Identifier()
		a.Status = auth.StatusActive
		reg.RegisterClient(a.ID, a.Provider, []*cliproxy.ModelInfo{{ID: sharedModel}})
		t.Cleanup(func() { reg.UnregisterClient(a.ID) })
		if _, err := m.Register(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProviderIsolation(t *testing.T) {
	m := manager()
	allowed := &provider{name: "allowed", fail: &auth.Error{HTTPStatus: 503, Message: "unavailable"}}
	forbidden := &provider{name: "forbidden"}
	register(t, m, allowed, &auth.Auth{ID: "allowed-account"})
	register(t, m, forbidden, &auth.Auth{ID: "forbidden-account"})
	_, err := m.Execute(t.Context(), []string{allowed.name}, executor.Request{Model: sharedModel}, executor.Options{})
	if err == nil || !slices.Equal(allowed.calls, []string{"allowed-account"}) || len(forbidden.calls) != 0 {
		t.Fatalf("allowed calls %v, forbidden calls %v, error %v", allowed.calls, forbidden.calls, err)
	}
}

// For this single-model fixture only ready accounts with no exclusions can run.
// An empty approved set must reject explicitly. Declining would delegate to
// the SDK's built-in priority order.
type burnScheduler []pool.Decision

func (burnScheduler) SchedulerWantsAcrossPriorities() bool { return true }

func (order burnScheduler) PickAuth(_ context.Context, req pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
	for _, d := range order {
		if d.State != pool.StateReady || len(d.ExcludedModels) != 0 {
			continue
		}
		for _, candidate := range req.Candidates {
			if candidate.ID == d.Name && candidate.Provider == string(d.Provider) {
				return pluginapi.SchedulerPickResponse{Handled: true, AuthID: d.Name}, true, nil
			}
		}
	}
	return pluginapi.SchedulerPickResponse{Handled: true, Reject: true}, true, nil
}

func TestConduitBurnOrder(t *testing.T) {
	now := time.Unix(1800000000, 0)
	account := func(name string, reset time.Duration) pool.AccountInput {
		at := now.Add(reset).UnixMilli()
		return pool.AccountInput{
			Name: name, Provider: pool.ProviderCodex, UsageAt: &now,
			Usage: &pool.Usage{Provider: pool.ProviderCodex, Weekly: &pool.UsageWindow{ResetsAt: &at}},
		}
	}
	input := []pool.AccountInput{account("later", 24*time.Hour), account("sooner", time.Hour)}
	m := manager()
	p := &provider{name: "codex"}
	register(t, m, p,
		&auth.Auth{ID: "later", Attributes: map[string]string{"priority": "100"}},
		&auth.Auth{ID: "sooner", Attributes: map[string]string{"priority": "1"}},
	)
	execute := func(order burnScheduler) error {
		m.SetPluginScheduler(order)
		_, err := m.Execute(t.Context(), []string{p.name}, executor.Request{Model: sharedModel}, executor.Options{})
		return err
	}
	if err := execute(pool.Decide(input, pool.DefaultPolicySettings(), now)); err != nil {
		t.Fatal(err)
	}
	if err := execute(burnScheduler{}); err == nil {
		t.Error("empty approved set allowed execution")
	}
	if !slices.Equal(p.calls, []string{"sooner"}) {
		t.Fatalf("provider calls %v, want only sooner", p.calls)
	}
}

func TestCredentialVeto(t *testing.T) {
	for _, tc := range []struct {
		name      string
		permit    string
		wantCalls []string
	}{
		{"fallback", "account-b", []string{"account-b"}},
		{"deny-all", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := manager()
			p := &provider{name: "pool"}
			register(t, m, p, &auth.Auth{ID: "account-a"}, &auth.Auth{ID: "account-b"})
			var seen []string
			check := func(_ context.Context, r executor.RequestAfterAuthInterceptRequest) executor.RequestAfterAuthInterceptResponse {
				id, _ := r.Metadata[executor.SelectedAuthMetadataKey].(string)
				seen = append(seen, id)
				if id != "" && id == tc.permit && r.Model == sharedModel {
					return executor.RequestAfterAuthInterceptResponse{}
				}
				return executor.RequestAfterAuthInterceptResponse{
					Terminate: true, TerminateScope: "credential",
					StatusCode: http.StatusForbidden, ResponseBody: []byte("denied"),
				}
			}
			opts := executor.Options{RequestAfterAuthInterceptor: check}
			out, err := m.Execute(t.Context(), []string{p.name}, executor.Request{Model: sharedModel}, opts)
			if (err != nil) != (tc.permit == "") || string(out.Payload) != tc.permit {
				t.Fatalf("response %q, error %v, allowed account %q", out.Payload, err, tc.permit)
			}
			if !slices.Equal(seen, []string{"account-a", "account-b"}) || !slices.Equal(p.calls, tc.wantCalls) {
				t.Fatalf("selected %v, dispatched %v, response %q, error %v", seen, p.calls, out.Payload, err)
			}
		})
	}
}

// A 401 can trigger an immediate retry without another after-auth callback.
// Simulate a policy change during refresh and enforce it at executor entry.
func TestRefreshRechecksPolicy(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		name := "allowed"
		if revoke {
			name = "revoked"
		}
		t.Run(name, func(t *testing.T) {
			m := manager()
			p := &provider{name: "codex"}
			var selections, attempts int
			guarded := &observedExecutor{ProviderExecutor: p, check: func(a *auth.Auth, r executor.Request) error {
				attempts++
				if a.ID != "refresh-test" || r.Model != sharedModel || (revoke && p.refreshes > 0) {
					return errors.New("denied")
				}
				return nil
			}}
			register(t, m, guarded, &auth.Auth{
				ID:       "refresh-test",
				Metadata: map[string]any{"access_token": "expired", "refresh_token": "synthetic"},
			})
			observe := func(context.Context, executor.RequestAfterAuthInterceptRequest) executor.RequestAfterAuthInterceptResponse {
				selections++
				return executor.RequestAfterAuthInterceptResponse{}
			}
			opts := executor.Options{RequestAfterAuthInterceptor: observe}
			out, err := m.Execute(t.Context(), []string{p.name}, executor.Request{Model: sharedModel}, opts)
			if selections != 1 || attempts != 2 || p.refreshes != 1 {
				t.Fatalf("selections %d, attempts %d, refreshes %d", selections, attempts, p.refreshes)
			}
			if revoke {
				if err == nil || len(p.calls) != 1 {
					t.Fatalf("revoked retry reached provider: %v, error %v", p.calls, err)
				}
			} else if err != nil || string(out.Payload) != "refresh-test" || len(p.calls) != 2 {
				t.Fatalf("permitted retry failed: %v, error %v", p.calls, err)
			}
		})
	}
}
