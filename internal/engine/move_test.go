package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// streamingProvider answers every turn and says which account took it.
type streamingProvider struct {
	auth.ProviderExecutor
	sent chan string
}

func (*streamingProvider) Identifier() string { return "codex" }
func (p *streamingProvider) ExecuteStream(_ context.Context, a *auth.Auth, _ executor.Request, _ executor.Options) (*executor.StreamResult, error) {
	p.sent <- a.FileName
	ch := make(chan executor.StreamChunk, 2)
	ch <- executor.StreamChunk{Payload: []byte(`{"type":"response.created","response":{"id":"resp_one","output":[]}}`)}
	ch <- executor.StreamChunk{Payload: []byte(`{"type":"response.completed","response":{"id":"resp_one","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`)}
	close(ch)
	return &executor.StreamResult{Chunks: ch}, nil
}

// A conversation is tied to its account. When the pool will not use that account any more, the
// next turn has to go to another one instead of waiting for it or failing.
func TestAConversationLeavesAnAccountThatCannotGoOn(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MANAGEMENT_PASSWORD", "")
	t.Setenv("HOME", dir)
	t.Setenv("WRITABLE_PATH", dir)
	t.Chdir(dir)
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(`{"type":"codex","plan_type":"free","websockets":true,"access_token":"synthetic-`+name+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sink := httptest.NewServer(http.NotFoundHandler())
	defer sink.Close()
	e, err := engine.StartFixture(t.Context(), dir, 8*time.Second, func(cfg *sdk.Config) {
		cfg.ProxyURL = sink.URL
		cfg.Models = sdk.ModelCatalogs{CodexCatalog: sink.URL, DevinCatalog: sink.URL}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	accounts, err := e.Management.Credentials(t.Context())
	if err != nil || len(accounts) != 2 {
		t.Fatalf("%d accounts, %v", len(accounts), err)
	}
	files := make([]string, 0, len(accounts))
	for _, a := range accounts {
		files = append(files, fmt.Sprintf(`{"name":%q,"provider":"codex","auth_index":%q}`, a.Name, a.AuthIndex))
	}
	catalog, err := e.Management.Models(t.Context(), "a.json")
	if err != nil {
		t.Fatal(err)
	}
	model := ""
	for _, id := range catalog {
		if strings.HasPrefix(id, "gpt-") && !strings.Contains(id, "luna") {
			model = id
			break
		}
	}

	// The answer to a usage check, by account. Account a resets first, so it is used first.
	usage := func(percent int, resets time.Duration, credits string) string {
		return fmt.Sprintf(`{"status_code":200,"body":{"plan_type":"free","rate_limit":{"allowed":%t,"primary_window":{"used_percent":%d,"limit_window_seconds":18000,"reset_at":%d}}%s}}`,
			percent < 100, percent, time.Now().Add(resets).Unix(), credits)
	}
	const credits = `,"credits":{"has_credits":true,"unlimited":false,"balance":"50"}`
	const unreadable = `{"status_code":429,"header":{"Retry-After":["660"]}}`
	var answers atomic.Value
	mgmt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			fmt.Fprintf(w, `{"files":[%s]}`, strings.Join(files, ","))
		case "/v8/management/credentials/models":
			fmt.Fprintf(w, `{"models":[{"id":%q}]}`, model)
		default:
			body, _ := io.ReadAll(r.Body)
			for i, a := range accounts {
				if strings.Contains(string(body), a.AuthIndex) {
					io.WriteString(w, answers.Load().([]string)[i])
				}
			}
		}
	}))
	defer mgmt.Close()
	p := &streamingProvider{sent: make(chan string, 8)}
	e.UseFileFixture(p)

	for _, tc := range []struct {
		name        string
		first, then string // what the provider says about account a
		second      string // and about account b, in the end
		moves       bool
		status      int
	}{
		{name: "used up", then: usage(100, time.Hour, ""), moves: true},
		{name: "stops before credits", first: usage(50, time.Hour, credits), then: usage(98, time.Hour, credits), moves: true},
		{name: "no usable reading", first: usage(50, 1500*time.Millisecond, ""), then: unreadable, moves: true},
		{name: "nobody else", then: usage(100, time.Hour, ""), second: usage(100, 5*time.Hour, ""), status: 403},
		{name: "still fine", then: usage(97, time.Hour, credits)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spare := usage(10, 5*time.Hour, "")
			set := func(a, b string) {
				answers.Store([]string{a, b})
			}
			if tc.first == "" {
				tc.first = usage(50, time.Hour, "")
			}
			if tc.second == "" {
				tc.second = spare
			}
			if tc.name == "no usable reading" {
				tc.first = usage(50, 2*time.Second, "") // The cases before took their time.
			}
			set(tc.first, spare)
			c := pool.NewController(pool.NewManagementClient(mgmt.URL, "fixture", mgmt.Client()), pool.DefaultPolicySettings(), t.TempDir(), false, nil, nil)
			e.BindPool(c)
			if err := c.RunPass(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			fc := &config.FileConfig{
				StateDir:  t.TempDir(),
				Upstreams: map[string]config.UpstreamConfig{"pool": {Kind: "cliproxyapi", Embedded: true, PoolController: &config.PoolControllerConfig{Enabled: true}}},
				Clients:   map[string]config.ClientConfig{"app": {Key: callerKey, AllowWebSockets: true, TokensPerDay: 1_000_000}},
			}
			fc.ApplyDefaults()
			rt, err := router.New(t.Context(), fc, nil)
			if err != nil {
				t.Fatal(err)
			}
			rt.Default().Client = e.Client()
			pm, err := policy.NewManager(t.Context(), fc, nil)
			if err != nil {
				t.Fatal(err)
			}
			traffic := telemetry.NewStore("")
			gw, err := proxy.NewGateway(proxy.GatewayOptions{Config: fc, Router: rt, Policies: pm, Pool: c, MustMove: e.MustMove, Telemetry: traffic, Cooldowns: proxy.NewCooldownTracker(nil), RequireAuth: true})
			if err != nil {
				t.Fatal(err)
			}
			front := httptest.NewServer(gw)
			defer front.Close()
			whole := fmt.Appendf(nil, `{"type":"response.create","model":%q,"input":[{"role":"user","content":"initial"}]}`, model)
			ws := dialSocket(t, front.URL, callerKey, "")
			defer ws.CloseNow()
			sendTurn(t, ws, whole)
			if to := <-p.sent; to != "a.json" {
				t.Fatalf("started on %s", to)
			}
			awaitRecords(t, traffic, 1)

			if tc.then == unreadable {
				time.Sleep(2100 * time.Millisecond) // until the window of account a has ended
			}
			set(tc.then, tc.second)
			if err := c.RunPass(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			spent := func() policy.ClientCounter {
				_, _, ledger := pm.Snapshot()
				return ledger.Clients["app"]
			}
			before := spent()
			if tc.moves {
				start := time.Now()
				askedAgain(t, ws, model)
				if took := time.Since(start); took > 3*time.Second {
					t.Errorf("waited %s for an account it could leave", took)
				}
				rec := awaitRecords(t, traffic, 2)[0]
				if after := spent(); len(p.sent) != 0 || after.Requests != before.Requests || after.Tokens != before.Tokens || rec.Status != "refused" || rec.Attempts != 0 || rec.Recovery != "requested" {
					t.Fatalf("sent %d, charged %+v after %+v: %+v", len(p.sent), after, before, rec)
				}
				sendTurn(t, ws, whole)
				if to := <-p.sent; to != "b.json" {
					t.Fatalf("moved to %s", to)
				}
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"type":"response.create","model":%q,"previous_response_id":"resp_one","input":[{"role":"user","content":"follow-up"}]}`, model)); err != nil {
				t.Fatal(err)
			}
			var got struct {
				Type   string
				Status int
			}
			for got.Type != "error" && got.Type != "response.completed" {
				_, data, err := ws.Read(ctx)
				if err != nil || json.Unmarshal(data, &got) != nil {
					t.Fatalf("%s %v", data, err)
				}
			}
			rec := awaitRecords(t, traffic, 2)[0]
			if got.Status != tc.status || (len(p.sent) == 0) != (tc.status != 0) {
				t.Fatalf("status %d, sent %d: %+v", got.Status, len(p.sent), rec)
			}
			if after := spent(); tc.status != 0 && after.Tokens != before.Tokens {
				t.Errorf("a turn that was never sent cost %d tokens", after.Tokens-before.Tokens)
			}
			for len(p.sent) > 0 {
				<-p.sent
			}
		})
	}
}
