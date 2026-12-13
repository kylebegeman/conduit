//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/migration"
)

func TestMigrateDefaultAndStage(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "private-source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "controller.json"), []byte(`{"intervalSeconds":120}`), 0600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, "candidate")
	t.Setenv("CONDUIT_STATE_DIR", stage)
	var out bytes.Buffer
	if err := migrate([]string{"--source", source}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Dry run") || strings.Contains(out.String(), source) {
		t.Fatal("expected a private dry run")
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("dry run modified state")
	}
	out.Reset()
	args := []string{"--source", source, "--stage", stage, "--json"}
	if err := migrate(args, &out); err != nil {
		t.Fatal(err)
	}
	var report migration.Report
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Staged || report.CreditModels != 0 || strings.Contains(out.String(), dir) {
		t.Fatal("expected aggregate JSON and no inferred credit permissions")
	}
	fc, err := config.LoadFile(filepath.Join(stage, "config.yaml"))
	if err != nil || !fc.Listeners.Local.RequireAuth || len(*fc.Upstreams["pool"].PoolController.CreditModels) != 0 {
		t.Fatal("unsafe defaults")
	}
	if err := migrate(args, &out); err == nil {
		t.Fatal("accepted existing target")
	}
}

func TestMigrateArgumentErrorsArePrivate(t *testing.T) {
	for _, args := range [][]string{nil, {"--private-marker"}, {"--json=private-marker"}, {"--source", "private-marker", "--stage", "unused", "--dry-run"}, {"--source", "private-marker", "extra"}} {
		var out bytes.Buffer
		err := migrate(args, &out)
		if err == nil || strings.Contains(err.Error(), "private-marker") || out.Len() != 0 {
			t.Fatal("invalid flags accepted or disclosed")
		}
	}
}
