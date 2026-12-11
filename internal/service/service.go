package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const (
	DarwinLabel = "dev.conduit.gateway"
	LinuxUnit   = "conduit.service"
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
		return installLaunchAgent(ctx, absBin, absCfg, stateDir)
	case "linux":
		return installSystemdUser(ctx, absBin, absCfg, stateDir)
	default:
		return "", fmt.Errorf("service installation is not supported on %s", runtime.GOOS)
	}
}

// Uninstall stops and removes the user login service.
func Uninstall(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		plist := filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		_ = exec.CommandContext(ctx, "launchctl", "bootout", domain+"/"+DarwinLabel).Run()
		if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	case "linux":
		unit := filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
		_ = exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", LinuxUnit).Run()
		if err := os.Remove(unit); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
		return nil
	default:
		return fmt.Errorf("service uninstall is not supported on %s", runtime.GOOS)
	}
}

// Status reports whether the start-on-login user service is installed and loaded.
func Status(ctx context.Context) (installed bool, running bool, path string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, false, ""
	}
	switch runtime.GOOS {
	case "darwin":
		path = filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
		if _, err := os.Stat(path); err == nil {
			installed = true
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if err := exec.CommandContext(ctx, "launchctl", "print", domain+"/"+DarwinLabel).Run(); err == nil {
			running = true
		}
	case "linux":
		path = filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
		if _, err := os.Stat(path); err == nil {
			installed = true
		}
		if err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", LinuxUnit).Run(); err == nil {
			running = true
		}
	}
	return installed, running, path
}

func installLaunchAgent(ctx context.Context, binPath, configPath, stateDir string) (string, error) {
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
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, xmlEscape(DarwinLabel), xmlEscape(binPath), xmlEscape(configPath), xmlEscape(stateDir), xmlEscape(logFile), xmlEscape(logFile))

	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return "", err
	}

	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_ = exec.CommandContext(ctx, "launchctl", "bootout", domain+"/"+DarwinLabel).Run()
	for i := 0; i < 20; i++ {
		if err := exec.CommandContext(ctx, "launchctl", "print", domain+"/"+DarwinLabel).Run(); err != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if out, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, plistPath).CombinedOutput(); err != nil {
		return plistPath, fmt.Errorf("launchctl bootstrap failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return plistPath, nil
}

func installSystemdUser(ctx context.Context, binPath, configPath, stateDir string) (string, error) {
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
Environment=CONDUIT_STATE_DIR=%s
ExecStart=%s serve --config %s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, stateDir, binPath, configPath)

	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return "", err
	}
	_ = exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").Run()
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "enable", "--now", LinuxUnit).CombinedOutput(); err != nil {
		return unitPath, fmt.Errorf("systemctl enable failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return unitPath, nil
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// ManagedUpstream represents a local upstream binary (such as cliproxyapi)
// supervised as a child process of Conduit for single-command local launches.
type ManagedUpstream struct {
	Name   string
	Binary string
	Args   []string
	Log    *slog.Logger
}

// Start launches the managed upstream and restarts it on unexpected exits until
// ctx is canceled, then sends SIGTERM cleanly.
func (m *ManagedUpstream) Start(ctx context.Context) error {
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

	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			cmd := exec.Command(resolved, m.Args...)
			cmd.Stdout = os.Stderr
			cmd.Stderr = os.Stderr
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
