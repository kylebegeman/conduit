package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	DarwinLabel = "dev.conduit.gateway"
	LinuxUnit   = "conduit.service"

	// Allow the standard 30s stream drain, 5s HTTP shutdown and final flushes.
	launchAgentExitTimeout = 40 * time.Second
)

// Install writes and enables a start-on-login user service (macOS LaunchAgent
// or Linux systemd user unit) pointing at binPath and configPath.
func Install(ctx context.Context, binPath, configPath, stateDir string) (string, error) {
	absBin, err := filepath.Abs(binPath)
	if err != nil {
		return "", err
	}
	absCfg, err := filepath.Abs(configPath)
	if err != nil {
		return "", err
	}

	switch runtime.GOOS {
	case "darwin":
		return installLaunchAgent(ctx, absBin, absCfg, stateDir, commandOutput)
	case "linux":
		return installSystemdUser(ctx, absBin, absCfg, stateDir, commandOutput)
	default:
		return "", fmt.Errorf("service installation is not supported on %s", runtime.GOOS)
	}
}

// Uninstall stops and removes the user login service.
func Uninstall(ctx context.Context) error {
	return uninstall(ctx, runtime.GOOS, commandOutput)
}

func uninstall(ctx context.Context, platform string, run commandRunner) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := definitionPath(platform, home)
	if path == "" {
		return fmt.Errorf("service uninstall is not supported on %s", platform)
	}
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if platform == "darwin" {
		loaded, err := launchAgentLoaded(ctx, run)
		if err != nil {
			return err
		}
		if loaded {
			if err := stop(ctx, platform, run); err != nil {
				return err
			}
		}
	} else if out, err := run(ctx, "systemctl", "--user", "disable", "--now", LinuxUnit); err != nil {
		return fmt.Errorf("systemctl disable failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if platform == "linux" {
		if _, err := run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return fmt.Errorf("service definition removed but systemctl daemon-reload failed: %w", err)
		}
	}
	return nil
}

// definitionPath is where the login service of a platform is written, or empty where
// Conduit has none.
func definitionPath(platform, home string) string {
	switch platform {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
	case "linux":
		return filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
	}
	return ""
}

// StartsAtLogin reports whether the login service is installed. It is nil where there can be
// none. It only looks for files, so it is cheap enough to ask at every poll.
func StartsAtLogin() *bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return startsAtLogin(runtime.GOOS, "/", home)
}

func startsAtLogin(platform, root, home string) *bool {
	path := definitionPath(platform, home)
	if path == "" || platform == "linux" && !hasSystemd(root) {
		return nil
	}
	installed := exists(path)
	return &installed
}

// A container has no login, though it can hold parts of systemd. Docker and Podman each
// leave a file that says what it is. A systemd that runs has a directory of its own.
func hasSystemd(root string) bool {
	return exists(filepath.Join(root, "run", "systemd", "system")) &&
		!exists(filepath.Join(root, ".dockerenv")) && !exists(filepath.Join(root, "run", ".containerenv"))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Status reports whether the start-on-login user service is installed and loaded.
func Status(ctx context.Context) (installed bool, running bool, path string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, false, ""
	}
	path = definitionPath(runtime.GOOS, home)
	installed = path != "" && exists(path)
	switch runtime.GOOS {
	case "darwin":
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if err := exec.CommandContext(ctx, "launchctl", "print", domain+"/"+DarwinLabel).Run(); err == nil {
			running = true
		}
	case "linux":
		if err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", LinuxUnit).Run(); err == nil {
			running = true
		}
	}
	return installed, running, path
}

type commandRunner func(context.Context, string, ...string) ([]byte, error)

func commandOutput(ctx context.Context, command string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, command, args...).CombinedOutput()
}

// A failed status check is not enough to confirm that the label is free.
func launchAgentLoaded(ctx context.Context, run commandRunner) (bool, error) {
	target := fmt.Sprintf("gui/%d/%s", os.Getuid(), DarwinLabel)
	out, err := run(ctx, "launchctl", "print", target)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil {
		return true, nil
	}
	if strings.Contains(string(out), "Could not find service") {
		return false, nil
	}
	return false, fmt.Errorf("check launch agent %s: %w", target, err)
}

// Stop stops the current login service without disabling it or deleting its
// definition. Restart can load it again without another Install.
func Stop(ctx context.Context) error {
	return stop(ctx, runtime.GOOS, commandOutput)
}

