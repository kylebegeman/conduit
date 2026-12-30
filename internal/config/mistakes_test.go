package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadText(t *testing.T, text string) (*FileConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return LoadForServing(path)
}

const plainUpstream = "upstreams: {local: {kind: openai, url: 'http://127.0.0.1:1'}}\n"

// Every setting that v0.3.1 to v0.3.5 read, documented or wrote. An upgrade must accept them all.
const everySetting = `version: 1
state_dir: "/tmp/conduit-fixture"
listeners:
  local:
    addr: "127.0.0.1:8317"
    require_auth: true
    default_client: personal
    max_body_bytes: 134217728
    cors: &cors
      allowed_origins: ["http://localhost:3000"]
      allow_private_network: true
  control:
    addr: "127.0.0.1:8318"
    dashboard: true
    read_only: false
    basic_auth_key: "env:FIXTURE"
    ui_overrides_dir: "/tmp/conduit-fixture/ui"
    allowed_origins: ["https://dashboard.example.org"]
    tls: {cert_file: "a.crt", key_file: "a.key"}
  additional_controls:
    - addr: "127.0.0.1:9443"
      read_only: true
      tls: {tls_json_file: "a.json"}
      cloudflare_access:
        team_origin: "https://team.example.org"
        audience: fixture
        allowed_subjects: ["someone"]
  restricted:
    - {name: hub, addr: "127.0.0.1:8321", require_auth: true, allow_management: false, cors: *cors, max_body_bytes: 1}
timeouts: {response_header: 60s, stream_idle: 15m, drain_shutdown: 30s, body_read: 30}
cooldowns: {default: 30s, persist: true}
upstreams:
  pool:
    kind: cliproxyapi
    url: "http://127.0.0.1:8316/v1"
    api_key: "env:FIXTURE"
    management_key: "env:FIXTURE"
    static_models: [one]
    managed: true
    binary: "/bin/true"
    config: "engine.yaml"
    args: ["--config", "engine.yaml"]
    pool_controller:
      enabled: true
      interval: 180s
      credit_models: []
      claude_require_extra_usage_disabled: true
      reset_window_alerts: true
      reset_window_lead_minutes: 120
      reset_window_min_remaining_percent: 20
routes:
  - match: ["*"]
    upstream: pool
resources: {max_concurrent: 16, interactive_reserved: 4}
clients:
  personal: &personal
    key: "env:FIXTURE"
    device_keys: {laptop: "env:FIXTURE"}
    interactive: true
    allow_websockets: true
    allow_device_header: true
    allow_thread_header: true
    compress_tool_images: true
    credits: inherit
  app:
    <<: *personal
    upstream_key: "env:FIXTURE"
    native_identity: app
    routes: [models, responses]
    allowed_models: ["gpt-example"]
    forbid_model_substrings: [claude]
    provider_pins: {"gpt-*": "codex/"}
    max_concurrent: 2
    requests_per_day: 100
    tokens_per_day: 250000
    max_output_tokens: 2048
    max_body_bytes: 1024
    canonicalize_json: true
    strict_routing_fields: true
notifications: {desktop: false}
compat: {switchboard_api: true}
`

func TestEverySettingSinceFirstReleaseIsKnown(t *testing.T) {
	fc, err := loadText(t, everySetting)
	if err != nil || len(fc.Unknown) != 0 {
		t.Fatalf("a valid file was questioned: %v", err)
	}
	embedded := strings.NewReplacer(
		"    url: \"http://127.0.0.1:8316/v1\"\n", "    embedded: true\n    auth_dir: \"/tmp/conduit-fixture/accounts\"\n", "    api_key: \"env:FIXTURE\"\n", "", "    management_key: \"env:FIXTURE\"\n", "",
		"    managed: true\n", "", "    binary: \"/bin/true\"\n", "", "    config: \"engine.yaml\"\n", "", "    args: [\"--config\", \"engine.yaml\"]\n", "", "    native_identity: app\n", "")
	if fc, err = loadText(t, embedded.Replace(everySetting)); err != nil || len(fc.Unknown) != 0 {
		t.Fatalf("a valid embedded file was questioned: %v", err)
	}
}

