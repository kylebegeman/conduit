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
					return nil, errors.New("unloaded")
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
