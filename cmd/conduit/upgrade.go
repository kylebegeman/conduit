package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kylebegeman/conduit/internal/upgrade"
)

func runUpgrade(args []string)  { runReplacement("upgrade", args) }
func runRollback(args []string) { runReplacement("rollback", args) }

func runReplacement(command string, args []string) {
	req, err := parseReplacement(command, args, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fatalf("%s: %v", command, err)
	}
	result, err := upgrade.Replace(context.Background(), req)
	if err != nil {
		fatalf("%s: %v", command, err)
	}
	fmt.Printf("Installed %s at %q\nSHA-256: %s\nBackup: %q\nBackup SHA-256: %s\n",
		result.Version, req.Target, strings.ToLower(req.SHA256), result.Backup, result.BackupSHA256)
	fmt.Println("Save the backup path and both digests for rollback. Only the binary changed.")
	// The program to use from here on is the one that was replaced, not the one running this.
	tool := programWord(req.Target)
	fmt.Printf("Restart the foreground process, or run %s service restart for a login service.\n", tool)
	fmt.Printf("Check %s status and the gateway /healthz before resuming traffic. See docs/upgrades.md.\n", tool)
}

func parseReplacement(command string, args []string, stderr io.Writer) (upgrade.Request, error) {
	var req upgrade.Request
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: conduit %s [flags]\nDrain traffic and stop Conduit first. This command runs the verified binary's version check locally.\n", command)
		fs.PrintDefaults()
	}
	source := "from"
	if command == "rollback" {
		source = "backup"
	}
	fs.StringVar(&req.Source, source, "", "Absolute path to a local Conduit executable (required)")
	fs.StringVar(&req.Target, "target", "", "Absolute path to the installed Conduit executable (required)")
	fs.StringVar(&req.SHA256, "sha256", "", "Trusted SHA-256 of the input binary itself (required)")
	fs.StringVar(&req.CurrentSHA256, "current-sha256", "", "Expected installed SHA-256 (required for rollback)")
	if err := fs.Parse(args); err != nil {
		return req, err
	}
	if fs.NArg() != 0 {
		return req, errors.New("unexpected positional arguments")
	}
	if req.Source == "" || req.Target == "" || req.SHA256 == "" {
		return req, fmt.Errorf("--%s, --target and --sha256 are required", source)
	}
	if command == "rollback" && req.CurrentSHA256 == "" {
		return req, errors.New("--current-sha256 is required to avoid rolling back an unexpected installation")
	}
	return req, nil
}
