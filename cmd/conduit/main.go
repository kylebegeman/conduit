package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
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
	case "setup":
		runSetup(args[1:])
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
	case "resets":
		runResets(args[1:])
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
		printUsage(os.Stdout)
	default:
		// Backwards compatibility: flag-only invocations (`conduit --upstream ...`) map to `serve`.
		if strings.HasPrefix(args[0], "-") {
			runServe(args)
			return
		}
		fatalf("%s", unknownCommand(args[0]))
	}
}

func runServe(args []string) {
	if terminal(os.Stderr) {
		serve(args, os.Stderr)
		return
	}
	serve(args, nil)
}

// serve runs Conduit until it is told to stop. A person at a terminal is also told there, in
// plain lines, where to go next as soon as Conduit can answer.
func serve(args []string, person io.Writer) {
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
		opsSrv := ops.NewServer(ops.ServerOptions{UI: uiMgr, Demo: true, Command: runCommand(), DemoAddr: listener.Addr().String()})
		httpSrv := &http.Server{Addr: addr, Handler: opsSrv, ReadHeaderTimeout: 15 * time.Second}

		if person != nil {
			fmt.Fprintf(person, "The demo is at http://%s. It runs for as long as this window is open.\n", listener.Addr())
		}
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
		loaded, err := config.LoadForServing(resolvedConfigPath)
		if err != nil {
			logger.Error("invalid config file", "path", resolvedConfigPath, "err", err)
			os.Exit(1)
		}
		warnUnknown(logger, loaded)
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

	ready := func() {
		if person != nil {
			writeStarting(person, fc)
		}
	}
	if err := serveGateway(ctx, fc, original, logger, ready); err != nil {
		logger.Error("gateway stopped", "err", err)
		os.Exit(1)
	}
	logger.Info("conduit stopped")
}

