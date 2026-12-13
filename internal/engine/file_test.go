package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type fileProvider struct {
	auth.ProviderExecutor
	calls atomic.Int32
	wrong atomic.Bool
}

func (*fileProvider) Identifier() string { return "codex" }
func (f *fileProvider) Execute(_ context.Context, a *auth.Auth, _ executor.Request, _ executor.Options) (executor.Response, error) {
	f.calls.Add(1)
	if a.FileName != "free.json" {
		f.wrong.Store(true)
	}
	return executor.Response{}, &auth.Error{HTTPStatus: 400, Message: "secret-provider-marker"}
}

// Use actual SDK metadata and catalogs with fake usage and inference. No
// credential from the temporary account store ever goes to a real endpoint.
func checkFileAccount(t *testing.T, e *engine.Engine, front string, account pool.Credential, catalog []string, pm *policy.Manager, traffic *telemetry.Store, rt *router.Router, rules []config.RouteRule) {
	t.Helper()
	mgmt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			fmt.Fprintf(w, `{"files":[{"name":%q,"provider":"codex","auth_index":%q}]}`, account.Name, account.AuthIndex)
		case "/v8/management/credentials/models":
			rows := make([]map[string]string, 0, len(catalog))
			for _, m := range catalog {
				rows = append(rows, map[string]string{"id": m})
			}
			json.NewEncoder(w).Encode(map[string]any{"models": rows})
		case "/v8/management/requests/api-call":
			fmt.Fprint(w, `{"status_code":200,"body":{"plan_type":"free","rate_limit":{"allowed":true,"primary_window":{"used_percent":10,"limit_window_seconds":18000},"secondary_window":{"used_percent":20,"limit_window_seconds":604800}}}}`)
		default:
			t.Errorf("unexpected write to embedded credentials %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer mgmt.Close()
	c := pool.NewController(pool.NewManagementClient(mgmt.URL, "fixture", mgmt.Client()), pool.DefaultPolicySettings(), t.TempDir(), false, nil, nil)
	e.BindPool(c)
	if err := c.RunPass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	p := &fileProvider{}
	model := ""
	for _, candidate := range catalog {
		if strings.HasPrefix(candidate, "gpt-") && candidate != "gpt-5.4" {
			model = candidate
			break
		}
	}
	if model == "" {
		t.Fatal("expected a free Codex model")
	}
	t.Run("revalidate", func(t *testing.T) {
		defer pm.SetDraining(false)
		_, _, before := pm.Snapshot()
		defer rt.ReplaceRoutes(rules)
		for _, change := range []string{"none", "reroute", "drain"} {
			revoke := change != "none"
			want, attempts := 200, 2
			if revoke {
				want, attempts = 403, 1
			}
			var refreshed atomic.Bool
			e.UseRefreshFixture(t, account.Name, func() {
				refreshed.Store(true)
				if change == "reroute" {
					rt.ReplaceRoutes([]config.RouteRule{{Match: []string{"*"}, Upstream: "local"}})
				}
				pm.SetDraining(change == "drain")
			})
			data := request(t, front, "/v1/chat/completions", callerKey, fmt.Sprintf(`{"model":%q,"messages":[]}`, model), want)
			rt.ReplaceRoutes(rules)
			r := traffic.Records()[0]
			if !refreshed.Load() || bytes.Contains(data, []byte("unauthorized detail")) || r.Attempts != attempts || r.Failovers != 0 || len(r.RouteAttempts) != attempts || r.RouteAttempts[0].HTTPStatus != 401 || r.RouteAttempts[0].Reason != "authentication" || (r.Status == "success") == revoke {
				t.Fatalf("change=%s refreshed=%t: unexpected refresh outcome: %+v", change, refreshed.Load(), r)
			}
		}
		_, _, after := pm.Snapshot()
		if after.Clients["caller"].Requests-before.Clients["caller"].Requests != 3 || pm.ActiveRequests() != 0 {
			t.Fatal("refresh did not settle once per request")
		}
	})
	e.UseFileFixture(p)
	body := fmt.Sprintf(`{"model":%q,"input":"synthetic-private-prompt"}`, model)
	data := request(t, front, "/v1/responses", callerKey, body, 400)
	if strings.Contains(string(data), "secret-provider-marker") || p.calls.Load() != 1 || p.wrong.Load() {
		t.Fatalf("unexpected error or account: %s", data)
	}
	c.SetOverrides([]pool.Override{{Kind: pool.OverridePause, Provider: pool.ProviderCodex, Account: account.Name}})
	request(t, front, "/v1/responses", callerKey, body, 403)
	if p.calls.Load() != 1 {
		t.Fatal("paused account reached provider")
	}
}
