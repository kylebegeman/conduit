// Package migration translates an operator-supplied Switchboard snapshot.
// It never starts an engine, resolves a secret or changes an existing file.
package migration

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/pool"
	"gopkg.in/yaml.v3"
)

type Options struct {
	Source         string
	Stage          string // Empty for a dry run.
	Accounts       string // Optional, explicitly supplied private OAuth export.
	PersonalClient string
}

// Report contains counts and fixed messages only. Input paths, map keys,
// labels, decoding errors and provider diagnostics must never reach the CLI.
type Report struct {
	Staged       bool     `json:"staged"`
	SourceFiles  int      `json:"sourceFiles"`
	Ignored      int      `json:"ignoredEntries"`
	History      int      `json:"historyPoints"`
	Expired      int      `json:"expiredHistoryPoints"`
	Clients      int      `json:"clients"`
	Counters     int      `json:"ledgerCounters"`
	Active       int      `json:"activeReservations"`
	CreditModels int      `json:"creditModels"`
	Labels       int      `json:"displayNames"`
	Watches      int      `json:"watches"`
	Backoffs     int      `json:"backoffs"`
	Applied      int      `json:"appliedPolicies"`
	Overrides    int      `json:"overrides"`
	Accounts     int      `json:"accountFiles"`
	Warnings     []string `json:"warnings"`
}

type plan struct {
	Report
	now       time.Time
	settings  pool.PolicySettings
	cfg       config.FileConfig
	files     map[string][]byte
	runtime   map[string]memory
	providers map[string]pool.Provider
}

func (p *plan) save(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return errors.New("cannot encode converted state")
	}
	p.files[name] = append(raw, '\n')
	return nil
}

func Run(opts Options) (Report, error) {
	return run(opts, time.Now().UTC())
}

func run(opts Options, now time.Time) (Report, error) {
	source, err := openInput(opts.Source)
	if err != nil {
		return Report{}, errors.New("--source must be a private snapshot directory")
	}
	defer source.Close()
	p := plan{
		now:       now,
		settings:  pool.DefaultPolicySettings(),
		runtime:   make(map[string]memory),
		files:     make(map[string][]byte),
		providers: make(map[string]pool.Provider),
	}
	// Never inherit the starter config's paid model list for an absent field.
	p.settings.CodexCreditModels = []string{}
	inputs := []struct {
		name    string
		max     int64
		convert func([]byte) error
	}{
		{"controller.json", 128 << 10, p.controller},
		{"clients.json", 128 << 10, func(raw []byte) error { return p.clients(raw, opts.PersonalClient) }},
		{"native-resource-ledger.json", 128 << 10, p.ledger},
		{"account-metadata.json", 8 << 20, p.metadata},
		{"limits-history.json", 32 << 20, p.history},
		{"status.json", 8 << 20, p.status},
		{"controller-applied.json", 8 << 20, p.applied},
		{"overrides.json", 128 << 10, p.overrides},
	}
	for _, input := range inputs {
		if !source.has(input.name) {
			continue
		}
		raw, err := source.read(input.name, input.max)
		if err != nil {
			return Report{}, fmt.Errorf("%s must be a private, bounded regular JSON file", input.name)
		}
		if err := input.convert(raw); err != nil {
			return Report{}, fmt.Errorf("%s: %w", input.name, err)
		}
		p.SourceFiles++
	}
	if p.SourceFiles == 0 {
		return Report{}, errors.New("no supported Switchboard state files found")
	}
	if err := p.saveRuntime(); err != nil {
		return Report{}, err
	}
	p.Ignored = len(source.names) - p.SourceFiles
	if p.Ignored > 0 {
		p.Warnings = append(p.Warnings, "Unrecognized entries were skipped without opening them. Review the snapshot inventory.")
	}
	if p.Clients == 0 {
		if opts.PersonalClient != "" {
			return Report{}, errors.New("--personal-client requires clients.json")
		}
		p.Warnings = append(p.Warnings, "No saved client policies. Configure clients before cutover.")
	}
	if p.Counters == 0 {
		for _, cl := range p.cfg.Clients {
			if cl.RequestsPerDay > 0 || cl.TokensPerDay > 0 {
				return Report{}, errors.New("daily budgets require native-resource-ledger.json")
			}
		}
		p.Warnings = append(p.Warnings, "No saved accounting ledger. Confirm the snapshot is complete.")
	}
	p.CreditModels = len(p.settings.CodexCreditModels)
	if p.CreditModels == 0 {
		p.Warnings = append(p.Warnings, "No explicit credit models. Paid Codex routing is disabled.")
	} else {
		p.Warnings = append(p.Warnings, "Review the explicit paid Codex model patterns before cutover.")
	}
	if err := p.save("state/settings.json", p.settings); err != nil {
		return Report{}, err
	}
	var accounts *inputDir
	if opts.Accounts != "" {
		accounts, err = openInput(opts.Accounts)
		if err != nil {
			return Report{}, errors.New("--accounts must be a separate private export directory")
		}
		defer accounts.Close()
		if accounts.same(source) || p.copyAccounts(accounts) != nil {
			return Report{}, errors.New("invalid account export: use only private supported OAuth JSON files in a separate directory")
		}
		p.Warnings = append(p.Warnings, "Account transfers may rotate tokens when started. Keep the old engine stopped and prepare to sign in again on rollback.")
	} else {
		p.Warnings = append(p.Warnings, "No account files read. Sign in separately and verify account names before cutover.")
	}

	dst, err := destination(opts.Stage, source, accounts)
	if err != nil {
		return Report{}, err
	}
	if err := p.configure(dst); err != nil {
		return Report{}, err
	}
	p.Warnings = append(p.Warnings, "Gateway authentication is required. Provision client keys separately. No service or endpoint was changed.")
	if opts.Stage != "" {
		if err := writeStage(dst, p.files); err != nil {
			return Report{}, err
		}
		p.Staged = true
	}
	return p.Report, nil
}

func (p *plan) configure(dir string) error {
	s := p.settings
	p.cfg.Version = 1
	p.cfg.StateDir = dir
	p.cfg.Listeners.Local = config.LocalListenerConfig{Addr: "127.0.0.1:18317", RequireAuth: true, MaxBodyBytes: 32 << 20}
	p.cfg.Listeners.Control.Addr = "127.0.0.1:18318"
	p.cfg.Upstreams = map[string]config.UpstreamConfig{"pool": {
		Kind: "cliproxyapi", Embedded: true, AuthDir: filepath.Join(dir, "accounts"),
		PoolController: &config.PoolControllerConfig{
			Enabled: true, Interval: config.Duration{Duration: time.Duration(s.IntervalSeconds) * time.Second},
			CreditModels: &s.CodexCreditModels, ClaudeRequireExtraUsageDisabled: &s.ClaudeRequireExtraUsageDisabled,
			ResetWindowAlertsEnabled: &s.ResetWindowAlerts, ResetWindowLeadMinutes: s.ResetWindowMinutes,
			ResetWindowMinRemainingPercent: s.ResetMinRemainingPercent,
		},
	}}
	p.cfg.ApplyDefaults()
	if err := p.cfg.Validate(); err != nil {
		return errors.New("converted configuration failed validation")
	}
	raw, err := yaml.Marshal(p.cfg)
	if err != nil {
		return errors.New("cannot encode converted configuration")
	}
	p.files["config.yaml"] = raw
	return nil
}
