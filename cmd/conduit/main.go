package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/kylebegeman/conduit/internal/alerts"
	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/ingress"
	"github.com/kylebegeman/conduit/internal/notify"
	"github.com/kylebegeman/conduit/internal/ops"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/secrets"
	"github.com/kylebegeman/conduit/internal/service"
	"github.com/kylebegeman/conduit/internal/statefile"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"github.com/kylebegeman/conduit/internal/ui"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		runServe(nil)
		return
	}

	switch args[0] {
	case "serve":
		runServe(args[1:])
	case "init":
		runInit(args[1:])
	case "doctor":
		runDoctor(args[1:])
	case "status":
		runStatus(args[1:])
	case "burn":
		runBurn(args[1:])
	case "explain":
		runExplain(args[1:])
	case "preflight":
		runPreflight(args[1:])
	case "pin", "unpin", "pause", "resume":
		runOverride(args[0], args[1:])
	case "auto":
		runOverride("clear", args[1:])
	case "clients":
		runClients(args[1:])
	case "traffic":
		runTraffic(args[1:])
	case "watch":
		runWatch(args[1:])
	case "accounts":
		runAccounts(args[1:])
	case "providers":
		runProviders(args[1:])
	case "archive", "restore":
		runAccounts(args)
	case "login":
		runLogin(args[1:])
	case "migrate":
		runMigrate(args[1:])
	case "upgrade":
		runUpgrade(args[1:])
	case "rollback":
		runRollback(args[1:])
	case "reload":
		runReload(args[1:])
	case "rotate-key":
		runRotateKey(args[1:])
	case "key":
		runKey(args[1:])
	case "t3-code":
		runT3Code(args[1:])
	case "snapshot":
		runSnapshot(args[1:])
	case "replay":
		runReplay(args[1:])
	case "models":
		runModels(args[1:])
	case "dashboard":
		runDashboard(args[1:])
	case "run":
		runRoutedCLI(args[1:])
	case "service":
		runService(args[1:])
	case "version", "-version", "--version":
		fmt.Printf("conduit %s\n", proxy.Version)
	case "help", "-h", "--help":
		printUsage()
	default:
		// Backwards compatibility: flag-only invocations (`conduit --upstream ...`) map to `serve`.
		if strings.HasPrefix(args[0], "-") {
			runServe(args)
			return
		}
		fmt.Fprintf(os.Stderr, "conduit: unknown command %q\n\n", args[0])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`Conduit, a multi-subscription AI pool router, burn-order controller, gateway & dashboard.

Usage:
  conduit [serve] [flags]         Start the gateway, pool controller, and minimalist dashboard
  conduit serve --demo            Preview the dashboard with synthetic multi-provider pools
  conduit init [--preset t3-code|local]
                                  Initialize ~/.config/conduit/config.yaml (default preset: t3-code)
  conduit doctor [--json]         Read-only health & configuration diagnostics
  conduit status [--json]         Show running gateway and subscription pool health
  conduit burn [--json]           Show automatic burn-order priorities, limits, and resets
  conduit explain <model>         Explain per-account model eligibility and next reset
  conduit preflight <model>       Check live or offline readiness (--client, --provider, --snapshot)
  conduit pin <account> [--credits] [--for 2h | --until-reset]
                                  Route a whole provider through one account
  conduit pause <account> [--for 2h | --until-reset]
                                  Take one account out of rotation
  conduit resume <account>        Put a paused account back
  conduit unpin [provider]        Remove a pin
  conduit auto [provider]         Remove every manual rule: back to the automatic order
  conduit clients [show|preview <file>|apply <file>]
                                  Inspect, preview, or apply client resource policies
  conduit traffic [--client c] [--status s] [--model m] [--limit 50]
                                  View recent request telemetry and latency percentiles
  conduit watch [list|add <model>|remove <model>]
                                  Manage one-shot model recovery watches
  conduit providers [list|rename <provider> <name>|reset <provider>]
                                  Set display names without changing provider IDs
  conduit accounts list [--archived]
                                  List accounts in the pool or in the archive
  conduit accounts rename <account> <name>
                                  Label a subscription account
  conduit accounts archive <account>   Take it out of the pool and keep the sign-in
  conduit accounts restore <account>   Return an archived account to the pool
  conduit accounts remove <account>    Permanently delete the saved sign-in
  conduit login <claude|codex|antigravity|xai> [--name label]
                                  Start OAuth sign-in via CLIProxyAPI
  conduit migrate --source DIR [--personal-client NAME] [--accounts DIR] [--stage NEW_DIR]
                                  Rehearse or stage a private offline migration
  conduit upgrade --from PATH --target PATH --sha256 HEX
                                  Verify and replace a stopped installation, keeping a backup
  conduit rollback --backup PATH --target PATH --sha256 HEX --current-sha256 HEX
                                  Verify both binaries and restore an earlier backup
  conduit reload                 Reload client keys, permissions, budgets and model routes
  conduit rotate-key <client> [--device name] [--apply]
                                  Preview or rotate a client credential and reload
  conduit key --client NAME [--device NAME] [--copy]
  conduit key <account> [--service conduit] [--copy]
                                  Read or copy a stored secret key (never passed on argv)
  conduit snapshot --output <file> Save a private snapshot for offline replay (0600, no overwrite)
  conduit replay <snapshot> [--settings <file>] [--at <RFC3339>]
                                  Evaluate a policy snapshot completely offline
  conduit models [--json]         List discovered models from Conduit
  conduit t3-code [--client NAME] [--device NAME] [--config PATH] [--copy]
                                  Generate T3 Code launch arguments without exposing a key
  conduit dashboard               Open the minimalist dashboard in your browser
  conduit run claude|codex [args] Launch a CLI session routed through Conduit
  conduit service install|uninstall|stop|restart|logs [lines]|status
                                  Manage start-on-login service (macOS/Linux)
  conduit version                 Print version and exit

Legacy single-upstream flags (v0.2.0 compatible):
  conduit --addr 127.0.0.1:8317 --upstream http://127.0.0.1:11434/v1 --allowed-origins ...
`)
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	envCfg := config.LoadFromEnv()

	configPath := fs.String("config", "", "Path to YAML config file (default: ~/.config/conduit/config.yaml if present)")
	demo := fs.Bool("demo", false, "Run the control plane & minimalist dashboard with synthetic multi-provider pool data")
	controlAddr := fs.String("control-addr", "", "Control API & dashboard bind address (default 127.0.0.1:8318 in config/demo mode)")
	drainSec := fs.Int("drain-seconds", -1, "Graceful shutdown drain timeout in seconds (0..300)")

	// v0.2.0 compatible flags
	addrFlag := fs.String("addr", envCfg.ListenAddr, "Listen address (loopback recommended, e.g. 127.0.0.1:8317)")
	upstreamFlag := endpointFlag(fs, "upstream", envCfg.UpstreamURL, "Upstream OpenAI/Anthropic-compatible base URL")
	originsFlag := fs.String("allowed-origins", strings.Join(envCfg.AllowedOrigins, ","), "Comma-separated browser CORS allowlist")
	modelsFlag := fs.String("models", strings.Join(envCfg.StaticModels, ","), "Optional comma-separated extra model IDs")
	showVersion := fs.Bool("version", false, "Print version and exit")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fatalf("serve: unexpected positional argument. Use --config for a configuration file.")
	}

	if *showVersion {
		fmt.Printf("conduit %s\n", proxy.Version)
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *demo {
		addr := strings.TrimSpace(*controlAddr)
		if addr == "" {
			addr = "127.0.0.1:8318"
		}
		if !(config.ControlListenerConfig{Addr: addr}).IsLoopback() {
			fatalf("demo control address must be loopback")
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			fatalf("cannot start the demo on %s: %v. Choose an unused loopback port with --control-addr", addr, err)
		}
		overridesDir := filepath.Join(config.DefaultStateDir(), "ui")
		uiMgr := ui.NewManager(overridesDir)
		opsSrv := ops.NewServer(ops.ServerOptions{UI: uiMgr, Demo: true})
		httpSrv := &http.Server{Addr: addr, Handler: opsSrv, ReadHeaderTimeout: 15 * time.Second}

		go func() {
			logger.Info("conduit demo dashboard listening",
				"url", "http://"+listener.Addr().String(),
				"ui_overrides", overridesDir,
				"version", proxy.Version,
			)
			if err := httpSrv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("demo server error", "err", err)
				os.Exit(1)
			}
		}()

		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		logger.Info("conduit demo stopped")
		return
	}

	// Determine whether to load a YAML FileConfig or fall back to v0.2.0 simple env/flag config.
	explicitSimple := flagVisited(fs, "upstream") || strings.TrimSpace(os.Getenv("CONDUIT_UPSTREAM_URL")) != ""
	resolvedConfigPath := strings.TrimSpace(*configPath)
	if resolvedConfigPath == "" && !explicitSimple {
		cand := config.DefaultConfigPath()
		if _, err := os.Stat(cand); !errors.Is(err, os.ErrNotExist) || strings.TrimSpace(os.Getenv("CONDUIT_CONFIG")) != "" {
			// A missing explicit config or unreadable default must not start
			// an unrelated simple gateway with different access rules.
			resolvedConfigPath = cand
		}
	}

	var original config.FileConfig
	var fc *config.FileConfig
	if resolvedConfigPath != "" {
		loaded, err := config.LoadFile(resolvedConfigPath)
		if err != nil {
			logger.Error("invalid config file", "path", resolvedConfigPath, "err", err)
			os.Exit(1)
		}
		fc = loaded
		original = *loaded
		if flagVisited(fs, "addr") {
			fc.Listeners.Local.Addr = strings.TrimSpace(*addrFlag)
		}
		if flagVisited(fs, "control-addr") {
			fc.Listeners.Control.Addr = strings.TrimSpace(*controlAddr)
		}
		if err := fc.Validate(); err != nil {
			logger.Error("invalid listener overrides", "err", err)
			os.Exit(1)
		}
	} else {
		envCfg.ListenAddr = strings.TrimSpace(*addrFlag)
		envCfg.UpstreamURL = strings.TrimRight(strings.TrimSpace(*upstreamFlag), "/")
		if strings.TrimSpace(*originsFlag) != "" {
			envCfg.AllowedOrigins = splitCSV(*originsFlag)
		}
		if strings.TrimSpace(*modelsFlag) != "" {
			envCfg.StaticModels = splitCSV(*modelsFlag)
		}
		if err := envCfg.Validate(); err != nil {
			logger.Error("invalid configuration", "err", err)
			os.Exit(1)
		}
		fc = config.FromSimpleConfig(envCfg)
		if strings.TrimSpace(*controlAddr) != "" {
			fc.Listeners.Control.Addr = strings.TrimSpace(*controlAddr)
			if !fc.Listeners.Control.IsLoopback() {
				fatalf("use a protected control listener in YAML for remote access")
			}
			dash := true
			fc.Listeners.Control.Dashboard = &dash
		}
	}

	if flagVisited(fs, "drain-seconds") && (*drainSec < 0 || *drainSec > 300) {
		fatalf("--drain-seconds must be between 0 and 300")
	}
	if *drainSec >= 0 {
		fc.Timeouts.DrainShutdown.Duration = time.Duration(*drainSec) * time.Second
	}

	if err := serveGateway(ctx, fc, original, logger); err != nil {
		logger.Error("gateway stopped", "err", err)
		os.Exit(1)
	}
	logger.Info("conduit stopped")
}

