//go:build unix

package migration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
)

func TestNoClobberOrImplicitAccountReads(t *testing.T) {
	opts := fixture(t)
	// An unrelated export can be unreadable. Without the opt-in its content
	// is irrelevant, even if someone put it next to controller.json.
	put(t, opts.Source, "unsafe.json", "not an account")
	opts.Accounts = ""
	result, err := run(opts, instant)
	check(t, err)
	if result.Accounts != 0 || result.Ignored != 2 {
		t.Fatal("looked for accounts outside an explicit export directory")
	}
	check(t, os.WriteFile(filepath.Join(opts.Stage, "marker"), []byte("keep"), 0600))
	before := readTree(t, opts.Stage)
	alias := filepath.Join(filepath.Dir(opts.Stage), "alias")
	check(t, os.Symlink(opts.Source, alias))
	for _, path := range []string{opts.Source, opts.Stage, alias, filepath.Join(alias, "inside"), filepath.Join(opts.Source, "inside")} {
		attempt := opts
		attempt.Stage = path
		if _, err := run(attempt, instant); err == nil {
			t.Fatal("accepted existing directory or nested destination")
		}
	}
	if !reflect.DeepEqual(before, readTree(t, opts.Stage)) {
		t.Fatal("repeat stage changed existing output")
	}
	if _, err := os.Stat(filepath.Join(opts.Source, "inside")); !os.IsNotExist(err) {
		t.Fatal("nested staging changed source")
	}
}

func TestRejectUnsafeInputsBeforeWriting(t *testing.T) {
	cases := map[string]func(*testing.T, *Options){
		"directory mode":      func(t *testing.T, o *Options) { check(t, os.Chmod(o.Source, 0755)) },
		"account mode":        func(t *testing.T, o *Options) { check(t, os.Chmod(filepath.Join(o.Accounts, "sample.json"), 0644)) },
		"state mode":          func(t *testing.T, o *Options) { check(t, os.Chmod(filepath.Join(o.Source, "controller.json"), 0644)) },
		"nested account path": func(t *testing.T, o *Options) { check(t, os.Mkdir(filepath.Join(o.Accounts, "nested"), 0700)) },
		"account is state":    func(t *testing.T, o *Options) { o.Accounts = o.Source },
		"account symlink": func(t *testing.T, o *Options) {
			check(t, os.Symlink("sample.json", filepath.Join(o.Accounts, "link.json")))
		},
		"source symlink": func(t *testing.T, o *Options) {
			target := o.Source
			o.Source = filepath.Join(filepath.Dir(o.Source), "link")
			check(t, os.Symlink(target, o.Source))
		},
		"state symlink": func(t *testing.T, o *Options) {
			check(t, os.Rename(filepath.Join(o.Source, "controller.json"), filepath.Join(o.Source, "backup")))
			check(t, os.Symlink("backup", filepath.Join(o.Source, "controller.json")))
		},
		"hardlink": func(t *testing.T, o *Options) {
			check(t, os.Link(filepath.Join(o.Accounts, "sample.json"), filepath.Join(o.Source, "link")))
		},
		"missing policy role": func(t *testing.T, o *Options) { o.PersonalClient = "" },
		"missing daily ledger": func(t *testing.T, o *Options) {
			check(t, os.Remove(filepath.Join(o.Source, "native-resource-ledger.json")))
		},
		"oversize": func(t *testing.T, o *Options) { put(t, o.Source, "controller.json", "{}"+strings.Repeat(" ", 128<<10)) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			opts := fixture(t)
			mutate(t, &opts)
			mustReject(t, opts)
		})
	}
}

func mustReject(t *testing.T, opts Options) {
	t.Helper()
	_, err := run(opts, instant)
	if err == nil {
		t.Fatal("unsafe input accepted")
	}
	if strings.Contains(err.Error(), "synthetic-private-marker") || strings.Contains(err.Error(), "sample.json") ||
		strings.Contains(err.Error(), opts.Source) {
		t.Fatal("error exposed an input")
	}
	if _, err := os.Stat(opts.Stage); !os.IsNotExist(err) {
		t.Fatal("failed validation created a stage")
	}
}

