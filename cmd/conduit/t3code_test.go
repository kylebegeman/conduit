package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestT3LaunchArgs(t *testing.T) {
	fc := &config.FileConfig{
		ConfigPath: filepath.Join("Dev team's files", "config.yaml"),
		Clients: map[string]config.ClientConfig{
			"personal": {Key: "fixture-key", Routes: []string{"responses"}},
			"work":     {DeviceKeys: map[string]string{"laptop": "fixture-device"}},
			"chat":     {Key: "fixture-chat", Routes: []string{"chat"}},
		},
	}
	fc.ApplyDefaults()
	bin := `C:\Team's tools\conduit.exe`
	line, err := t3LaunchArgs(fc, bin, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`-c 'model_provider="conduit"' -c 'model_providers.conduit={name="Conduit",base_url="http://127.0.0.1:8317/v1",wire_api="responses",`,
		`auth={command="C:\\Team\u0027s tools\\conduit.exe",args=["key","--config","`,
		`Dev team\u0027s files`, `config.yaml","--client","personal"]}}'`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %q", want, line)
		}
	}
	if strings.Count(line, "'") != 4 || strings.Contains(line, "fixture-") || strings.Contains(line, "--copy") {
		t.Fatalf("unsafe arguments: %s", line)
	}
	fc.Listeners.Local.Addr = "[::]:18317"
	fc.Listeners.Local.DefaultClient = "work"
	line, err = t3LaunchArgs(fc, bin, "", "laptop")
	if err != nil || !strings.Contains(line, "http://[::1]:18317/v1") ||
		!strings.Contains(line, `"--client","work","--device","laptop"`) || strings.Contains(line, "fixture-") {
		t.Fatalf("device args: %q, %v", line, err)
	}
	for _, tc := range [][2]string{{"missing", ""}, {"chat", ""}, {"work", ""}, {"work", "unknown"}} {
		if got, err := t3LaunchArgs(fc, bin, tc[0], tc[1]); err == nil || got != "" {
			t.Errorf("should reject client %q device %q", tc[0], tc[1])
		}
	}
	fc.Listeners.Local.Addr = "user:pass@example.org:8000"
	if got, err := t3LaunchArgs(fc, bin, "personal", ""); err == nil || got != "" {
		t.Error("accepted credentials in gateway address")
	}
}
