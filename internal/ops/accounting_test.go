package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
)

func TestDashboardDataSaysWhenRequestsCannotBeCounted(t *testing.T) {
	fc := &config.FileConfig{StateDir: t.TempDir()}
	policies, err := policy.NewManager(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(ServerOptions{Config: fc, Policies: policies})
	defer s.Close()
	check := func(s *Server, want string) {
		t.Helper()
		var health struct {
			Gateway struct{ Accounting string }
		}
		var dashboard struct{ Accounting string }
		if err := json.Unmarshal(sendControl(t, s, "GET", "/api/v1/health", nil, 200), &health); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(sendControl(t, s, "GET", "/api/dashboard", nil, 200), &dashboard); err != nil {
			t.Fatal(err)
		}
		if health.Gateway.Accounting != want || dashboard.Accounting != want {
			t.Fatalf("got %q and %q, want %q", health.Gateway.Accounting, dashboard.Accounting, want)
		}
	}
	check(s, "ok")
	check(NewServer(ServerOptions{Demo: true}), "ok")
	if err := os.MkdirAll(filepath.Join(fc.StateDir, "state", "ledger.journal", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, refusal := policies.Admit(nil, 0); refusal == nil {
		t.Fatal("admitted a request that could not be counted")
	}
	check(s, "unsaved")
}