func stop(ctx context.Context, platform string, run commandRunner) error {
	switch platform {
	case "darwin":
		target := fmt.Sprintf("gui/%d/%s", os.Getuid(), DarwinLabel)
		// A signal alone triggers KeepAlive. Boot out this job only, then
		// wait for launchd to release the label before allowing a bootstrap.
		if out, err := run(ctx, "launchctl", "bootout", target); err != nil {
			return fmt.Errorf("launchctl bootout failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		if err := waitForLaunchAgentRemoval(ctx, run); err != nil {
			return fmt.Errorf("launchctl accepted bootout for %s but removal is unconfirmed: %w. The service may still stop. Check 'conduit service status' before proceeding", target, err)
		}
		return nil
	case "linux":
		if out, err := run(ctx, "systemctl", "--user", "stop", LinuxUnit); err != nil {
			return fmt.Errorf("systemctl stop failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("service stop is not supported on %s", platform)
	}
}

func waitForLaunchAgentRemoval(ctx context.Context, run commandRunner) error {
	// launchd can keep the label briefly after the exit deadline. A timeout
	// here aborts the caller's upgrade even though bootout is still pending.
	ctx, cancel := context.WithTimeout(ctx, launchAgentExitTimeout+5*time.Second)
	defer cancel()
	for {
		if loaded, err := launchAgentLoaded(ctx, run); err != nil || !loaded {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Restart restarts the installed start-on-login user service.
func Restart(ctx context.Context) error {
	return restart(ctx, runtime.GOOS, commandOutput)
}

func restart(ctx context.Context, platform string, run commandRunner) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch platform {
	case "darwin":
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		target := domain + "/" + DarwinLabel
		if out, err := run(ctx, "launchctl", "kickstart", "-k", target); err == nil {
			return nil
		} else {
			plist := filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
			if _, statErr := os.Stat(plist); statErr != nil {
				return fmt.Errorf("conduit login service is not installed (%s): %w", plist, statErr)
			}
			if bootOut, bootErr := run(ctx, "launchctl", "bootstrap", domain, plist); bootErr != nil {
				return fmt.Errorf("launchctl restart failed: %v (%s); bootstrap failed: %w (%s)",
					err, strings.TrimSpace(string(out)), bootErr, strings.TrimSpace(string(bootOut)))
			}
			return nil
		}
	case "linux":
		if out, err := run(ctx, "systemctl", "--user", "restart", LinuxUnit); err != nil {
			return fmt.Errorf("systemctl restart failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return nil
	default:
		return fmt.Errorf("service restart is not supported on %s", platform)
	}
}

// LogPath returns the platform log file path for macOS LaunchAgent logs (or "" on Linux journald).
func LogPath() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Logs", "conduit", "conduit.log")
}

// Logs returns the last N lines of the Conduit user service log.
func Logs(ctx context.Context, lines int) (string, error) {
	if lines <= 0 {
		lines = 100
	}
	if lines > 5000 {
		lines = 5000
	}
	switch runtime.GOOS {
	case "darwin":
		logPath := LogPath()
		if logPath == "" {
			return "", errors.New("could not determine macOS log directory")
		}
		return tailFile(logPath, lines)
	case "linux":
		out, err := exec.CommandContext(ctx, "journalctl", "--user", "-u", LinuxUnit, "-n", strconv.Itoa(lines), "--no-pager").CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("journalctl failed: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	default:
		return "", fmt.Errorf("service logs are not supported on %s", runtime.GOOS)
	}
}

func tailFile(path string, maxLines int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	if maxLines <= 0 {
		return "", nil
	}
	ring := make([]string, maxLines)
	count := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		ring[count%maxLines] = scanner.Text()
		count++
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if count == 0 {
		return "", nil
	}
	start := 0
	total := count
	if count > maxLines {
		start = count % maxLines
		total = maxLines
	}
	var sb strings.Builder
	for i := 0; i < total; i++ {
		sb.WriteString(ring[(start+i)%maxLines])
		sb.WriteByte('\n')
	}
	return sb.String(), nil
}

func installLaunchAgent(ctx context.Context, binPath, configPath, stateDir string, run commandRunner) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	agentsDir := filepath.Join(home, "Library", "LaunchAgents")
	logDir := filepath.Join(home, "Library", "Logs", "conduit")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		return "", err
	}
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return "", err
	}
	plistPath := filepath.Join(agentsDir, DarwinLabel+".plist")
	logFile := filepath.Join(logDir, "conduit.log")

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
    <string>--config</string>
    <string>%s</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>CONDUIT_STATE_DIR</key>
    <string>%s</string>
    <key>PATH</key>
    <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>ExitTimeOut</key>
  <integer>%d</integer>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscape(DarwinLabel), xmlEscape(binPath), xmlEscape(configPath), xmlEscape(stateDir), int(launchAgentExitTimeout/time.Second), xmlEscape(logFile), xmlEscape(logFile))

	loaded, err := launchAgentLoaded(ctx, run)
	if err != nil {
		return "", err
	}
	if err := writeDefinition(plistPath, plist); err != nil {
		return "", err
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if loaded {
		if err := stop(ctx, "darwin", run); err != nil {
			return plistPath, err
		}
	}
	if out, err := run(ctx, "launchctl", "bootstrap", domain, plistPath); err != nil {
		return plistPath, fmt.Errorf("launchctl bootstrap failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return plistPath, nil
}

func installSystemdUser(ctx context.Context, binPath, configPath, stateDir string, run commandRunner) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return "", err
	}
	unitPath := filepath.Join(unitDir, LinuxUnit)
	unit := fmt.Sprintf(`[Unit]
Description=Conduit AI Subscription Pool & Gateway
After=network-online.target

[Service]
Type=simple
Environment="CONDUIT_STATE_DIR=%s"
ExecStart="%s" serve --config "%s"
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, systemdEscape(stateDir), systemdArgument(binPath), systemdArgument(configPath))

	if err := writeDefinition(unitPath, unit); err != nil {
		return "", err
	}
	// enable --now leaves a running process on its old binary and config.
	for _, args := range [][]string{{"daemon-reload"}, {"enable", LinuxUnit}, {"restart", LinuxUnit}} {
		if out, err := run(ctx, "systemctl", append([]string{"--user"}, args...)...); err != nil {
			return unitPath, fmt.Errorf("systemctl %s failed: %w (%s)", args[0], err, strings.TrimSpace(string(out)))
		}
	}
	return unitPath, nil
}

// Publish a complete definition in one rename. Do not truncate a previous
// installation or follow a redirected service file on a failed update.
func writeDefinition(path, definition string) error {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return errors.New("service definition must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".conduit-service-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(definition); err == nil {
		err = f.Chmod(0644)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func systemdEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return r.Replace(s)
}

// ExecStart expands dollars even inside quoted arguments. Environment
// assignments have no such expansion.
func systemdArgument(s string) string {
	return strings.ReplaceAll(systemdEscape(s), "$", "$$")
}

// ManagedUpstream represents a local upstream binary (such as cliproxyapi)
// supervised as a child process of Conduit for single-command local launches.
type ManagedUpstream struct {
	Name   string
	Binary string
	Args   []string
	Log    *slog.Logger
	done   chan struct{}
}

// Start launches the managed upstream and restarts it on unexpected exits until
// ctx is canceled, then sends SIGTERM cleanly.
func (m *ManagedUpstream) Start(ctx context.Context) error {
	if m.done != nil {
		return errors.New("upstream supervisor already started")
	}
	if m.Binary == "" {
		return fmt.Errorf("managed upstream %q requires a binary path", m.Name)
	}
	resolved, err := exec.LookPath(m.Binary)
	if err != nil {
		return fmt.Errorf("managed upstream %q binary %q not found: %w", m.Name, m.Binary, err)
	}
	log := m.Log
	if log == nil {
		log = slog.Default()
	}

	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		for {
			if ctx.Err() != nil {
				return
			}
			cmd := exec.Command(resolved, m.Args...)
			// Leave both streams nil. Provider diagnostics can include raw
			// requests and credentials. Only log supervisor lifecycle events.
			if err := cmd.Start(); err != nil {
				log.Error("managed_upstream_start_failed", "upstream", m.Name, "err", err)
			} else {
				log.Info("managed_upstream_started", "upstream", m.Name, "pid", cmd.Process.Pid)
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				select {
				case <-ctx.Done():
					_ = cmd.Process.Signal(syscall.SIGTERM)
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						_ = cmd.Process.Kill()
						<-done
					}
					log.Info("managed_upstream_stopped", "upstream", m.Name)
					return
				case err := <-done:
					if ctx.Err() != nil {
						return
					}
					log.Warn("managed_upstream_exited", "upstream", m.Name, "err", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return nil
}

// Wait returns after cancellation has stopped the supervisor and reaped its child.
func (m *ManagedUpstream) Wait() {
	if m.done != nil {
		<-m.done
	}
}