func TestRejectInvalidData(t *testing.T) {
	for _, test := range []struct{ label, file, data string }{
		{"duplicate policy", "controller.json", `{"codexCreditModels":[],"codexCreditM\u006fdels":["*"]}`},
		{"ambiguous policy", "controller.json", `{"codexCreditModels":[],"CodexCreditModels":["*"]}`},
		{"null controller", "controller.json", "null"},
		{"null credits", "controller.json", `{"codexCreditModels":null}`},
		{"invalid pattern", "controller.json", `{"codexCreditModels":["[]"]}`},
		{"extra usage", "controller.json", `{"claudeRequireExtraUsageDisabled":false}`},
		{"missing limit", "clients.json", strings.Replace(clients, `"tokensPerDay":1000,`, "", 1)},
		{"invalid limit", "clients.json", strings.Replace(clients, `"tokensPerDay":1000`, `"tokensPerDay":0`, 1)},
		{"unrestricted app", "clients.json", strings.Replace(clients, `"allowedModels":[]`, `"allowedModels":null`, 1)},
		{"app provider", "clients.json", strings.Replace(clients, "gemini-test", "gpt-claude", 1)},
		{"ci model", "clients.json", strings.Replace(clients, "claude-sonnet-5-5", "claude-other", 1)},
		{"unknown version", "clients.json", strings.Replace(clients, `"version":3`, `"version":4`, 1)},
		{"bad ledger", "native-resource-ledger.json", ledger + "{}"},
		{"missing charge", "native-resource-ledger.json", strings.Replace(ledger, `"tokens":800,`, "", 1)},
		{"unsupported hold", "native-resource-ledger.json", strings.Replace(ledger, `"active":1`, `"active":1,"reservedTokens":99`, 1)},
		{"future ledger", "native-resource-ledger.json", strings.Replace(ledger, "2025-05-08", "2025-05-09", 1)},
		{"older active", "native-resource-ledger.json", strings.Replace(ledger, "2025-05-08", "2025-05-07", 1)},
		{"negative counter", "native-resource-ledger.json", strings.Replace(ledger, `"active":1`, `"active":-1`, 1)},
		{"history schema", "limits-history.json", `[{"account":"sample.json","provider":"codex","at":1,"sessionUsed":11}]`},
		{"unknown setting", "controller.json", `{"synthetic-private-marker":"bad"}`},
		{"bad pause", "status.json", `{"updatedAt":"2025-05-08T11:30:00Z","accounts":[{"name":"sample.json","provider":"codex","state":"unknown","usagePausedUntil":"invalid"}]}`},
		{"credit exception", "overrides.json", `[{"kind":"pin","provider":"codex","account":"sample.json","allowCredits":true}]`},
		{"injected proxy", "sample.json", `{"type":"codex","access_token":"synthetic-private-marker","proxy_url":"invalid"}`},
		{"unknown credential", "sample.json", `{"type":"other","access_token":"synthetic-private-marker"}`},
		{"token missing", "sample.json", `{"type":"codex"}`},
	} {
		t.Run(test.label, func(t *testing.T) {
			opts := fixture(t)
			dir := opts.Source
			if test.file == "sample.json" {
				dir = opts.Accounts
			}
			put(t, dir, test.file, test.data)
			mustReject(t, opts)
		})
	}
}

func TestLegacyAndExplicitCreditSettings(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			opts := fixture(t)
			for file, data := range map[string]string{"clients.json": clients, "native-resource-ledger.json": ledger} {
				var src map[string]any
				check(t, json.Unmarshal([]byte(data), &src))
				src["version"] = version
				// V1 has the interactive and two app clients. V2 added CI.
				rows := src["clients"].(map[string]any)
				delete(rows, "worker")
				if version == 1 {
					delete(rows, "ci")
				}
				raw, err := json.Marshal(src)
				check(t, err)
				put(t, opts.Source, file, string(raw))
			}
			put(t, opts.Source, "controller.json", `{"codexCreditModels":["gpt-test","gpt-trial-*"]}`)
			report, err := run(opts, instant)
			check(t, err)
			if report.CreditModels != 2 || report.Clients != version+2 {
				t.Fatal("legacy client set or explicit credit list changed")
			}
			fc, err := config.LoadFile(filepath.Join(opts.Stage, "config.yaml"))
			check(t, err)
			ctrl := pool.NewController(nil, pool.DefaultPolicySettings(), fc.StateDir, false, nil, nil)
			if !reflect.DeepEqual(ctrl.Snapshot().Settings.CodexCreditModels, []string{"gpt-test", "gpt-trial-*"}) {
				t.Fatal("lost explicit credit patterns")
			}
			manager, err := policy.NewManager(t.Context(), fc, func() time.Time { return instant })
			check(t, err)
			_, _, day := manager.Snapshot()
			if day.Clients["personal"].Tokens != 800 {
				t.Fatal("lost legacy charges")
			}
		})
	}
}

func TestLabelledHistoryAndUTCReset(t *testing.T) {
	opts := fixture(t)
	put(t, opts.Source, "limits-history.json", fmt.Sprintf(`[
		{"account":"third.json","provider":"xai","at":%d,"session":null,"weekly":{"id":"subscription","kind":"weekly","label":"Weekly","usedPercent":66,"resetsAt":null},"credits":null,"scoped":[]},
		{"account":"fourth.json","provider":"claude","at":%d,"session":null,"weekly":null,"scoped":[{"model":"Example","usedPercent":38,"resetsAt":null}],"credits":null}
	]`, instant.Add(-time.Hour).UnixMilli(), instant.Add(-time.Minute).UnixMilli()))
	older := strings.ReplaceAll(ledger, "2025-05-08", "2025-05-07")
	put(t, opts.Source, "native-resource-ledger.json", strings.Replace(older, `"active":1`, `"active":0`, 1))
	_, err := run(opts, instant)
	check(t, err)
	fc, err := config.LoadFile(filepath.Join(opts.Stage, "config.yaml"))
	check(t, err)
	now := func() time.Time { return instant }
	ctrl := pool.NewController(nil, pool.DefaultPolicySettings(), fc.StateDir, false, nil, now)
	h := ctrl.History("", 168)
	if len(h) != 2 || *h[0].WeeklyUsed != 66 || h[1].Scoped[0].UsedPercent != 38 {
		t.Fatal("missing labelled or scoped observations")
	}
	manager, err := policy.NewManager(t.Context(), fc, now)
	check(t, err)
	_, _, day := manager.Snapshot()
	if day.Day != instant.Format(time.DateOnly) || day.Clients["personal"].Requests != 0 || day.Clients["personal"].Tokens != 0 {
		t.Fatal("previous day carried over")
	}
}
