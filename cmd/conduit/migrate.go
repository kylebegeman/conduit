package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/kylebegeman/conduit/internal/migration"
)

func runMigrate(args []string) {
	if err := migrate(args, os.Stdout); err != nil {
		fatalf("migrate: %v", err)
	}
}

func migrate(args []string, out io.Writer) error {
	var opts migration.Options
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	// Flag parser diagnostics can echo private arguments.
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.Source, "source", "", "Private Switchboard snapshot directory")
	fs.StringVar(&opts.Stage, "stage", "", "Write a new private Conduit directory (default is a read-only dry run)")
	fs.StringVar(&opts.PersonalClient, "personal-client", "", "Interactive resource name, required with clients.json")
	fs.StringVar(&opts.Accounts, "accounts", "", "Opt in to reading a separate private OAuth export directory")
	dryRun := fs.Bool("dry-run", false, "Validate without writing (the default). Cannot be combined with --stage")
	asJSON := fs.Bool("json", false, "Print only aggregate counts and warnings as JSON")
	if err := fs.Parse(args); err == flag.ErrHelp {
		fmt.Fprintln(out, "Usage: conduit migrate --source DIR [--personal-client NAME] [--accounts DIR] [--stage NEW_DIR] [--json]")
		fs.SetOutput(out)
		fs.PrintDefaults()
		return nil
	} else if err != nil || fs.NArg() != 0 || opts.Source == "" {
		return errors.New("expected --source DIR and supported options. See conduit migrate --help")
	}
	if *dryRun && opts.Stage != "" {
		return errors.New("choose either --dry-run or --stage")
	}
	r, err := migration.Run(opts)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(r)
	}
	mode := "Dry run complete. No files written."
	if r.Staged {
		mode = "Staged a new private Conduit directory. The source is unchanged."
	}
	fmt.Fprintln(out, mode)
	fmt.Fprintf(out, "State files %d, ignored entries %d, history points %d, expired points %d\n", r.SourceFiles, r.Ignored, r.History, r.Expired)
	fmt.Fprintf(out, "Clients %d, ledger counters %d, active reservations %d, credit patterns %d\n", r.Clients, r.Counters, r.Active, r.CreditModels)
	fmt.Fprintf(out, "Display names %d, watches %d, backoffs %d, applied policies %d, overrides %d, account files %d\n", r.Labels, r.Watches, r.Backoffs, r.Applied, r.Overrides, r.Accounts)
	for _, warning := range r.Warnings {
		fmt.Fprintln(out, warning)
	}
	return nil
}
