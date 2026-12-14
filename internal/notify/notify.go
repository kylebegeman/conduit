// Package notify delivers opt-in desktop alerts from Conduit's local pool cache.
package notify

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// Run observes one controller until ctx is canceled. The caller starts it only
// when desktop notifications are enabled. It never collects usage or takes over
// the controller's activity callbacks.
func Run(ctx context.Context, ctrl *pool.Controller, stateDir string, logger *slog.Logger) {
	if ctrl == nil || ctx.Err() != nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		logger.Warn("Desktop notifications are unavailable on this platform")
		return
	}
	m := newMonitor(stateDir, logger, SendDesktop)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		// Read completed watches first, then confirm availability on the latest snapshot.
		watches := ctrl.RecentRecoveries()
		m.poll(ctx, ctrl.Snapshot(), watches, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type monitor struct {
	memory
	path       string
	lastSaved  []byte
	log        *slog.Logger
	deliver    func(context.Context, string) error
	retryAt    map[string]time.Time
	saveFailed bool
}

func newMonitor(dir string, log *slog.Logger, deliver func(context.Context, string) error) *monitor {
	m := &monitor{log: log, deliver: deliver, memory: newMemory(), retryAt: make(map[string]time.Time)}
	if dir == "" {
		log.Warn("Desktop notification state will only be kept in memory")
		return m
	}
	m.path = filepath.Join(dir, "state", "notifications.json")
	if err := m.load(); err != nil {
		log.Warn("Could not read desktop notification state, starting fresh")
	}
	return m
}

// Group matching events into one alert per poll. A failed submission leaves
// each affected event unreported, including a watch the controller removed.
func (m *monitor) poll(ctx context.Context, snap pool.PoolSnapshot, watches []pool.ModelWatch, now time.Time) {
	if !snap.Health.Enabled || ctx.Err() != nil {
		return
	}
	sent := make(map[string]bool)
	m.observe(snap, watches, now, func(body string) bool {
		if ok, tried := sent[body]; tried {
			return ok
		}
		if now.Before(m.retryAt[body]) || ctx.Err() != nil {
			return false
		}
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := m.deliver(attempt, body); err != nil {
			// Command errors and output may contain private paths or session details.
			if ctx.Err() == nil && m.retryAt[body].IsZero() {
				m.log.Warn("Desktop notification delivery failed, will retry while relevant")
			}
			m.retryAt[body] = now.Add(time.Minute)
			return false
		}
		delete(m.retryAt, body)
		sent[body] = true
		return true
	})
	if err := m.save(); err != nil {
		if !m.saveFailed {
			m.log.Warn("Could not save desktop notification state, will retry")
		}
		m.saveFailed = true
	} else {
		m.saveFailed = false
	}
}

// SendDesktop submits a fixed, non-sensitive message to the local desktop.
func SendDesktop(ctx context.Context, body string) error {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return os.ErrInvalid
	}
	return command(ctx, runtime.GOOS, body).Run()
}

// Use absolute paths, a fixed script, separate arguments and only the local
// session environment. Never pass through gateway credentials or shell text.
func command(ctx context.Context, platform, body string) *exec.Cmd {
	var cmd *exec.Cmd
	if platform == "darwin" {
		const script = "on run argv\n display notification (item 1 of argv) with title \"Conduit\"\nend run"
		cmd = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, body)
	} else {
		cmd = exec.CommandContext(ctx, "/usr/bin/notify-send", "-a", "Conduit", "--", "Conduit", body)
	}
	cmd.Env = []string{"HOME=" + os.Getenv("HOME")}
	if platform == "linux" {
		cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR="+os.Getenv("XDG_RUNTIME_DIR"))
		if bus := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); strings.HasPrefix(bus, "unix:") && !strings.Contains(bus, ";") {
			cmd.Env = append(cmd.Env, "DBUS_SESSION_BUS_ADDRESS="+bus)
		}
	}
	return cmd
}
