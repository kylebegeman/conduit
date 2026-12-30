package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kylebegeman/conduit/internal/config"
)

func runT3Code(args []string) {
	fs := flag.NewFlagSet("t3-code", flag.ExitOnError)
	path := fs.String("config", config.DefaultConfigPath(), "Gateway config file")
	client := fs.String("client", "", "Gateway client (default: configured default client or personal)")
	device := fs.String("device", "", "Use this client's device key")
	copyArgs := fs.Bool("copy", false, "Copy launch arguments instead of printing them")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fatalf("usage: conduit t3-code [--client NAME] [--device NAME] [--config PATH] [--copy]")
	}
	fc, err := config.LoadFile(*path)
	if errors.Is(err, os.ErrNotExist) {
		fatalf("t3-code: could not load gateway configuration. Check --config or run conduit init")
	}
	if err != nil {
		fatalf("t3-code: could not load gateway configuration. See what to correct with conduit doctor")
	}
	binary, err := os.Executable()
	if err != nil {
		fatalf("t3-code: cannot locate the Conduit executable")
	}
	line, err := t3LaunchArgs(fc, binary, *client, *device)
	if err != nil {
		fatalf("t3-code: %v", err)
	}
	if *copyArgs {
		if err := copyToClipboard(line); err != nil {
			fatalf("t3-code: %v. Run without --copy to print the launch arguments", err)
		}
		fmt.Println("Paste into T3 Code → Settings → Providers → Codex → Launch arguments.")
		return
	}
	fmt.Println(line)
}

// T3 tokenizes launch arguments before Codex parses the -c values as TOML.
// JSON string escaping works for TOML basic strings. Escape apostrophes too
// so even a path like /Users/O'Brien stays inside its single-quoted argument.
func t3String(value string) string {
	b, _ := json.Marshal(value)
	return strings.ReplaceAll(string(b), "'", `\u0027`)
}

// Only name the credential helper. Codex calls it when it needs a token.
// Absolute paths work even when the desktop app has a different PATH or cwd.
func t3LaunchArgs(fc *config.FileConfig, binary, client, device string) (string, error) {
	local := fc.Listeners.Local
	origin := "http://" + dialAddress(local.Addr)
	if _, ok := config.ParseHTTPOrigin(origin); !ok {
		return "", errors.New("the local gateway needs a valid host and numeric port")
	}
	if client == "" {
		client = local.DefaultClient
		if client == "" {
			client = "personal"
		}
	}
	c, ok := fc.Clients[client]
	if !ok {
		return "", errors.New("no matching gateway client. Use --client NAME or check the subscription setup")
	}
	if len(c.Routes) != 0 && !slices.Contains(c.Routes, "responses") {
		return "", errors.New("choose a client that allows the responses route")
	}
	cfg, err := filepath.Abs(fc.ConfigPath)
	if err != nil {
		return "", errors.New("cannot resolve the config file path")
	}
	args := []string{"key", "--config", cfg, "--client", client}
	if device != "" {
		if c.DeviceKeys[device] == "" {
			return "", errors.New("no key configured for this device")
		}
		args = append(args, "--device", device)
	} else if c.Key == "" {
		return "", errors.New("no client key configured. Use --device NAME for a device key")
	}
	for i, arg := range args {
		args[i] = t3String(arg)
	}
	return fmt.Sprintf(`-c 'model_provider="conduit"' -c 'model_providers.conduit={name="Conduit",base_url=%s,wire_api="responses",auth={command=%s,args=[%s]}}'`,
		t3String(origin+"/v1"), t3String(binary), strings.Join(args, ",")), nil
}