func TestMistypedRestrictionsAreRefused(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"client route", "clients:\n  app:\n    route: [chat]\n", `Line 4: unknown setting "route" in clients.app. Did you mean routes?`},
		{"client models", "clients:\n  app:\n    allowed_model: [a]\n", `Line 4: unknown setting "allowed_model" in clients.app. Did you mean allowed_models?`},
		{"name from the control API", "clients:\n  app:\n    allowedModels: [a]\n", `unknown setting "allowedModels" in clients.app. Did you mean allowed_models?`},
		{"client limit", "clients:\n  app:\n    request_per_day: 1\n", `Line 4: unknown setting "request_per_day" in clients.app. Did you mean requests_per_day?`},
		{"client nonsense", "clients: {app: {zzz: 1}}\n", `Line 2: unknown setting "zzz" in clients.app. Correct`},
		{"merged client", "x-base: &base\n  request_per_day: 1\nclients:\n  app: {<<: *base}\n  ci: {<<: [*base]}\n", `Line 3: unknown setting "request_per_day" in clients.app. Did you mean requests_per_day? Correct`},
		{"listener", "listeners:\n  local:\n    require_auht: true\n", `Line 4: unknown setting "require_auht" in listeners.local. Did you mean require_auth?`},
		{"listener in a list", "listeners: {restricted: [{name: a, addr: '127.0.0.1:9', max_body: 1}]}\n", `unknown setting "max_body" in listeners.restricted[0]`},
		{"resources", "resources: {max_concurent: 1}\n", `"max_concurent" in resources. Did you mean max_concurrent?`},
		{"clients itself", "cleints: {}\n", `Line 2: unknown setting "cleints". Did you mean clients?`},
		{"listeners itself", "listners: {local: {require_auth: true}}\n", `"listners". Did you mean listeners?`},
		{"saved limits", "state_dri: /tmp/other\n", `"state_dri". Did you mean state_dir?`},
		{"wrong place", "require_auth: true\n", `Line 2: unknown setting "require_auth". It belongs in listeners.local.`},
		{"not indented", "clients:\napp:\n  requests_per_day: 1\n", `Line 3: unknown setting "app".`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadText(t, plainUpstream+tc.text)
			var mistake *FileError
			if !errors.As(err, &mistake) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "config.yaml") {
				t.Fatalf("got %v\nwant %s", err, tc.want)
			}
		})
	}
	// Spending rules sit in the upstream.
	_, err := loadText(t, "upstreams:\n  pool:\n    kind: cliproxyapi\n    url: 'http://127.0.0.1:1'\n    pool_controler: {credit_models: []}\n")
	if err == nil || !strings.Contains(err.Error(), `Line 5: unknown setting "pool_controler" in upstreams.pool. Did you mean pool_controller?`) {
		t.Errorf("spending rules under a mistyped name: %v", err)
	}
	_, err = loadText(t, "upstreams:\n  pool:\n    kind: cliproxyapi\n    url: 'http://127.0.0.1:1'\n    pool_controller:\n      enabled: true\n      credit_model: []\n")
	if err == nil || !strings.Contains(err.Error(), `Line 7: unknown setting "credit_model" in upstreams.pool.pool_controller. Did you mean credit_models?`) {
		t.Errorf("mistyped spending rule: %v", err)
	}
}

func TestOtherUnknownSettingsAreListedOnly(t *testing.T) {
	fc, err := loadText(t, plainUpstream+"timeouts:\n  stream_idel: 5m\ncooldown: {default: 1s}\nx-limits: &limits\n  requests_per_day: 5\nclients: {app: {<<: *limits}}\nnotes: mine\n")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range fc.Unknown {
		got = append(got, u.String())
	}
	want := []string{
		`Line 3: unknown setting "stream_idel" in timeouts. Did you mean stream_idle?`,
		`Line 4: unknown setting "cooldown". Did you mean cooldowns?`,
		`Line 5: unknown setting "x-limits".`,
		`Line 8: unknown setting "notes".`,
	}
	if len(got) != len(want) || fc.Clients["app"].RequestsPerDay != 5 {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) && got[i] != want[i] {
			t.Errorf("got %s\nwant %s", got[i], want[i])
		}
	}
}

func TestAMissingSettingNamesTheMistypedOne(t *testing.T) {
	_, err := loadText(t, "upstreams:\n  local:\n    kind: openai\n    ulr: 'http://127.0.0.1:1'\n")
	if err == nil || !strings.Contains(err.Error(), `Line 4: unknown setting "ulr" in upstreams.local. Did you mean url?`) {
		t.Fatal(err)
	}
}

func TestBrokenFilesNameTheLineAndNoValue(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"indentation", "listeners:\n  local:\n    addr: 'fxSecret:1'\n   control: {}\n", "line 5 is not valid YAML"},
		{"first line", "a: b: c\n", "line 1 is not valid YAML"},
		{"tab", "clients:\n  app:\n\tkey: fxSecret\n", "line 4 is not valid YAML"},
		{"open quote", "clients:\n  app:\n    key: \"fxSecret\n    routes: [chat]\n", "line 4 is not valid YAML"},
		{"open list", "routes: [\nclients:\n  app: {key: fxSecret}\n", "line 2 is not valid YAML"},
		{"unknown anchor", "clients:\n  app: *fxSecret\n", "line 3 is not valid YAML"},
		{"no space", "clients:\n  app:\n    key:fxSecret\n    routes: [chat]\n", "line 5 is not valid YAML"},
		{"wrong type", "clients:\n  app:\n    requests_per_day: fxSecret\n", "line 4 has a value of the wrong type"},
		{"duration", "clients: {}\ntimeouts:\n  stream_idle: fxSecret\n  body_read: [fxSecret]\n", "line 4 has a value of the wrong type, line 5 has a value of the wrong type"},
		{"twice", "clients:\n  app: {key: fxSecret}\n  app: {key: fxSecret}\n", "line 4 repeats a setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := plainUpstream
			if tc.name == "first line" {
				first = ""
			}
			_, err := loadText(t, first+tc.text)
			var mistake *FileError
			if !errors.As(err, &mistake) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "fxSecret") {
				t.Fatalf("got %v\nwant %s", err, tc.want)
			}
		})
	}
	// A key written without the space after its colon becomes part of a name.
	_, err := loadText(t, plainUpstream+"clients: {app: {key:fxSecret}}\n")
	if err == nil || !strings.Contains(err.Error(), "Line 2: unknown setting in clients.app. Check for a missing space after a colon.") || strings.Contains(err.Error(), "fxSecret") {
		t.Error(err)
	}
}
