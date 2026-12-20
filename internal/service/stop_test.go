package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestStopAndRestart(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		t.Run(platform, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			definition := filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
			if platform == "darwin" {
				definition = filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
			}
			if err := os.MkdirAll(filepath.Dir(definition), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(definition, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}

			var calls []string
			run := func(ctx context.Context, cmd string, args ...string) ([]byte, error) {
				calls = append(calls, cmd+" "+strings.Join(args, " "))
				if args[0] == "print" || args[0] == "kickstart" {
					return []byte("Could not find service " + DarwinLabel), errors.New("unloaded")
				}
				return nil, nil
			}
			if err := stop(t.Context(), platform, run); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(definition); err != nil || string(got) != "keep" {
				t.Fatalf("service definition changed: %q, %v", got, err)
			}
			if err := restart(t.Context(), platform, run); err != nil {
				t.Fatal(err)
			}
			want := []string{"systemctl --user stop conduit.service", "systemctl --user restart conduit.service"}
			if platform == "darwin" {
				domain := fmt.Sprintf("gui/%d", os.Getuid())
				target := domain + "/dev.conduit.gateway"
				want = []string{
					"launchctl bootout " + target,
					"launchctl print " + target,
					"launchctl kickstart -k " + target,
					"launchctl bootstrap " + domain + " " + definition,
				}
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls = %q, want %q", calls, want)
			}
		})
	}
}

func TestStopWaitsForLaunchAgentRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// launchd may still own the label after the process's exit timeout.
		release := time.Now().Add(launchAgentExitTimeout + 100*time.Millisecond)
		var removed bool
		run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if args[0] == "print" && !time.Now().Before(release) {
				removed = true
				return []byte("Could not find service " + DarwinLabel), errors.New("unloaded")
			}
			return nil, nil
		}
		if err := stop(t.Context(), "darwin", run); err != nil || !removed {
			t.Fatalf("stop returned before confirmed removal: %v", err)
		}
	})
}

func TestStopReportsUnconfirmedLaunchAgentRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stillLoaded := func(context.Context, string, ...string) ([]byte, error) {
			return nil, nil
		}
		start := time.Now()
		err := stop(t.Context(), "darwin", stillLoaded)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "service status") || time.Since(start) != 45*time.Second {
			t.Fatalf("unconfirmed removal after %s: %v", time.Since(start), err)
		}
	})
}

func TestUninstallRequiresConfirmedLaunchAgentRemoval(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeDefinition(path, "installed"); err != nil {
		t.Fatal(err)
	}
	bootedOut := false
	failed := errors.New("permission denied")
	run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		switch args[0] {
		case "bootout":
			bootedOut = true
		case "print":
			if bootedOut {
				return nil, failed
			}
		default:
			t.Fatalf("unexpected launchctl arguments %v", args)
		}
		return nil, nil
	}
	if err := uninstall(t.Context(), "darwin", run); !errors.Is(err, failed) {
		t.Fatalf("unverified unload returned %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "installed" {
		t.Fatal("lost service after status check failed")
	}
	// A retry can safely remove the definition once the service is known absent.
	if err := uninstall(t.Context(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] != "print" {
			t.Fatalf("unexpected launchctl arguments %v", args)
		}
		return []byte("Could not find service " + DarwinLabel), errors.New("unloaded")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("definition still present after uninstall: %v", err)
	}
}

func TestLaunchAgentInstallChecksLabelBeforeBootstrap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var calls []string
	var loaded bool
	run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, args[0])
		switch args[0] {
		case "print":
			if !loaded {
				return []byte("Could not find service " + DarwinLabel), errors.New("unloaded")
			}
		case "bootout":
			loaded = false
		case "bootstrap":
			loaded = true
		}
		return nil, nil
	}
	for _, want := range [][]string{{"print", "bootstrap"}, {"print", "bootout", "print", "bootstrap"}} {
		calls = nil
		path, err := installLaunchAgent(t.Context(), "/test/conduit", "/test/config", home, run)
		if err != nil {
			t.Fatal(err)
		}
		plist, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(strings.Fields(string(plist)), " "), "<key>ExitTimeOut</key> <integer>40</integer>") {
			t.Fatal("expected a 40 second exit timeout in the LaunchAgent")
		}
		if !slices.Equal(calls, want) {
			t.Fatalf("got %q, want %q", calls, want)
		}
	}
}

func TestStopErrors(t *testing.T) {
	failure := errors.New("exit status 1")
	fail := func(context.Context, string, ...string) ([]byte, error) {
		return []byte("permission denied"), failure
	}
	for _, platform := range []string{"darwin", "linux"} {
		err := stop(t.Context(), platform, fail)
		if !errors.Is(err, failure) || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("stop(%s) = %v", platform, err)
		}
	}
	if err := stop(t.Context(), "windows", nil); err == nil {
		t.Fatal("unsupported platform accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := stop(ctx, "darwin", func(context.Context, string, ...string) ([]byte, error) { return nil, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stop: %v, want canceled", err)
	}
}

func TestUninstallKeepsDefinitionOnStopFailure(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		path := filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
		if platform == "darwin" {
			path = filepath.Join(home, "Library", "LaunchAgents", DarwinLabel+".plist")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := writeDefinition(path, "installed"); err != nil {
			t.Fatal(err)
		}
		failed := errors.New("stop failed")
		run := func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return nil, nil
			}
			return nil, failed
		}
		if err := uninstall(t.Context(), platform, run); !errors.Is(err, failed) {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "installed" {
			t.Fatal("lost installed service after failure")
		}
	}
}

func TestInstallSystemdActivatesReplacement(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".config", "systemd", "user", LinuxUnit)
	want := []string{"systemctl --user daemon-reload", "systemctl --user enable conduit.service", "systemctl --user restart conduit.service"}
	for _, failAt := range []int{0, 1, 2, 3} {
		var calls []string
		failure := errors.New("simulated failure")
		run := func(_ context.Context, command string, args ...string) ([]byte, error) {
			calls = append(calls, command+" "+strings.Join(args, " "))
			if len(calls) == failAt {
				return nil, failure
			}
			return nil, nil
		}
		cfg := fmt.Sprintf("/test/config %d.yaml", failAt)
		got, err := installSystemdUser(t.Context(), "/test/conduit", cfg, "/test/state", run)
		if got != path || failAt == 0 && err != nil || failAt != 0 && !errors.Is(err, failure) {
			t.Fatalf("step %d returned %q, %v", failAt, got, err)
		}
		if failAt == 0 {
			failAt = len(want)
		}
		if !slices.Equal(calls, want[:failAt]) {
			t.Fatalf("unexpected service actions: %q", calls)
		}
		if body, err := os.ReadFile(path); err != nil || !strings.Contains(string(body), `--config "`+cfg+`"`) || !strings.Contains(string(body), "CONDUIT_STATE_DIR=/test/state") {
			t.Fatalf("wrong replacement unit: %v %s", err, body)
		}
	}
}