func serveGateway(parent context.Context, fc *config.FileConfig, original config.FileConfig, logger *slog.Logger) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	// Keep managed providers alive through draining. Startup failures must
	// also cancel and reap every child before returning to the command.
	managedCtx, managedCancel := context.WithCancel(context.Background())
	var managed []*service.ManagedUpstream
	defer func() {
		managedCancel()
		for _, sup := range managed {
			sup.Wait()
		}
	}()
	upstreamNames := make([]string, 0, len(fc.Upstreams))
	for name := range fc.Upstreams {
		upstreamNames = append(upstreamNames, name)
	}
	sort.Strings(upstreamNames)

	rtr, err := router.New(ctx, fc, nil)
	if err != nil {
		return fmt.Errorf("upstream router initialization failed: %w", err)
	}
	polMgr, err := policy.NewManager(ctx, fc, nil)
	if err != nil {
		return fmt.Errorf("client policy initialization failed: %w", err)
	}
	telStore := telemetry.NewStore(fc.StateDir)
	var cdTracker *proxy.CooldownTracker
	if fc.Cooldowns.PersistEnabled() && fc.StateDir != "" {
		cdTracker = proxy.NewPersistentCooldownTracker(fc.StateDir, nil)
	} else {
		cdTracker = proxy.NewCooldownTracker(nil)
	}

	// Start optional CLIProxyAPI pool burn-order controller if configured.
	var poolCtrl *pool.Controller
	var embedded *engine.Engine
	var engineDone <-chan struct{}
	for _, name := range upstreamNames {
		uc := fc.Upstreams[name]
		if uc.Kind == "cliproxyapi" && uc.PoolController != nil && uc.PoolController.Enabled {
			up, ok := rtr.Get(name)
			if !ok || (!uc.Embedded && up.ManagementKey == "") {
				logger.Warn("pool controller enabled without management_key; skipping", "upstream", name)
				continue
			}
			ps := pool.DefaultPolicySettings()
			ps.CodexCreditModels = []string{}
			if uc.PoolController.Interval.Duration >= 30*time.Second {
				ps.IntervalSeconds = int(uc.PoolController.Interval.Duration.Seconds())
			}
			if uc.PoolController.CreditModels != nil {
				ps.CodexCreditModels = append([]string(nil), (*uc.PoolController.CreditModels)...)
			}
			ps.ClaudeRequireExtraUsageDisabled = uc.PoolController.RequireClaudeExtraUsageDisabled()
			ps.ResetWindowAlerts = uc.PoolController.ResetWindowAlerts()
			if uc.PoolController.ResetWindowLeadMinutes > 0 {
				ps.ResetWindowMinutes = uc.PoolController.ResetWindowLeadMinutes
			}
			if uc.PoolController.ResetWindowMinRemainingPercent > 0 {
				ps.ResetMinRemainingPercent = uc.PoolController.ResetWindowMinRemainingPercent
			}
			var mgmt *pool.ManagementClient
			if uc.Embedded {
				// Some SDK OAuth handlers print credential paths directly. Serve
				// uses stderr for all operator diagnostics, so silence SDK stdout
				// for the lifetime of this command before starting any handlers.
				discard, openErr := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
				if openErr != nil {
					return errors.New("could not suppress provider output")
				}
				os.Stdout = discard
				embedded, err = engine.Start(managedCtx, uc.AuthDir, fc.Timeouts.ResponseHeader.Duration)
				if err != nil {
					return fmt.Errorf("embedded engine startup failed: %w", err)
				}
				up.Client = embedded.Client()
				mgmt = embedded.Management
				engineDone = embedded.Done()
				defer func() {
					if err := embedded.Close(); err != nil {
						logger.Error("embedded shutdown failed", "err", err)
					}
				}()
			} else {
				mgmt = pool.NewManagementClient(up.RootURL(""), up.ManagementKey, nil)
			}
			poolCtrl = pool.NewController(mgmt, ps, fc.StateDir, fc.Compat.SwitchboardAPI, logger, nil)
			if poolCtrl == nil {
				return errors.New("cannot restore pool state. Check the saved files before restarting")
			}
			poolCtrl.SetWatchCooldownCheck(func(model string) bool {
				active, _, _, _ := cdTracker.Active(model)
				return active
			})
			if embedded != nil {
				embedded.BindPool(poolCtrl)
			}
			if fc.Notifications.Desktop {
				poolCtrl.EnableDesktopAlerts()
			}
			logger.Info("pool burn-order controller configured", "upstream", name, "interval_sec", ps.IntervalSeconds)
			break
		}
	}

	var servers []*http.Server

	// 1. Primary local inference gateway
	localGW, err := proxy.NewGateway(proxy.GatewayOptions{
		Config:              fc,
		Router:              rtr,
		Policies:            polMgr,
		Cooldowns:           cdTracker,
		Telemetry:           telStore,
		Pool:                poolCtrl,
		Logger:              logger,
		AllowedOrigins:      fc.Listeners.Local.CORS.AllowedOrigins,
		AllowPrivateNetwork: fc.Listeners.Local.CORS.AllowPrivateNetwork,
		RequireAuth:         fc.Listeners.Local.RequireAuth,
		MaxBodyBytes:        fc.Listeners.Local.MaxBodyBytes,
	})
	if err != nil {
		return fmt.Errorf("gateway init failed: %w", err)
	}
	localHTTP := &http.Server{Addr: fc.Listeners.Local.Addr, Handler: localGW, ReadHeaderTimeout: 15 * time.Second}
	servers = append(servers, localHTTP)

	// 2. Optional restricted listeners (for Tailscale / remote app clients)
	for _, rl := range fc.Listeners.Restricted {
		reqAuth := true
		if rl.RequireAuth != nil {
			reqAuth = *rl.RequireAuth
		}
		rgw, err := proxy.NewGateway(proxy.GatewayOptions{
			Config:              fc,
			Router:              rtr,
			Policies:            polMgr,
			Cooldowns:           cdTracker,
			Telemetry:           telStore,
			Pool:                poolCtrl,
			Logger:              logger,
			AllowedOrigins:      rl.CORS.AllowedOrigins,
			AllowPrivateNetwork: rl.CORS.AllowPrivateNetwork,
			RequireAuth:         reqAuth,
			Restricted:          true,
			MaxBodyBytes:        rl.MaxBodyBytes,
		})
		if err != nil {
			return fmt.Errorf("restricted listener %q: %w", rl.Name, err)
		}
		rHTTP := &http.Server{Addr: rl.Addr, Handler: rgw, ReadHeaderTimeout: 15 * time.Second}
		servers = append(servers, rHTTP)

	}

	// 3. Control plane API + minimalist embedded dashboard
	var reload func(context.Context) error
	if original.ConfigPath != "" {
		reload = configReloader(original, polMgr, rtr, logger)
	}
	// All control listeners share a single alert evaluator and delivery queue.
	var alertManager *alerts.Manager
	if fc.StateDir != "" {
		alertManager, err = alerts.Open(fc.StateDir)
		if err != nil {
			logger.Warn("Alert rules are unavailable. Check state/alerts.json and its permissions.")
		}
	}
	uiByDir := make(map[string]*ui.Manager)
	for i, c := range fc.Listeners.Controls() {
		if c.Addr == "" {
			continue
		}
		control := *c
		localConfig := *fc
		localConfig.Listeners.Control = control
		var localReload func(context.Context) error
		if i == 0 && control.IsLoopback() && control.CloudflareAccess == nil && !control.ReadOnly {
			localReload = reload
		}

		var uiMgr *ui.Manager
		if control.DashboardEnabled() {
			uiMgr = uiByDir[control.UIOverridesDir]
			if uiMgr == nil {
				uiMgr = ui.NewManager(control.UIOverridesDir)
				uiByDir[control.UIOverridesDir] = uiMgr
			}
		}
		opsSrv := ops.NewServer(ops.ServerOptions{
			Config:            &localConfig,
			Alerts:            alertManager,
			AllowAlertChanges: i == 0 && control.IsLoopback() && control.CloudflareAccess == nil && !control.ReadOnly,
			Reload:            localReload,
			Router:            rtr,
			Policies:          polMgr,
			Cooldowns:         cdTracker,
			Telemetry:         telStore,
			Pool:              poolCtrl,
			UI:                uiMgr,
		})
		defer opsSrv.Close()
		ctrlHandler, err := ingress.ProtectControl(ctx, control, opsSrv)
		if err != nil {
			return fmt.Errorf("control access initialization failed: %w", err)
		}
		var tlsReloader *ingress.CertReloader
		if tlsCfg := control.TLS; tlsCfg != nil {
			reloader, err := ingress.NewCertReloader(tlsCfg.CertFile, tlsCfg.KeyFile, tlsCfg.TLSJSONFile, nil)
			if err != nil {
				return fmt.Errorf("control TLS init failed: %w", err)
			}
			tlsReloader = reloader
		}
		ctrlHTTP := &http.Server{Addr: control.Addr, Handler: ctrlHandler, ReadHeaderTimeout: 15 * time.Second}
		if tlsReloader != nil {
			ctrlHTTP.TLSConfig = tlsReloader.TLSConfig()
		}
		servers = append(servers, ctrlHTTP)
	}

	// Bind the complete listener set before serving traffic or launching
	// managed processes. A busy control port must not leave a partial gateway.
	listeners := make([]net.Listener, 0, len(servers))
	for _, srv := range servers {
		listener, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			return fmt.Errorf("listen on %s: %w", srv.Addr, err)
		}
		defer listener.Close()
		listeners = append(listeners, listener)
	}
	for _, name := range upstreamNames {
		uc := fc.Upstreams[name]
		if uc.Managed {
			supArgs := append([]string(nil), uc.Args...)
			if uc.Config != "" && len(supArgs) == 0 {
				supArgs = []string{"--config", uc.Config}
			}
			bin := uc.Binary
			if bin == "" && uc.Kind == "cliproxyapi" {
				bin = "cliproxyapi"
			}
			sup := &service.ManagedUpstream{Name: name, Binary: bin, Args: supArgs, Log: logger}
			if err := sup.Start(managedCtx); err != nil {
				return fmt.Errorf("start managed upstream %q: %w", name, err)
			}
			managed = append(managed, sup)
		}
	}

	if reload != nil {
		listenReload(ctx, reload)
	}
	var background sync.WaitGroup
	if alertManager != nil {
		background.Go(func() { alertManager.Run(ctx, poolCtrl, telStore, logger) })
	}
	if poolCtrl != nil {
		background.Add(1)
		go func() { defer background.Done(); poolCtrl.Run(ctx) }()
		if fc.Notifications.Desktop {
			background.Add(1)
			go func() { defer background.Done(); notify.Run(ctx, poolCtrl, fc.StateDir, logger) }()
		}
	}
	failures := make(chan error, len(servers))
	for i, srv := range servers {
		listener := listeners[i]
		role := "control"
		if i == 0 {
			role = "gateway"
		} else if i <= len(fc.Listeners.Restricted) {
			role = "restricted:" + fc.Listeners.Restricted[i-1].Name
		}
		logger.Info("conduit listener active", "role", role, "addr", listener.Addr().String(), "tls", srv.TLSConfig != nil)
		go func() {
			var err error
			if srv.TLSConfig != nil {
				err = srv.ServeTLS(listener, "", "")
			} else {
				err = srv.Serve(listener)
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				failures <- fmt.Errorf("listener %s: %w", srv.Addr, err)
			}
		}()
	}

	telStore.RecordActivity(telemetry.ActivityEvent{
		Severity: "info",
		Category: "system",
		Title:    fmt.Sprintf("Conduit %s started", proxy.Version),
		Detail:   fmt.Sprintf("Gateway %s · %d upstream(s)", fc.Listeners.Local.Addr, len(fc.Upstreams)),
	})

	var failure error
	select {
	case <-ctx.Done():
	case <-engineDone:
		failure = errors.New("embedded engine stopped unexpectedly")
	case failure = <-failures:
	}
	stop()

	// Graceful bounded stream draining: stop admitting new requests, wait for active streams.
	drainTimeout := fc.Timeouts.DrainShutdown.Duration
	if drainTimeout < 0 {
		drainTimeout = 30 * time.Second
	}
	polMgr.SetDraining(true)
	if active := polMgr.ActiveRequests(); active > 0 && drainTimeout > 0 {
		logger.Info("draining active streams before shutdown", "active", active, "timeout", drainTimeout.String())
		deadline := time.Now().Add(drainTimeout)
		for time.Now().Before(deadline) && polMgr.ActiveRequests() > 0 {
			time.Sleep(150 * time.Millisecond)
		}
		if rem := polMgr.ActiveRequests(); rem > 0 {
			logger.Warn("drain deadline reached with streams still active", "remaining", rem)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, srv := range servers {
		wg.Add(1)
		go func(s *http.Server) {
			defer wg.Done()
			_ = s.Shutdown(shutdownCtx)
		}(srv)
	}
	wg.Wait()
	stopped := make(chan struct{})
	go func() { background.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-shutdownCtx.Done():
		logger.Warn("background shutdown deadline reached")
	}
	polMgr.Flush()
	telStore.Flush()
	return failure
}

func writeStarterConfig(path string, data []byte, force bool) error {
	if !force {
		return writeExclusiveSnapshot(path, data)
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return writeExclusiveSnapshot(path, data)
	}
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("config.yaml must be a regular file")
	}
	return replacePrivateFile(path, info, data)
}

func runInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	preset := fs.String("preset", "t3-code", "Starter preset: t3-code | local")
	stateDir := fs.String("state-dir", config.DefaultStateDir(), "External state & configuration directory")
	force := fs.Bool("force", false, "Overwrite existing config.yaml")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fatalf("init: unexpected positional arguments (use --preset t3-code or --preset local)")
	}
	if *preset != "t3-code" && *preset != "local" {
		fatalf("init: unknown preset %q (choose t3-code or local)", *preset)
	}

	dir := config.ExpandPath(*stateDir)
	cfgPath := filepath.Join(dir, "config.yaml")
	uiDir := filepath.Join(dir, "ui")

	if info, err := os.Lstat(cfgPath); err == nil {
		if !*force {
			fmt.Printf("Config already exists at %s (pass --force to overwrite).\n", cfgPath)
			return
		}
		if !info.Mode().IsRegular() {
			fatalf("config.yaml must be a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fatalf("inspect config: %v", err)
	}
	if err := statefile.EnsureStorage(dir); err != nil {
		fatalf("create state dir: %v", err)
	}
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		fatalf("create ui dir: %v", err)
	}

	var yamlText string
	if *preset == "local" {
		yamlText = fmt.Sprintf(`version: 1
state_dir: %q

listeners:
  local:
    addr: "127.0.0.1:8317"
    cors:
      allowed_origins:
        - "http://localhost:3000"
        - "http://127.0.0.1:3000"
  control:
    addr: "127.0.0.1:8318"
    dashboard: true

upstreams:
  ollama:
    kind: ollama
    url: "http://127.0.0.1:11434/v1"

routes:
  - match: ["*"]
    upstream: ollama
`, dir)
	} else {
		keyRef := initClientKeyRef(dir)
		yamlText = fmt.Sprintf(`version: 1
state_dir: %q

listeners:
  local:
    addr: "127.0.0.1:8317"
    require_auth: true
    max_body_bytes: 134217728
    cors:
      allowed_origins:
        - "http://localhost:3000"
        - "http://127.0.0.1:3000"
  control:
    addr: "127.0.0.1:8318"
    dashboard: true
    ui_overrides_dir: %q

timeouts:
  response_header: 60s
  stream_idle: 15m
  drain_shutdown: 30s

upstreams:
  cliproxy:
    kind: cliproxyapi
    embedded: true
    pool_controller:
      enabled: true
      interval: 180s
      credit_models: []
      claude_require_extra_usage_disabled: true
      reset_window_alerts: true
      reset_window_lead_minutes: 120
      reset_window_min_remaining_percent: 20

routes:
  - match: ["*"]
    upstream: cliproxy

resources:
  max_concurrent: 16
  interactive_reserved: 4

clients:
  personal:
    key: %q
    interactive: true
    allow_websockets: true
    compress_tool_images: true
    allow_device_header: true
    allow_thread_header: true
    credits: inherit
`, dir, uiDir, keyRef)
	}

	if err := writeStarterConfig(cfgPath, []byte(yamlText), *force); err != nil {
		fatalf("write config: %v", err)
	}

	fmt.Printf("Wrote starter config: %s\n", cfgPath)
	if *preset == "local" {
		fmt.Println("Using Ollama at http://127.0.0.1:11434/v1 without client authentication.")
	} else {
		fmt.Println("Using the embedded subscription engine. Run conduit login <provider> after starting Conduit.")
		fmt.Println("To copy the gateway key, use conduit key --client personal --copy with this configuration.")
	}
	fmt.Println("\nNext steps:")
	fmt.Println("  1. Start Conduit with conduit serve, or use conduit service install to start at login on macOS or Linux.")
	fmt.Println("  2. In another terminal, open the dashboard with conduit dashboard.")
	if *preset != "local" {
		fmt.Println("  3. For T3 Code, run conduit t3-code and paste the result into Codex > Launch arguments.")
	}
}

