package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/replay"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	log "github.com/sirupsen/logrus"
	"golang.org/x/crypto/bcrypt"
)

// Some of the SDK's dialers set no limit on connecting, and an answer may take
// minutes to start. A dead provider must still fail quickly.
const connectTimeout = 30 * time.Second

// CLIProxyAPI owns process-global registries and background workers. A config
// change requires restarting Conduit. Account updates use its persistence hook.
type Engine struct {
	handler          atomic.Pointer[gin.Engine]
	key              string
	timeout          time.Duration
	Management       *pool.ManagementClient
	accounts         atomic.Pointer[pool.Controller]
	manager          *auth.Manager
	allowFixtureKeys bool
	cancel           context.CancelFunc
	done             chan struct{}
}

func (e *Engine) BindPool(c *pool.Controller) {
	c.EnableEmbeddedDispatch()
	c.OnRenew(e.renew)
	e.accounts.Store(c)
}

// renewalWait is how long a usage check waits for a new access token.
var renewalWait = 15 * time.Second

// renew replaces an access token that is known to have run out, by the rules the SDK uses
// after a provider turned one down. The SDK also does this by itself, but up to half a
// minute after the computer wakes, and a usage check may not wait that long. The other
// providers' tokens are renewed as part of the check.
func (e *Engine) renew(ctx context.Context, index string) error {
	for _, a := range e.manager.List() {
		if a.Index != index {
			continue
		}
		if a.Provider != "claude" && a.Provider != "codex" || a.HasValidAccessToken(time.Now()) {
			return nil
		}
		// A refresh token can work only once. Stop waiting when it takes too long, but never
		// cancel: the answer that would be lost carries the next one.
		done := make(chan error, 1)
		go func() { done <- e.renewed(context.WithoutCancel(ctx), a) }()
		timer := time.NewTimer(renewalWait)
		defer timer.Stop()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("the sign-in is still being renewed")
		}
	}
	return nil
}

func (e *Engine) renewed(ctx context.Context, a *auth.Auth) error {
	if _, ok := e.manager.RefreshAfterUnauthorized(ctx, a, &auth.Error{HTTPStatus: http.StatusUnauthorized}, false); ok {
		return nil
	}
	// Without a way to renew it, or after a clear no, the provider's answer decides.
	latest, ok := e.manager.GetByID(a.ID)
	if !ok || latest.RequiresSignIn || auth.HasUnauthorizedAuthFailure(latest) || latest.HasValidAccessToken(time.Now()) {
		return nil
	}
	if latest.RefreshError != nil {
		if auth.IsTerminalCredentialRefresh(latest, latest.RefreshError) {
			return nil
		}
		return latest.RefreshError
	}
	// The SDK puts a renewal off while the computer is only half awake, and records nothing.
	for _, key := range []string{"refresh_token", "refreshToken"} {
		if token, _ := latest.Metadata[key].(string); token != "" {
			return errors.New("the sign-in has not been renewed yet")
		}
	}
	return nil
}

