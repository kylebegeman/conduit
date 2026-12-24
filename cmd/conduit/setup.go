package main

import (
	"errors"
	"flag"
	"fmt"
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
	if fc, err := config.LoadFile(path); err == nil && fc.Listeners.Control.Addr == "" {
		fatalf("%s has no dashboard. Add listeners.control to it, or start it with conduit serve", path)
	}

	dashboard := defaultControlURL()
	show := func() {
		// Over SSH the browser is on another computer, which cannot reach this address.
		if u, err := launchURL(dashboard); err == nil && !*noBrowser && os.Getenv("SSH_CONNECTION") == "" && openBrowser(u.String()) {
			fmt.Printf("Opened the dashboard at %s. Connect your first account there.\n", bareOrigin(dashboard))
			return
		}
		fmt.Printf("Open the dashboard on this computer and connect your first account: %s\n", bareOrigin(dashboard))
	}
	if answersJSON(dashboard + "/api/v1/health") {
		fmt.Println("Conduit is already running.")
		show()
		return
	}
	fmt.Println("Starting Conduit. It runs for as long as this window is open.")
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		fmt.Println("To start it at login instead, press Ctrl+C later and run conduit service install.")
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
	runServe([]string{"--config", path})
}