func initClientKeyRef(dir string) string {
	ctx := context.Background()
	keyRef := "store:conduit/client-api-key"
	if created, err := secrets.EnsureKey(ctx, "conduit", "client-api-key"); err == nil {
		if created {
			fmt.Println("Created OS secret store key: conduit/client-api-key")
		}
	} else {
		// Fallback for headless environments without Keychain/Secret Service
		keyFile := filepath.Join(dir, "client.key")
		if info, statErr := os.Lstat(keyFile); errors.Is(statErr, os.ErrNotExist) {
			k, err := secrets.GenerateHexKey()
			if err != nil {
				fatalf("generate client key: %v", err)
			}
			if err = writeExclusiveSnapshot(keyFile, []byte(k+"\n")); err != nil {
				fatalf("save client key: %v", err)
			}
		} else if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			fatalf("client.key must be a private regular file")
		}
		if _, err := secrets.Resolve(ctx, "file:"+keyFile); err != nil {
			fatalf("client key unavailable")
		}
		keyRef = "file:" + keyFile
		fmt.Printf("OS secret store unavailable; saved key to %s (mode 0600)\n", keyFile)
	}
	return keyRef
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgFlag := fs.String("config", config.DefaultConfigPath(), "Config file path")
	asJSON := fs.Bool("json", false, "Output JSON report")
	_ = fs.Parse(args)

	type check struct {
		Name    string `json:"name"`
		Status  string `json:"status"` // ok | warn | error
		Message string `json:"message"`
		Repair  string `json:"repair,omitempty"`
	}

	var checks []check
	errCount := 0
	warnCount := 0
	add := func(name, status, msg, repair string) {
		checks = append(checks, check{Name: name, Status: status, Message: msg, Repair: repair})
		if status == "error" {
			errCount++
		} else if status == "warn" {
			warnCount++
		}
	}

	fc, err := config.LoadFile(*cfgFlag)
	if err != nil {
		add("config", "warn", fmt.Sprintf("No valid config at %s (%v)", *cfgFlag, err), "Run: conduit init --preset t3-code")
	} else {
		add("config", "ok", fmt.Sprintf("Loaded valid config (%d upstream(s), %d client(s))", len(fc.Upstreams), len(fc.Clients)), "")
		ctx := context.Background()
		upNames := make([]string, 0, len(fc.Upstreams))
		for name := range fc.Upstreams {
			upNames = append(upNames, name)
		}
		sort.Strings(upNames)
		for _, name := range upNames {
			up := fc.Upstreams[name]
			if up.Embedded {
				add("upstream:"+name, "ok", "Embedded CLIProxyAPI configured", "")
				if err := engine.CheckEnvironment(); err != nil {
					add("engine:environment", "error", err.Error(), "Remove the override from the service environment")
				}
				if err := engine.CheckAccountDir(up.AuthDir); err != nil && !errors.Is(err, os.ErrNotExist) {
					add("engine:accounts", "error", err.Error(), "Check auth_dir and account file permissions")
				}
				continue
			}
			var resolvedKey string
			if up.APIKey != "" {
				if val, err := secrets.Resolve(ctx, up.APIKey); err != nil {
					add("secret:upstream:"+name, "error", "Could not resolve upstream api_key", "Check OS Keychain or secret reference")
				} else {
					resolvedKey = val
					add("secret:upstream:"+name, "ok", "Resolved upstream api_key", "")
				}
			}
			if up.ManagementKey != "" {
				if _, err := secrets.Resolve(ctx, up.ManagementKey); err != nil {
					add("secret:mgmt:"+name, "error", "Could not resolve upstream management_key", "Check OS Keychain or secret reference")
				} else {
					add("secret:mgmt:"+name, "ok", "Resolved upstream management_key", "")
				}
			}
			// Probe upstream health/models without polling provider allowances.
			probeURL := strings.TrimRight(up.URL, "/") + "/models"
			if up.Kind == "cliproxyapi" && !strings.HasSuffix(strings.TrimRight(up.URL, "/"), "/v1") {
				probeURL = strings.TrimRight(up.URL, "/") + "/v1/models"
			}
			probeClient := cliHTTPClient(2 * time.Second)
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
			if resolvedKey != "" {
				req.Header.Set("Authorization", "Bearer "+resolvedKey)
			}
			resp, pErr := probeClient.Do(req)
			if pErr != nil {
				add("upstream:"+name, "warn", fmt.Sprintf("Upstream %s is unreachable", name), "Ensure upstream service is running")
			} else {
				_ = resp.Body.Close()
				status := "ok"
				repair := ""
				if resp.StatusCode >= 300 {
					status = "warn"
					repair = "Verify upstream URL and api_key"
				}
				add("upstream:"+name, status, fmt.Sprintf("Reachable (HTTP %d)", resp.StatusCode), repair)
			}
		}
		clientNames := make([]string, 0, len(fc.Clients))
		for name := range fc.Clients {
			clientNames = append(clientNames, name)
		}
		sort.Strings(clientNames)
		for _, name := range clientNames {
			cl := fc.Clients[name]
			if cl.Key != "" {
				if _, err := secrets.Resolve(ctx, cl.Key); err != nil {
					add("secret:client:"+name, "error", fmt.Sprintf("Could not resolve client %q key", name), "Provision key in OS secret store")
				} else {
					add("secret:client:"+name, "ok", fmt.Sprintf("Resolved client %q key", name), "")
				}
			}
			for device, ref := range cl.DeviceKeys {
				label := "secret:device:" + name + ":" + device
				if secret, err := secrets.Resolve(ctx, ref); err != nil || secret == "" {
					add(label, "error", "Device key unavailable", "Provision the device key")
				} else {
					add(label, "ok", "Resolved device key", "")
				}
			}
			if cl.UpstreamKey != "" {
				if _, err := secrets.Resolve(ctx, cl.UpstreamKey); err != nil {
					add("secret:client-upstream:"+name, "error", fmt.Sprintf("Could not resolve client %q upstream_key", name), "Provision upstream key in OS secret store")
				} else {
					add("secret:client-upstream:"+name, "ok", fmt.Sprintf("Resolved client %q upstream_key", name), "")
				}
			}
		}
	}

	gwAddr := "127.0.0.1:8317"
	ctrlAddr := "127.0.0.1:8318"
	if fc != nil {
		gwAddr = dialAddress(fc.Listeners.Local.Addr)
		if fc.Listeners.Control.Addr != "" {
			ctrlAddr = dialAddress(fc.Listeners.Control.Addr)
		}
	}

	httpClient := cliHTTPClient(2 * time.Second)
	if resp, err := httpClient.Get("http://" + gwAddr + "/healthz"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			add("gateway", "warn", fmt.Sprintf("Gateway health returned HTTP %d", resp.StatusCode), "Verify the local gateway listener")
		} else {
			add("gateway", "ok", "Gateway responding at http://"+gwAddr, "")
		}
	} else {
		add("gateway", "warn", "Gateway not running at http://"+gwAddr, "Run: conduit serve  or  conduit service install")
	}

	ctrlScheme := "http"
	if fc != nil && fc.Listeners.Control.TLS != nil {
		ctrlScheme = "https"
	}
	if resp, err := httpClient.Get(ctrlScheme + "://" + ctrlAddr + "/api/v1/health"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			add("control", "warn", fmt.Sprintf("Control health returned HTTP %d", resp.StatusCode), "Verify control access and listener settings")
		} else {
			add("control", "ok", "Control API & dashboard responding at "+ctrlScheme+"://"+ctrlAddr, "")
		}
	} else {
		add("control", "warn", "Control API not running at "+ctrlScheme+"://"+ctrlAddr, "Run: conduit serve")
	}

	inst, running, svcPath := service.Status(context.Background())
	if running {
		add("service", "ok", "Login service active ("+svcPath+")", "")
	} else if inst {
		add("service", "warn", "Login service installed but not active ("+svcPath+")", "Stop any foreground instance before running conduit service install")
	} else if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		add("service", "ok", "Start at login is optional and currently off", "")
	} else {
		add("service", "ok", "Run Conduit in the foreground on this platform", "")
	}

	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
			"errors":   errCount,
			"warnings": warnCount,
			"checks":   checks,
		})
	} else {
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		for _, c := range checks {
			_, _ = fmt.Fprintf(tw, "[%s]\t%s\t%s\n", strings.ToUpper(c.Status), c.Name, c.Message)
			if c.Repair != "" {
				_, _ = fmt.Fprintf(tw, "\t\t↳ %s\n", c.Repair)
			}
		}
		_ = tw.Flush()
	}

	if errCount > 0 {
		os.Exit(1)
	}
}

func runStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	_ = fs.Parse(args)

	raw := mustGET(strings.TrimRight(*ctrl, "/") + "/api/v1/health")
	if *asJSON {
		fmt.Println(string(raw))
		return
	}
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	b, _ := json.MarshalIndent(payload, "", "  ")
	fmt.Println(string(b))
}

func runBurn(args []string) {
	fs := flag.NewFlagSet("burn", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	_ = fs.Parse(args)

	raw := mustGET(strings.TrimRight(*ctrl, "/") + "/api/v1/usage")
	if *asJSON {
		fmt.Println(string(raw))
		return
	}
	var resp struct {
		ProviderNames pool.ProviderNames   `json:"providerNames"`
		Accounts      []pool.AccountStatus `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		fatalf("decode usage: %v", err)
	}
	if len(resp.Accounts) == 0 {
		fmt.Println("No pooled subscription accounts reported yet.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROVIDER\tACCOUNT\tSTATE\tPRIO\t5H USED\tWEEKLY\tREASON")
	for _, a := range resp.Accounts {
		s5 := "Unknown"
		if a.Usage != nil && a.Usage.Session != nil {
			s5 = fmt.Sprintf("%.0f%%", a.Usage.Session.UsedPercent)
		}
		wk := "Unknown"
		if a.Usage != nil && a.Usage.Weekly != nil {
			wk = fmt.Sprintf("%.0f%%", a.Usage.Weekly.UsedPercent)
		}
		label := a.DisplayName
		if label == "" {
			label = a.Name
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\tP%d\t%s\t%s\t%s\n", providerText(resp.ProviderNames, a.Provider), label, a.State, a.Priority, s5, wk, a.Reason)
	}
	_ = tw.Flush()
}

func runExplain(args []string) {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Control API origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	flagArgs, posArgs := splitOverrideArgs(args, map[string]bool{"control": true})
	_ = fs.Parse(flagArgs)
	if len(posArgs) != 1 || strings.TrimSpace(posArgs[0]) == "" {
		fatalf("usage: conduit explain <model> [--json] [--control URL]")
	}
	targetModel := strings.TrimSpace(posArgs[0])

	raw := mustGET(strings.TrimRight(*ctrl, "/") + "/api/v1/availability")
	var resp struct {
		ProviderNames pool.ProviderNames       `json:"providerNames"`
		Models        []pool.ModelAvailability `json:"models"`
		Cooldowns     []proxy.CooldownInfo     `json:"cooldowns"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		fatalf("decode availability: %v", err)
	}
	holds := make(map[string]proxy.CooldownInfo, len(resp.Cooldowns))
	for _, cd := range resp.Cooldowns {
		holds[cd.Model] = cd
	}
	hold, cooling := holds[targetModel]
	var m pool.ModelAvailability
	for _, item := range resp.Models {
		if item.ID == targetModel {
			m = item
			break
		}
	}
	if m.ID == "" {
		if !cooling {
			fatalf("model %q not found in cached availability catalog", targetModel)
		}
		// External routes can be held without a matching account catalog entry.
		m.ID, m.Accounts = targetModel, []pool.ModelAccountDecision{}
	}
	if cooling {
		m.State, m.ReasonCode = "unavailable", "cooldown"
		m.Reason = fmt.Sprintf("Model is cooling down (%s).", hold.Reason)
		m.PrimaryAccount = ""
	}
	alternatives := m.Alternatives[:0]
	for _, id := range m.Alternatives {
		if _, held := holds[id]; !held {
			alternatives = append(alternatives, id)
		}
	}
	m.Alternatives = alternatives
	if *asJSON {
		b, _ := json.MarshalIndent(struct {
			pool.ModelAvailability
			RetryAfterSeconds int    `json:"retryAfterSeconds,omitempty"`
			CooldownUntil     string `json:"cooldownUntil,omitempty"`
		}{m, hold.RetryAfterSec, hold.Until}, "", "  ")
		fmt.Println(string(b))
		return
	}
	label := firstNonEmpty(providerText(resp.ProviderNames, m.Provider), "gateway")
	fmt.Printf("%s (%s): %s. %s\n", m.ID, label, strings.ToUpper(m.State), m.Reason)
	printRetryTime(hold.RetryAfterSec, hold.Until)
	if cooling && len(m.Accounts) != 0 {
		fmt.Println("  Account eligibility after the gateway cooldown")
	}
	for _, a := range m.Accounts {
		fmt.Printf("  P%-4d %-24s eligible=%-5v (%s) %s\n", a.Priority, firstNonEmpty(a.DisplayName, a.Account), a.Eligible, a.ReasonCode, a.Explanation)
	}
	if len(m.Alternatives) > 0 {
		fmt.Printf("Alternatives: %s\n", strings.Join(m.Alternatives, ", "))
	}
}

func runModels(args []string) {
	fs := flag.NewFlagSet("models", flag.ExitOnError)
	gw := endpointFlag(fs, "gateway", defaultGatewayURL(), "Gateway origin")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	_ = fs.Parse(args)

	target := strings.TrimRight(*gw, "/") + "/v1/models"
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		fatalf("invalid gateway URL")
	}
	if token := resolveCLIGatewayToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	raw, status, err := doCLIRequest(req, 5*time.Second)
	if err != nil {
		fatalf("gateway: %v", err)
	}
	if status < 200 || status >= 300 {
		fatalf("gateway: %s", extractAPIError(raw))
	}
	if *asJSON {
		fmt.Println(string(raw))
		return
	}
	var parsed struct {
		Data []struct {
			ID      string `json:"id"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		fatalf("decode models: %v", err)
	}
	for _, m := range parsed.Data {
		fmt.Printf("%-36s %s\n", m.ID, m.OwnedBy)
	}
}

func resolveCLIGatewayToken() string {
	if env := strings.TrimSpace(os.Getenv("CONDUIT_API_KEY")); env != "" {
		return env
	}
	ctx := context.Background()
	fc, err := config.LoadFile(config.DefaultConfigPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	ref := "store:conduit/client-api-key"
	if fc == nil && (os.Getenv("CONDUIT_CLIENT") != "" || os.Getenv("CONDUIT_DEVICE") != "") {
		return ""
	}
	if fc != nil {
		name := os.Getenv("CONDUIT_CLIENT")
		if name == "" {
			name = fc.Listeners.Local.DefaultClient
		}
		if name == "" {
			name = "personal"
		}
		c, ok := fc.Clients[name]
		if !ok {
			return ""
		}
		ref = c.Key
		if device := os.Getenv("CONDUIT_DEVICE"); device != "" {
			ref = c.DeviceKeys[device]
			if ref == "" {
				return ""
			}
		}
	}
	if token, err := secrets.Resolve(ctx, ref); err == nil && token != "" {
		return token
	}
	return ""
}

func runDashboard(args []string) {
	fs := flag.NewFlagSet("dashboard", flag.ExitOnError)
	target := endpointFlag(fs, "url", defaultControlURL(), "Dashboard URL")
	_ = fs.Parse(args)

	u, err := launchURL(*target)
	if err != nil {
		fatalf("invalid dashboard URL. Use HTTP or HTTPS without credentials")
	}
	fallback := func() {
		if _, ok := config.ParseHTTPOrigin(*target); ok {
			fmt.Println("Open in browser:", *target)
		} else {
			fmt.Println("Open the configured dashboard URL in your browser.")
		}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u.String())
	case "linux":
		cmd = exec.Command("xdg-open", u.String())
	default:
		fallback()
		return
	}
	if err := cmd.Start(); err != nil {
		fallback()
	}
}

func runRoutedCLI(args []string) {
	if len(args) < 1 {
		fatalf("usage: conduit run claude|codex [args...]")
	}
	target := args[0]
	cliArgs := args[1:]
	u, err := launchURL(defaultGatewayURL())
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		fatalf("invalid gateway URL. Use an HTTP or HTTPS base without credentials, query or fragment")
	}
	baseURL := u.String()
	origin := u.Scheme + "://" + u.Host
	token := resolveCLIGatewayToken()
	switch target {
	case "claude":
		bin, err := exec.LookPath("claude")
		if err != nil {
			fatalf("claude CLI not found on PATH")
		}
		env := filterEnv(os.Environ(), "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL")
		env = append(env, "ANTHROPIC_BASE_URL="+baseURL)
		if token != "" {
			env = append(env, "ANTHROPIC_AUTH_TOKEN="+token)
		}
		fmt.Fprintf(os.Stderr, "conduit: routing claude -> %s\n", origin)
		execChild(bin, cliArgs, env)

	case "codex":
		bin, err := exec.LookPath("codex")
		if err != nil {
			fatalf("codex CLI not found on PATH")
		}
		overrideArgs := []string{
			"-c", `model_provider="conduit"`,
			"-c", `model_providers.conduit.name="Conduit"`,
			"-c", fmt.Sprintf(`model_providers.conduit.base_url="%s/v1"`, baseURL),
			"-c", `model_providers.conduit.wire_api="responses"`,
			"-c", `model_providers.conduit.supports_websockets=true`,
		}
		env := filterEnv(os.Environ(), "OPENAI_API_KEY")
		if token != "" {
			env = append(env, "OPENAI_API_KEY="+token)
			overrideArgs = append(overrideArgs, "-c", `model_providers.conduit.env_key="OPENAI_API_KEY"`)
		}
		finalArgs := append(overrideArgs, cliArgs...)
		fmt.Fprintf(os.Stderr, "conduit: routing codex -> %s\n", origin)
		execChild(bin, finalArgs, env)

	default:
		fatalf("unsupported CLI %q (expected claude or codex)", target)
	}
}

func runService(args []string) {
	if len(args) < 1 {
		fatalf("usage: conduit service install|uninstall|stop|restart|logs [lines]|status")
	}
	if args[0] != "install" && (args[0] != "logs" && len(args) > 1 || len(args) > 2) {
		fatalf("service: unexpected positional argument")
	}
	ctx := context.Background()
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("service install", flag.ExitOnError)
		cfgFlag := fs.String("config", config.DefaultConfigPath(), "Config file path")
		_ = fs.Parse(args[1:])
		if fs.NArg() != 0 {
			fatalf("service install: unexpected positional argument. Use --config for a configuration file.")
		}
		cfg, err := config.LoadFile(*cfgFlag)
		if errors.Is(err, os.ErrNotExist) {
			fatalf("config file %s not found. Run `conduit init` first.", *cfgFlag)
		}
		if err != nil {
			// YAML decoder errors can contain values from the configuration.
			fatalf("service install: cannot read or validate config %q. Check the file and its permissions.", *cfgFlag)
		}
		exe, err := os.Executable()
		if err != nil {
			fatalf("resolve executable: %v", err)
		}
		path, err := service.Install(ctx, exe, cfg.ConfigPath, cfg.StateDir)
		if err != nil {
			fatalf("service install: %v", err)
		}
		fmt.Printf("Installed and started login service: %s\n", path)
	case "uninstall":
		if err := service.Uninstall(ctx); err != nil {
			fatalf("service uninstall: %v", err)
		}
		fmt.Println("Uninstalled Conduit login service.")
	case "stop":
		if err := service.Stop(ctx); err != nil {
			fatalf("service stop: %v", err)
		}
		fmt.Println("Stopped Conduit login service.")
	case "restart":
		if err := service.Restart(ctx); err != nil {
			fatalf("service restart: %v", err)
		}
		fmt.Println("Restarted Conduit login service.")
	case "logs":
		lines := 100
		if len(args) > 1 {
			n, err := strconv.Atoi(strings.TrimSpace(args[1]))
			if err != nil || n <= 0 {
				fatalf("usage: conduit service logs [lines]")
			}
			lines = n
		}
		out, err := service.Logs(ctx, lines)
		if err != nil {
			fatalf("service logs: %v", err)
		}
		fmt.Print(out)
	case "status":
		inst, running, path := service.Status(ctx)
		fmt.Printf("installed=%v running=%v path=%s\n", inst, running, path)
	default:
		fatalf("unknown service subcommand %q (expected install|uninstall|stop|restart|logs|status)", args[0])
	}
}

func execChild(bin string, args, env []string) {
	cmd := exec.Command(bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		fatalf("%v", err)
	}
}

func filterEnv(env []string, drop ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		keep := true
		for _, k := range drop {
			if strings.HasPrefix(kv, k+"=") {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, kv)
		}
	}
	return out
}

func mustGET(targetURL string) []byte {
	raw, status, err := httpGET(targetURL, 5*time.Second)
	if err != nil {
		fatalf("control: %v", err)
	}
	if status < 200 || status >= 300 {
		fatalf("control: %s", extractAPIError(raw))
	}
	return raw
}

func flagVisited(fs *flag.FlagSet, name string) bool {
	visited := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			visited = true
		}
	})
	return visited
}

func splitCSV(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "conduit: "+format+"\n", args...)
	os.Exit(1)
}