func (e *Engine) Client() *http.Client {
	return &http.Client{Transport: transport{service: e}, CheckRedirect: noRedirect}
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
func (e *Engine) Done() <-chan struct{}               { return e.done }
func (e *Engine) Close() error {
	e.handler.Store(nil)
	e.cancel()
	select {
	case <-e.done:
		return nil
	case <-time.After(30 * time.Second):
		return errors.New("engine shutdown timed out")
	}
}

func Start(ctx context.Context, dir string, timeout time.Duration) (*Engine, error) {
	return start(ctx, dir, timeout, nil, nil)
}

// Reject ambient overrides that can change provider destinations or management access.
func CheckEnvironment() error {
	for _, key := range []string{"MANAGEMENT_PASSWORD", "AICODE_ENDPOINT_URL", "ANTIGRAVITY_MODEL_ENDPOINT_URL", "USE_AICODE", "META_MINT_URL"} {
		if os.Getenv(key) != "" {
			return errors.New("embedded mode requires an unset " + key)
		}
	}
	return nil
}

// No external SDK YAML or arbitrary payload rules. Only the local test harness
// injects provider fixtures here. Production credentials come from AuthDir.
func start(ctx context.Context, dir string, timeout time.Duration, fixture func(*sdk.Config), fixtureExecutor cliproxy.ExecutorWrapper) (*Engine, error) {
	if err := CheckEnvironment(); err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, errors.New("embedded mode needs an account directory")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	if err := CheckAccountDir(abs); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithCancel(ctx)
	e := &Engine{key: rand.Text(), timeout: timeout, cancel: cancel, done: make(chan struct{})}
	mgmtKey := rand.Text()
	hash, err := bcrypt.GenerateFromPassword([]byte(mgmtKey), bcrypt.DefaultCost)
	if err != nil {
		cancel()
		return nil, err
	}
	e.Management = pool.NewManagementClient("http://engine.invalid", mgmtKey, &http.Client{
		Transport: transport{service: e, management: true}, Timeout: 20 * time.Second, CheckRedirect: noRedirect,
	})
	cfg := &sdk.Config{
		SDKConfig: sdk.SDKConfig{
			APIKeys: []string{e.key}, MaxRequestBodyBytes: replay.MaxBytes,
			TLSHandshakeTimeoutSeconds: int(connectTimeout / time.Second),
		},
		Host: "127.0.0.1", AuthDir: abs, CommercialMode: true, WebsocketAuth: true,
		RemoteManagement: sdk.RemoteManagement{SecretKey: string(hash), DisableControlPanel: true, DisableAutoUpdatePanel: true},
	}
	if fixture != nil {
		fixture(cfg)
		e.allowFixtureKeys = true
	}
	// Reject the entire rule set, including new fields added by SDK upgrades.
	// Rules run *after* executor authorization and can change billable options.
	if !reflect.ValueOf(cfg.Payload).IsZero() {
		cancel()
		return nil, errors.New("embedded engine forbids SDK payload rules")
	}
	store := sdkAuth.NewFileTokenStore()
	store.SetBaseDir(abs)
	sdkAuth.RegisterTokenStore(store)
	e.manager = auth.NewManager(&accountStore{store}, &auth.FillFirstSelector{}, nil)
	cfg.Routing.Strategy = "fill-first"
	// Disable SDK logs at the source, including error previews. Conduit records
	// only its own allowlisted request metadata through slog.
	log.SetOutput(io.Discard)
	gin.SetMode(gin.ReleaseMode)
	var router *gin.Engine
	ready := make(chan struct{})
	svc, err := cliproxy.NewBuilder().WithConfig(cfg).WithCoreAuthManager(e.manager).
		WithConfigPath(filepath.Join(abs, "engine.yaml")).
		WithWatcherFactory(func(string, string, func(*sdk.Config)) (*cliproxy.WatcherWrapper, error) {
			return &cliproxy.WatcherWrapper{}, nil
		}).
		WithServerOptions(api.WithEngineConfigurator(func(g *gin.Engine) {
			router = g
			// Also runs on the SDK's private ephemeral loopback port. TCP requests
			// cannot supply the context value installed by our in-memory transport.
			g.Use(func(c *gin.Context) {
				if !permitted(c.Request) {
					c.AbortWithStatus(http.StatusForbidden)
					return
				}
				if e.missingClaudeModel(c.Request) {
					c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "model_not_found"}})
				}
			})
		})).
		WithPostAuthHook(func(ctx context.Context, a *auth.Auth) error {
			if info := auth.GetRequestInfo(ctx); info != nil && a != nil {
				e.Management.RecordOAuthCredential(info.Headers, a.Provider, a.ID)
				if c := e.accounts.Load(); c != nil {
					c.InvalidateCredential(a.ID)
				}
			}
			return nil
		}).
		WithExecutorWrapper(func(provider string, inner auth.ProviderExecutor) auth.ProviderExecutor {
			if fixtureExecutor != nil {
				inner = fixtureExecutor(provider, inner)
			}
			return e.wrap(provider, inner)
		}).
		WithHooks(cliproxy.Hooks{OnConfigApplied: func(_ *cliproxy.Service, _ *sdk.Config) {
			if e.manager != nil {
				e.manager.SetPluginScheduler(e)
			}
		}, OnAfterStart: func(*cliproxy.Service) {
			e.manager.SetPluginScheduler(e)
			e.handler.Store(router)
			close(ready)
		}}).Build()
	if err != nil {
		cancel()
		return nil, errors.New("unable to configure embedded engine")
	}
	go func() {
		defer close(e.done)
		defer e.handler.Store(nil)
		_ = svc.Run(ctx)
	}()
	select {
	case <-ready:
		return e, nil
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	case <-e.done:
		cancel()
		return nil, errors.New("embedded engine stopped during startup")
	case <-time.After(30 * time.Second):
		cancel()
		return nil, errors.New("embedded engine startup timed out")
	}
}

// The SDK's Messages formatter strips error.code from routing failures.
// Resolve ordinary Claude IDs through the same lazy catalogs before handing
// off to it, so an actual miss retains a machine-readable code. Leave special
// names and suffix parsing to the SDK. Never infer a cause from message text.
func (e *Engine) missingClaudeModel(r *http.Request) bool {
	if r.URL.Path != "/v1/messages" && r.URL.Path != "/v1/messages/count_tokens" {
		return false
	}
	t := currentTurn(r.Context())
	if t == nil || !strings.HasPrefix(t.Model, "claude-") || strings.Contains(t.Model, "(") || strings.HasPrefix(t.Model, "claude-fable-5-dd-") {
		return false
	}
	known := func() bool { return len(handlers.RegisteredModelProviders(t.Model, t.Model)) != 0 }
	if known() {
		return false
	}
	e.manager.EnsureLazyAntigravityCatalog(r.Context(), t.Model)
	if !known() {
		e.manager.ResolveUnknownModel(r.Context(), t.Model)
	}
	return r.Context().Err() == nil && !known()
}
