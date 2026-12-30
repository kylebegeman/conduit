package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

// runSetup is the whole first run in one command: a configuration if there is none, Conduit
// itself, and the dashboard, which connects the first account and the first tool.
func runSetup(args []string) {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	noBrowser := fs.Bool("no-browser", false, "Print the dashboard address instead of opening it")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		fatalf("setup takes no arguments. To choose a preset, run conduit init first")
	}

	path := config.DefaultConfigPath()
	switch _, err := os.Stat(path); {
	case err == nil:
		fmt.Printf("Using %s\n", path)
	case !errors.Is(err, os.ErrNotExist):
		fatalf("read config: %v", err)
	case path != filepath.Join(config.DefaultStateDir(), "config.yaml"):
		fatalf("CONDUIT_CONFIG names %s, which does not exist. Create that file, or unset CONDUIT_CONFIG", path)
	default:
		initConfig("t3-code", config.DefaultStateDir(), false)
		fmt.Printf("Created %s\n", path)
	}
	fc, err := config.LoadFile(path)
	if err == nil && fc.Listeners.Control.Addr == "" {
		if err := fc.CheckUnknown(); err != nil {
			fatalf("%v", err)
		}
		fatalf("%s has no dashboard. Add listeners.control to it, or start it with conduit serve", path)
	}

	dashboard := defaultControlURL()
	// Running accounts inside Conduit silences os.Stdout, and the dashboard answers after that.
	out := os.Stdout
	hasPool := err != nil || fc.HasPool()
	show := func() {
		opened, open := "Opened the dashboard at %s. Connect your first account there.\n", "Open the dashboard on this computer and connect your first account: %s\n"
		if !hasPool {
			opened, open = "Opened the dashboard at %s.\n", "Open the dashboard on this computer: %s\n"
		}
		// Over SSH the browser is on another computer, which cannot reach this address.
		if u, err := launchURL(dashboard); err == nil && !*noBrowser && os.Getenv("SSH_CONNECTION") == "" && openBrowser(u.String()) {
			fmt.Fprintf(out, opened, bareOrigin(dashboard))
			return
		}
		fmt.Fprintf(out, open, bareOrigin(dashboard))
	}
	aboutPool := func() {
		if !hasPool {
			fmt.Printf("This configuration has no subscription pool, so there is no account to connect. Requests go straight to %s.\n%s\n",
				listWords(slices.Sorted(maps.Keys(fc.Upstreams))), asTyped(poolAdvice()))
		}
	}
	if answersJSON(dashboard + "/api/v1/health") {
		fmt.Println("Conduit is already running.")
		aboutPool()
		show()
		return
	}
	if err == nil {
		err = fc.CheckUnknown()
	}
	if err != nil {
		fatalf("%v", err)
	}
	aboutPool()
	writeStarting(out, fc)
	go func() {
		for range 100 {
			if answersJSON(dashboard + "/api/v1/health") {
				show()
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	serve([]string{"--config", path}, false)
}

// poolAdvice is how to go from a setup without subscriptions to one that has them.
func poolAdvice() string {
	command := "conduit init --preset t3-code --force"
	// CONDUIT_CONFIG can name a file in another folder, and init has to replace that one.
	if path := config.DefaultConfigPath(); filepath.Base(path) == "config.yaml" && filepath.Dir(path) != filepath.Clean(config.DefaultStateDir()) {
		command += " --state-dir " + shellWord(filepath.Dir(path))
	}
	return "To use subscriptions, stop Conduit, run " + command + ", then conduit setup. The old config.yaml is kept as a backup."
}

// writeStarting is what a person wants to know when Conduit starts in their terminal. The log
// that follows is for everyone else.
func writeStarting(w io.Writer, fc *config.FileConfig) {
	fmt.Fprintln(w, "Starting Conduit. It runs for as long as this window is open.")
	dashboard := ""
	for _, c := range fc.Listeners.Controls() {
		if dashboard == "" && c.Addr != "" && c.DashboardEnabled() {
			dashboard = origin(c.Addr, c.TLS != nil)
			fmt.Fprintf(w, "Dashboard:          %s\n", dashboard)
		}
	}
	fmt.Fprintf(w, "Address for tools:  %s/v1\n", origin(fc.Listeners.Local.Addr, false))
	if fc.ConfigPath == "" {
		// No config file: one server is behind it, named by a flag, the environment or a default.
		server, more := "the server at "+bareOrigin(fc.Upstreams["default"].URL), "Subscriptions and a dashboard start"
		if server == "the server at http://127.0.0.1:11434" {
			server = "Ollama at http://127.0.0.1:11434"
		}
		if dashboard != "" {
			more = "Subscriptions start"
		}
		fmt.Fprintf(w, "Requests go to %s.\n", server)
		fmt.Fprintln(w, asTyped(more+" with conduit setup. Press Ctrl+C before you run it."))
		return
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	install := "conduit service install"
	if path, err := filepath.Abs(fc.ConfigPath); err == nil && path != config.DefaultConfigPath() {
		install += " --config " + shellWord(path)
	}
	fmt.Fprintln(w, asTyped("To start it at login instead, press Ctrl+C later and run "+install+"."))
}

func origin(addr string, tls bool) string {
	if tls {
		return "https://" + dialAddress(addr)
	}
	return "http://" + dialAddress(addr)
}
