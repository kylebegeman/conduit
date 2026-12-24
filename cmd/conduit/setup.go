package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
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
		fatalf("%s has no dashboard. Add listeners.control to it, or start it with conduit serve", path)
	}

	dashboard := defaultControlURL()
	// Running accounts inside Conduit silences os.Stdout, and the dashboard answers after that.
	out := os.Stdout
	show := func() {
		// Over SSH the browser is on another computer, which cannot reach this address.
		if u, err := launchURL(dashboard); err == nil && !*noBrowser && os.Getenv("SSH_CONNECTION") == "" && openBrowser(u.String()) {
			fmt.Fprintf(out, "Opened the dashboard at %s. Connect your first account there.\n", bareOrigin(dashboard))
			return
		}
		fmt.Fprintf(out, "Open the dashboard on this computer and connect your first account: %s\n", bareOrigin(dashboard))
	}
	if answersJSON(dashboard + "/api/v1/health") {
		fmt.Println("Conduit is already running.")
		show()
		return
	}
	if err == nil {
		writeStarting(out, fc)
	}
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
