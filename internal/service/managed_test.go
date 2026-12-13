//go:build unix

package service

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestManagedFixture(t *testing.T) {
	dir := os.Getenv("CONDUIT_MANAGED_FIXTURE")
	if dir == "" {
		return
	}
	ctx, stop := signal.NotifyContext(t.Context(), syscall.SIGTERM)
	defer stop()
	if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("fixture not stopped")
	}
	// Outlast the old fixed 250 ms gateway shutdown delay.
	time.Sleep(325 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(dir, "finished"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestManagedWaitDrainsChild(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CONDUIT_MANAGED_FIXTURE", dir)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := &ManagedUpstream{Name: "fixture", Binary: os.Args[0], Args: []string{"-test.run=^TestManagedFixture$"}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); m.Wait() })
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("managed fixture did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	m.Wait()
	if _, err := os.Stat(filepath.Join(dir, "finished")); err != nil {
		t.Fatal("returned before the managed child finished")
	}
}