// serveGateway calls ready once nothing can stop the start any more, before the first answer.
func serveGateway(parent context.Context, fc *config.FileConfig, original config.FileConfig, logger *slog.Logger, ready func()) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	// Both come before anything reads or rewrites saved state, so a start that cannot go
	// ahead leaves the Conduit that is running alone.
	release, err := holdState(ctx, fc.StateDir, logger)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer release()
	// Bind the complete listener set before serving traffic or launching
	// managed processes. A busy control port must not leave a partial gateway.
	listeners, err := openListeners(fc, original)
	if err != nil {
		return err
	}
	defer closeAll(listeners)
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
		return fmt.Errorf("client policy initialization failed: %w%s", err, missingKeyHint(fc))
	}
	polMgr.LogTo(logger)
	warnShortKeys(logger, polMgr)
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
			ps.UseBankedResets = uc.PoolController.UseBankedResets
			if uc.PoolController.BankedResetLeadMinutes > 0 {
				ps.BankedResetLeadMinutes = uc.PoolController.BankedResetLeadMinutes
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
			poolCtrl.OnRefilled(cdTracker.Release)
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

	var mustMove func(*engine.Turn) bool
	if embedded != nil {
		mustMove = embedded.MustMove
	}

	// 1. Primary local inference gateway
	localGW, err := proxy.NewGateway(proxy.GatewayOptions{
		Config:              fc,
		Router:              rtr,
		Policies:            polMgr,
		Cooldowns:           cdTracker,
		Telemetry:           telStore,
		Pool:                poolCtrl,
		MustMove:            mustMove,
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
			MustMove:            mustMove,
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
	dashboards := make(map[*http.Server]bool)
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
			Command:           runCommand(),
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
		dashboards[ctrlHTTP] = control.DashboardEnabled()
		servers = append(servers, ctrlHTTP)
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
	background.Go(func() { polMgr.Run(ctx) })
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
	ready()
	if fc.OpenToOtherDevices() {
		logger.Warn(fmt.Sprintf("The gateway takes requests without a key. Any device that can reach %s can use the models and accounts behind it. To ask for a key, %s. If only this computer can reach it, as with a container port published on 127.0.0.1, it can stay as it is.",
			fc.Listeners.Local.Addr, requireKey(fc)))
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
		about := []any{"role", role, "addr", listener.Addr().String(), "tls", srv.TLSConfig != nil}
		if dashboards[srv] {
			about = append(about, "dashboard", origin(listener.Addr().String(), srv.TLSConfig != nil))
		}
		logger.Info("conduit listener active", about...)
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
		Detail:   fmt.Sprintf("The gateway is at %s, with %s behind it.", fc.Listeners.Local.Addr, countOf(len(fc.Upstreams), "server")),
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

// backUpConfig keeps a private copy of the file that init --force is about to replace. The
// original stays in place until then, so a service that restarts meanwhile still finds it.
func backUpConfig(path string, now time.Time) (string, error) {
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	dated := path + "." + now.Format("2006-01-02-150405")
	backup := dated + ".bak"
	for n := 2; ; n++ {
		if _, err := os.Lstat(backup); err != nil {
			break
		}
		backup = fmt.Sprintf("%s-%d.bak", dated, n)
	}
	return backup, writeExclusiveSnapshot(backup, old)
}

func runInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	preset := fs.String("preset", "t3-code", "Starter preset: t3-code | local")
	stateDir := fs.String("state-dir", config.DefaultStateDir(), "External state & configuration directory")
	force := fs.Bool("force", false, "Replace an existing config.yaml, after keeping a dated backup of it")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fatalf("init: unexpected positional arguments (use --preset t3-code or --preset local)")
	}
	if *preset != "t3-code" && *preset != "local" {
		fatalf("init: unknown preset %q (choose t3-code or local)", *preset)
	}

	cfgPath, created := initConfig(*preset, *stateDir, *force)
	if !created {
		fmt.Printf("%s already exists and was left alone. To replace it, add --force. That keeps a backup.\n", cfgPath)
		return
	}
	fmt.Printf("Created %s\n\n", cfgPath)
	writeFirstSteps(os.Stdout, *preset, cfgPath, config.DefaultConfigPath())
}

// initConfig writes the starter configuration for a preset. It reports false when one is
// already there and force does not say to replace it.
func initConfig(preset, stateDir string, force bool) (cfgPath string, created bool) {
	dir := config.ExpandPath(stateDir)
	cfgPath = filepath.Join(dir, "config.yaml")
	uiDir := filepath.Join(dir, "ui")

	if info, err := os.Lstat(cfgPath); err == nil {
		if !force {
			return cfgPath, false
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
	if preset == "local" {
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

timeouts:
  response_header: 10m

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
  response_header: 10m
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

	if force {
		if backup, err := backUpConfig(cfgPath, time.Now()); err != nil {
			fatalf("back up config: %v", err)
		} else if backup != "" {
			fmt.Printf("Kept the old configuration as %s\n", backup)
		}
	}
	if err := writeStarterConfig(cfgPath, []byte(yamlText), force); err != nil {
		fatalf("write config: %v", err)
	}
	return cfgPath, true
}

// writeFirstSteps is the shortest true path from a new config to an answer.
func writeFirstSteps(w io.Writer, preset, cfgPath, defaultPath string) {
	var steps []string
	if cfgPath != defaultPath {
		// Every later command would otherwise read a different configuration.
		steps = append(steps, "Use this configuration in each terminal:  export CONDUIT_CONFIG="+shellWord(cfgPath))
	}
	if preset == "local" {
		steps = append(steps,
			"Start Conduit and leave it running:       conduit serve",
			"See the models Ollama offers:             conduit models",
			"Point a tool at Conduit:                  http://127.0.0.1:8317/v1")
	} else {
		steps = append(steps,
			"Start Conduit and open its dashboard:     conduit setup",
			"Connect an account and a tool there.\n     On a computer without a browser, use conduit login codex (or claude, antigravity, xai).",
			"Ask something:                            conduit run codex, or conduit run claude")
	}
	fmt.Fprintln(w, "To get a first answer:")
	for i, step := range steps {
		fmt.Fprintf(w, "  %d. %s\n", i+1, asTyped(step))
	}
	fmt.Fprintln(w)
	if preset == "local" {
		fmt.Fprintln(w, "Requests go to Ollama at http://127.0.0.1:11434/v1. This setup asks for no client key.")
	} else {
		fmt.Fprintln(w, asTyped("Other tools use http://127.0.0.1:8317/v1 with the key from conduit key --client personal --copy."))
		fmt.Fprintln(w, asTyped("For T3 Code, paste the output of conduit t3-code into Codex > Launch arguments."))
	}
	fmt.Fprintln(w, asTyped("To start Conduit at login on macOS or Linux, run conduit service install."))
}

func initClientKeyRef(dir string) string {
	ctx := context.Background()
	keyRef := "store:conduit/client-api-key"
	if created, err := secrets.EnsureKey(ctx, "conduit", "client-api-key"); err == nil {
		if created {
			fmt.Println("Saved a new client key in the system secret store: conduit/client-api-key")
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
		} else if statErr != nil || !info.Mode().IsRegular() || !statefile.Private(info) {
			fatalf("client.key must be a private regular file")
		}
		if _, err := secrets.Resolve(ctx, "file:"+keyFile); err != nil {
			fatalf("client key unavailable")
		}
		keyRef = "file:" + keyFile
		fmt.Printf("No system secret store here, so the client key is in %s. Only you can read it.\n", keyFile)
	}
	return keyRef
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgFlag := fs.String("config", config.DefaultConfigPath(), "Config file path")
	asJSON := jsonFlag(fs, "Output JSON report")
	_ = fs.Parse(args)

	type check struct {
		Name    string `json:"name"`
		Status  string `json:"status"` // ok | warn | error
		Message string `json:"message"`
		Repair  string `json:"repair,omitempty"`
	}

	var checks []check
	embedded, saved := false, 0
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
	if errors.Is(err, os.ErrNotExist) {
		add("config", "warn", fmt.Sprintf("No config at %s", *cfgFlag), "Run: conduit init --preset t3-code")
	} else if err != nil {
		add("config", "error", sentence(err.Error()), "Conduit does not start with this file. Correct it, then run conduit doctor again")
	} else {
		if fc.CheckUnknown() == nil {
			add("config", "ok", fmt.Sprintf("Valid, with %s and %s", countOf(len(fc.Upstreams), "upstream"), countOf(len(fc.Clients), "client")), "")
		}
		for _, u := range fc.Unknown {
			if u.Restricts {
				add("config", "error", u.String(), "Correct the name or remove it. Conduit does not start or reload with it, because a limit or a protection could be missing")
			} else {
				add("config", "warn", u.String(), "Correct the name or remove it. Conduit ignores it")
			}
		}
		if message, repair := waitCheck(fc.Timeouts.ResponseHeader.Duration); message != "" {
			add("timeouts", "warn", message, repair)
		}
		ctx := context.Background()
		upNames := make([]string, 0, len(fc.Upstreams))
		for name := range fc.Upstreams {
			upNames = append(upNames, name)
		}
		sort.Strings(upNames)
		for _, name := range upNames {
			up := fc.Upstreams[name]
			if up.Embedded {
				add("upstream:"+name, "ok", "Runs subscriptions inside Conduit", "")
				if err := engine.CheckEnvironment(); err != nil {
					add("engine:environment", "error", err.Error(), "Remove the override from the service environment")
				}
				if err := engine.CheckAccountDir(up.AuthDir); err != nil && !errors.Is(err, os.ErrNotExist) {
					add("engine:accounts", "error", err.Error(), "Check auth_dir and account file permissions")
				} else {
					embedded, saved = true, saved+savedSignIns(up.AuthDir)
				}
				continue
			}
			var resolvedKey string
			if up.APIKey != "" {
				if val, err := secrets.Resolve(ctx, up.APIKey); err != nil {
					add("secret:upstream:"+name, "error", "Could not read the api_key of this upstream", secretRepair(up.APIKey))
				} else {
					resolvedKey = val
					add("secret:upstream:"+name, "ok", "Read its api_key", "")
				}
			}
			if up.ManagementKey != "" {
				if _, err := secrets.Resolve(ctx, up.ManagementKey); err != nil {
					add("secret:mgmt:"+name, "error", "Could not read the management_key of this upstream", secretRepair(up.ManagementKey))
				} else {
					add("secret:mgmt:"+name, "ok", "Read its management_key", "")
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
				add("upstream:"+name, "warn", fmt.Sprintf("Upstream %s is unreachable", name), "Start it, or correct its url in config.yaml")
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
				if secret, err := secrets.Resolve(ctx, cl.Key); err != nil {
					add("secret:client:"+name, "error", fmt.Sprintf("Could not read the key of client %q", name), clientKeyRepair(fc, name, ""))
				} else if secrets.Short(secret) {
					add("secret:client:"+name, "warn", shortKey, shortKeyRepair(fc, name, ""))
				} else {
					add("secret:client:"+name, "ok", "Read its key", "")
				}
			}
			for device, ref := range cl.DeviceKeys {
				label := "secret:device:" + name + ":" + device
				if secret, err := secrets.Resolve(ctx, ref); err != nil || secret == "" {
					add(label, "error", "Could not read this device key", clientKeyRepair(fc, name, device))
				} else if secrets.Short(secret) {
					add(label, "warn", shortKey, shortKeyRepair(fc, name, device))
				} else {
					add(label, "ok", "Read its key", "")
				}
			}
			if cl.UpstreamKey != "" {
				if _, err := secrets.Resolve(ctx, cl.UpstreamKey); err != nil {
					add("secret:client-upstream:"+name, "error", fmt.Sprintf("Could not read the upstream_key of client %q", name), secretRepair(cl.UpstreamKey))
				} else {
					add("secret:client-upstream:"+name, "ok", "Read its upstream_key", "")
				}
			}
		}
	}

	gateway, control := doctorTargets(fc, flagVisited(fs, "config"))

	httpClient := cliHTTPClient(2 * time.Second)
	if resp, err := httpClient.Get(gateway + "/healthz"); err == nil {
		var health struct {
			Accounting string `json:"accounting"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&health)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			add("gateway", "warn", fmt.Sprintf("Gateway health returned HTTP %d", resp.StatusCode), "Verify the local gateway listener")
		} else {
			add("gateway", "ok", "Answering at "+bareOrigin(gateway), "")
		}
		dir := "the state directory"
		if fc != nil {
			dir = filepath.Join(fc.StateDir, "state")
		}
		if message, repair := accountingCheck(health.Accounting, dir); message != "" {
			add("accounting", "error", message, repair)
		}
	} else {
		add("gateway", "warn", "Not answering at "+bareOrigin(gateway), "Start it: conduit serve, or conduit service install to start it at login too")
	}
	exposed := fc
	if exposed == nil {
		exposed = config.FromSimpleConfig(config.LoadFromEnv()) // How conduit serve starts without a file.
	}
	if exposed.OpenToOtherDevices() {
		add("access", "warn", "The gateway takes requests without a key from any device that can reach "+exposed.Listeners.Local.Addr, "To ask for a key, "+requireKey(exposed))
	}

	var live []pool.AccountStatus
	answered := false
	if resp, err := httpClient.Get(control + "/api/v1/health"); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			add("control", "warn", fmt.Sprintf("Control health returned HTTP %d", resp.StatusCode), "Verify control access and listener settings")
		} else {
			add("control", "ok", "Dashboard answering at "+bareOrigin(control), "")
			if usage, ok := readUsage(control); ok {
				live = usage.Accounts
				answered = true
			}
		}
	} else {
		add("control", "warn", "Dashboard not answering at "+bareOrigin(control), "Start it: conduit serve")
	}
	if status, message, repair := accountsCheck(embedded, saved, answered, live); message != "" {
		add("accounts", status, message, repair)
	}

	inst, running, svcPath := service.Status(context.Background())
	if running {
		add("service", "ok", "Start at login: on ("+svcPath+")", "")
	} else if inst {
		add("service", "warn", "Start at login: set up, but not running ("+svcPath+")", "If Conduit runs in a terminal, stop it there first. Then: conduit service restart")
	} else if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		add("service", "ok", "Start at login: off. To turn it on: conduit service install", "")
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
		t := table{note: 2}
		words := map[string]cell{"ok": {"OK", good}, "warn": {"Warning", warn}, "error": {"Error", bad}}
		for _, c := range checks {
			var notes []string
			if c.Repair != "" {
				notes = []string{c.Repair}
			}
			t.add(notes, words[c.Status], cell{text: c.Name}, cell{text: asTyped(c.Message)})
		}
		t.write(os.Stdout, useColour(os.Stdout))
		switch {
		case errCount+warnCount == 0:
			fmt.Println("\nNothing to fix.")
		default:
			fmt.Printf("\n%s, %s.\n", countOf(errCount, "error"), countOf(warnCount, "warning"))
		}
	}

	if errCount > 0 {
		os.Exit(1)
	}
}

// savedSignIns counts account files without opening one.
func savedSignIns(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.EqualFold(filepath.Ext(path), ".json") {
			n++
		}
		return nil
	})
	return n
}

// accountsCheck reports sign-ins from the running server when it answers, and
// from the saved files when it does not. A setup without subscriptions says nothing.
func accountsCheck(embedded bool, saved int, answered bool, live []pool.AccountStatus) (status, message, repair string) {
	const connect = "Connect one in the dashboard, or run conduit login codex (or claude, antigravity, xai)"
	if answered && len(live) > 0 {
		var out []string
		var provider pool.Provider
		titles := titlesOf(live)
		for _, a := range live {
			if a.LoginRejected || a.State == pool.StateSignedOut {
				out, provider = append(out, accountTitle(titles, a)), a.Provider
			}
		}
		if len(out) == 0 {
			return "ok", countOf(len(live), "account") + " signed in", ""
		}
		message = fmt.Sprintf("%d of %s signed in. Signed out: %s", len(live)-len(out), countOf(len(live), "account"), listWords(out))
		if len(out) == len(live) {
			message = "No account is signed in. Signed out: " + listWords(out)
		}
		return "warn", message, "Sign in again: conduit login " + string(provider)
	}
	switch {
	case !embedded:
		return "", "", ""
	case saved == 0:
		return "warn", "No account is signed in", connect
	case answered:
		return "warn", fmt.Sprintf("No account is in use. Saved sign-ins: %d", saved), "Look for archived accounts: conduit accounts list --archived"
	}
	return "ok", countOf(saved, "saved sign-in"), ""
}

// waitCheck finds a short wait for answers. Starter files up to v0.3.5 set one of 60s.
func waitCheck(wait time.Duration) (message, repair string) {
	if wait > time.Minute {
		return "", ""
	}
	return fmt.Sprintf("Conduit gives up on an answer that does not start within %s", countOf(int(math.Ceil(wait.Seconds())), "second")),
		"An answer that is not streamed only starts once it is complete, so a long one is lost after the provider did the work. Set timeouts.response_header to 10m in config.yaml, then restart Conduit"
}

// secretRepair says where a key is supposed to come from, never what it is.
func secretRepair(ref string) string {
	scheme, _, _ := strings.Cut(strings.TrimSpace(ref), ":")
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "env":
		return "Set the environment variable named in config.yaml where Conduit starts"
	case "file":
		return "Check that the key file named in config.yaml exists and that only you can read it"
	case "store", "keychain", "secret-service":
		return "Save the key named in config.yaml in the system secret store"
	}
	return "Check this key in config.yaml"
}

func runExplain(args []string) {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Output raw JSON")
	flagArgs, posArgs := splitOverrideArgs(args, map[string]bool{"control": true})
	_ = fs.Parse(flagArgs)
	if len(posArgs) != 1 || strings.TrimSpace(posArgs[0]) == "" {
		fatalf("usage: conduit explain <model> [--json] [--control URL]")
	}
	targetModel := strings.TrimSpace(posArgs[0])

	base := strings.TrimRight(*ctrl, "/")
	raw := mustGET(base, "/api/v1/availability")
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
	server := ""
	if !cooling {
		server = directServer(base, targetModel)
	}
	var m pool.ModelAvailability
	for _, item := range resp.Models {
		// A route can send a model to a server although an account offers it too.
		if item.ID == targetModel && server == "" {
			m = item
			break
		}
	}
	if m.ID == "" {
		if !cooling && server == "" {
			ids := make([]string, 0, len(resp.Models))
			for _, item := range resp.Models {
				ids = append(ids, item.ID)
			}
			if match := closest(targetModel, ids); match != "" {
				fatalf("no account offers a model called %q. Did you mean %s?", targetModel, printable(match))
			}
			fatalf("no account offers a model called %q. See the names with conduit models", targetModel)
		}
		// External routes can be held without a matching account catalog entry.
		m.ID, m.Accounts = targetModel, []pool.ModelAccountDecision{}
	}
	if server != "" {
		m.State, m.ReasonCode = "available", "no-account-needed"
		m.Reason = fmt.Sprintf("%s goes straight to %s. It needs no account, so there are none to choose from.", m.ID, server)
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
	if server != "" {
		fmt.Println(printable(m.Reason))
		return
	}
	usage, _ := readUsage(base)
	held := ""
	if cooling {
		held = fmt.Sprintf("%s is cooling down%s.%s", m.ID, cooldownCause(hold.Reason), retryLine(hold.RetryAfterSec, evaluatedAt(usage.EvaluatedAt)))
	} else if m.Provider != "" {
		fmt.Printf("%s: ", providerHeading(resp.ProviderNames, m.Provider))
	}
	writeExplain(os.Stdout, m, held, usage, useColour(os.Stdout))
}

func runModels(args []string) {
	fs := flag.NewFlagSet("models", flag.ExitOnError)
	gw := endpointFlag(fs, "gateway", defaultGatewayURL(), "Gateway origin")
	asJSON := jsonFlag(fs, "Output raw JSON")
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
		fatalf("%v", err)
	}
	if status < 200 || status >= 300 {
		fatalf("%s answered %s", bareOrigin(*gw), extractAPIError(raw))
	}
	if !json.Valid(raw) {
		fatalf("%v", notModels(strings.TrimRight(*gw, "/")))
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
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Data == nil {
		fatalf("%v", notModels(strings.TrimRight(*gw, "/")))
	}
	for _, m := range parsed.Data {
		fmt.Printf("%-36s %s\n", printable(m.ID), printable(m.OwnedBy))
	}
	if len(parsed.Data) == 0 {
		fmt.Println(asTyped(noModels(strings.TrimRight(*gw, "/"))))
	}
}

// noModels says why a gateway offers nothing, and what to do about it. The gateway names what
// is behind it, so the answer is never about another Conduit.
func noModels(gateway string) string {
	var health struct {
		Upstreams []struct{ Kind, Origin string } `json:"upstreams"`
	}
	if raw, _, err := httpGET(gateway+"/healthz", 5*time.Second); err != nil || json.Unmarshal(raw, &health) != nil || len(health.Upstreams) == 0 {
		return "No models yet. Look for the cause: conduit doctor"
	}
	for _, up := range health.Upstreams {
		if up.Kind != "cliproxyapi" {
			continue
		}
		if usage, ok := readUsage(defaultControlURL()); ok && len(usage.Accounts) > 0 {
			return fmt.Sprintf("No models for this client now, though Conduit has %s. See what they need with conduit status, and what the client may use with conduit clients.", countOf(len(usage.Accounts), "account"))
		}
		return "No models yet. Connect an account in the dashboard (conduit dashboard), or run conduit login codex (or claude, antigravity, xai)."
	}
	if len(health.Upstreams) > 1 {
		return "No models yet. The servers behind Conduit offer none. Add a model to one of them, then run conduit models again."
	}
	return fmt.Sprintf("No models yet. The server behind Conduit at %s offers none. Add a model there, then run conduit models again.", health.Upstreams[0].Origin)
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
	if openBrowser(u.String()) {
		return
	}
	if _, ok := config.ParseHTTPOrigin(*target); ok {
		fmt.Println("Open in browser:", *target)
	} else {
		fmt.Println("Open the configured dashboard URL in your browser.")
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
		cfg, err := config.LoadForServing(*cfgFlag)
		if errors.Is(err, os.ErrNotExist) {
			fatalf("config file %s not found. Run `conduit init` first.", *cfgFlag)
		}
		if err != nil {
			// Only a FileError is known to leave out values from the configuration.
			why := "Check the file and its permissions."
			var mistake *config.FileError
			if errors.As(err, &mistake) {
				why = sentence(mistake.Error())
			}
			fatalf("service install: cannot read or validate config %q. %s", *cfgFlag, why)
		}
		exe, err := os.Executable()
		if err != nil {
			fatalf("resolve executable: %v", err)
		}
		path, err := service.Install(ctx, exe, cfg.ConfigPath, cfg.StateDir)
		if err != nil {
			fatalf("service install: %v", err)
		}
		fmt.Printf("Conduit is running, and starts at login from now on: %s\n", path)
	case "uninstall":
		if err := service.Uninstall(ctx); err != nil {
			fatalf("service uninstall: %v", err)
		}
		fmt.Println("Conduit no longer starts at login.")
	case "stop":
		if err := service.Stop(ctx); err != nil {
			fatalf("service stop: %v", err)
		}
		fmt.Println("Stopped Conduit.")
	case "restart":
		if err := service.Restart(ctx); err != nil {
			fatalf("service restart: %v", err)
		}
		fmt.Println("Restarted Conduit.")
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

// inJSON is set by --json. A script then reads an error from the same place, and in the same
// shape, as the control API gives one.
var inJSON bool

func jsonFlag(fs *flag.FlagSet, usage string) *bool {
	fs.BoolVar(&inJSON, "json", false, usage)
	return &inJSON
}

func fatalf(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	if inJSON {
		raw, _ := json.Marshal(map[string]string{"error": message})
		fmt.Println(string(raw))
	} else {
		fmt.Fprintln(os.Stderr, "conduit: "+asTyped(message))
	}
	os.Exit(1)
}
