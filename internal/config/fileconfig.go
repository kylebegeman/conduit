package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var validDeviceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
var validClientNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// Duration wraps time.Duration with YAML string decoding (e.g. "30s", "15m").
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if value.Tag == "!!int" {
		var seconds int64
		if err := value.Decode(&seconds); err != nil {
			return err
		}
		// Let the duration parser enforce the nanosecond range before
		// converting integer seconds, including very large YAML values.
		raw = fmt.Sprintf("%ds", seconds)
	} else if err := value.Decode(&raw); err != nil {
		return durationError(value)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		d.Duration = 0
		return nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return durationError(value)
	}
	d.Duration = parsed
	return nil
}

// A type error keeps the line number and lets the decoder go on to the next mistake.
func durationError(value *yaml.Node) error {
	return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: duration must be a Go duration string or integer seconds", value.Line)}}
}

func (d Duration) MarshalYAML() (any, error) {
	return d.Duration.String(), nil
}

// FileConfig is the full declarative YAML configuration for Conduit.
type FileConfig struct {
	Version       int                       `yaml:"version" json:"version"`
	StateDir      string                    `yaml:"state_dir,omitempty" json:"stateDir,omitempty"`
	Listeners     ListenersConfig           `yaml:"listeners" json:"listeners"`
	Timeouts      TimeoutsConfig            `yaml:"timeouts" json:"timeouts"`
	Cooldowns     CooldownsConfig           `yaml:"cooldowns" json:"cooldowns"`
	Upstreams     map[string]UpstreamConfig `yaml:"upstreams" json:"upstreams"`
	Routes        []RouteRule               `yaml:"routes,omitempty" json:"routes,omitempty"`
	Resources     ResourcesConfig           `yaml:"resources,omitempty" json:"resources,omitempty"`
	Clients       map[string]ClientConfig   `yaml:"clients,omitempty" json:"clients,omitempty"`
	Notifications NotificationsConfig       `yaml:"notifications,omitempty" json:"notifications,omitempty"`
	Compat        CompatConfig              `yaml:"compat,omitempty" json:"compat,omitempty"`

	// Runtime-only metadata (never serialized).
	ConfigPath string `yaml:"-" json:"-"`
	// Unknown lists the names in the file that Conduit ignored.
	Unknown []UnknownSetting `yaml:"-" json:"-"`
}

type NotificationsConfig struct {
	Desktop bool `yaml:"desktop,omitempty" json:"desktop,omitempty"`
}

type ListenersConfig struct {
	AdditionalControls []ControlListenerConfig    `yaml:"additional_controls,omitempty" json:"additionalControls,omitempty"`
	Local              LocalListenerConfig        `yaml:"local" json:"local"`
	Control            ControlListenerConfig      `yaml:"control" json:"control"`
	Restricted         []RestrictedListenerConfig `yaml:"restricted,omitempty" json:"restricted,omitempty"`
}

type CORSFileConfig struct {
	AllowedOrigins      []string `yaml:"allowed_origins,omitempty" json:"allowedOrigins,omitempty"`
	AllowPrivateNetwork *bool    `yaml:"allow_private_network,omitempty" json:"allowPrivateNetwork,omitempty"`
}

type LocalListenerConfig struct {
	Addr          string         `yaml:"addr" json:"addr"`
	CORS          CORSFileConfig `yaml:"cors,omitempty" json:"cors,omitempty"`
	RequireAuth   bool           `yaml:"require_auth,omitempty" json:"requireAuth,omitempty"`
	DefaultClient string         `yaml:"default_client,omitempty" json:"defaultClient,omitempty"`
	MaxBodyBytes  int64          `yaml:"max_body_bytes,omitempty" json:"maxBodyBytes,omitempty"`
}

type ControlTLSConfig struct {
	CertFile    string `yaml:"cert_file,omitempty" json:"certFile,omitempty"`
	KeyFile     string `yaml:"key_file,omitempty" json:"keyFile,omitempty"`
	TLSJSONFile string `yaml:"tls_json_file,omitempty" json:"tlsJsonFile,omitempty"`
}

type CloudflareAccessFileConfig struct {
	TeamOrigin      string   `yaml:"team_origin" json:"teamOrigin"`
	Audience        string   `yaml:"audience" json:"audience"`
	AllowedSubjects []string `yaml:"allowed_subjects,omitempty" json:"allowedSubjects,omitempty"`
}

type ControlListenerConfig struct {
	BasicAuthKey     string                      `yaml:"basic_auth_key,omitempty" json:"-"`
	ReadOnly         bool                        `yaml:"read_only,omitempty" json:"readOnly,omitempty"`
	Addr             string                      `yaml:"addr,omitempty" json:"addr,omitempty"`
	Dashboard        *bool                       `yaml:"dashboard,omitempty" json:"dashboard,omitempty"`
	UIOverridesDir   string                      `yaml:"ui_overrides_dir,omitempty" json:"uiOverridesDir,omitempty"`
	AllowedOrigins   []string                    `yaml:"allowed_origins,omitempty" json:"allowedOrigins,omitempty"`
	TLS              *ControlTLSConfig           `yaml:"tls,omitempty" json:"tls,omitempty"`
	CloudflareAccess *CloudflareAccessFileConfig `yaml:"cloudflare_access,omitempty" json:"cloudflareAccess,omitempty"`
}

func (c ControlListenerConfig) DashboardEnabled() bool {
	if c.Dashboard == nil {
		return true
	}
	return *c.Dashboard
}

type RestrictedListenerConfig struct {
	Name            string         `yaml:"name" json:"name"`
	Addr            string         `yaml:"addr" json:"addr"`
	RequireAuth     *bool          `yaml:"require_auth,omitempty" json:"requireAuth,omitempty"`
	AllowManagement bool           `yaml:"allow_management,omitempty" json:"allowManagement,omitempty"`
	CORS            CORSFileConfig `yaml:"cors,omitempty" json:"cors,omitempty"`
	MaxBodyBytes    int64          `yaml:"max_body_bytes,omitempty" json:"maxBodyBytes,omitempty"`
}

type TimeoutsConfig struct {
	ResponseHeader Duration `yaml:"response_header,omitempty" json:"responseHeader,omitempty"`
	StreamIdle     Duration `yaml:"stream_idle,omitempty" json:"streamIdle,omitempty"`
	DrainShutdown  Duration `yaml:"drain_shutdown,omitempty" json:"drainShutdown,omitempty"`
	BodyRead       Duration `yaml:"body_read,omitempty" json:"bodyRead,omitempty"`
}

type CooldownsConfig struct {
	Default Duration `yaml:"default,omitempty" json:"default,omitempty"`
	Persist *bool    `yaml:"persist,omitempty" json:"persist,omitempty"`
}

func (c CooldownsConfig) PersistEnabled() bool {
	if c.Persist == nil {
		return true
	}
	return *c.Persist
}

type UpstreamConfig struct {
	Embedded       bool                  `yaml:"embedded,omitempty" json:"embedded,omitempty"`
	AuthDir        string                `yaml:"auth_dir,omitempty" json:"-"`
	Kind           string                `yaml:"kind,omitempty" json:"kind,omitempty"` // openai | anthropic | ollama | cliproxyapi
	URL            string                `yaml:"url" json:"url"`
	APIKey         string                `yaml:"api_key,omitempty" json:"-"`
	ManagementKey  string                `yaml:"management_key,omitempty" json:"-"`
	StaticModels   []string              `yaml:"static_models,omitempty" json:"staticModels,omitempty"`
	Managed        bool                  `yaml:"managed,omitempty" json:"managed,omitempty"`
	Binary         string                `yaml:"binary,omitempty" json:"binary,omitempty"`
	Config         string                `yaml:"config,omitempty" json:"config,omitempty"`
	Args           []string              `yaml:"args,omitempty" json:"args,omitempty"`
	PoolController *PoolControllerConfig `yaml:"pool_controller,omitempty" json:"poolController,omitempty"`
}

type PoolControllerConfig struct {
	Enabled                         bool      `yaml:"enabled" json:"enabled"`
	Interval                        Duration  `yaml:"interval,omitempty" json:"interval,omitempty"`
	CreditModels                    *[]string `yaml:"credit_models,omitempty" json:"creditModels,omitempty"`
	ClaudeRequireExtraUsageDisabled *bool     `yaml:"claude_require_extra_usage_disabled,omitempty" json:"claudeRequireExtraUsageDisabled,omitempty"`
	ResetWindowAlertsEnabled        *bool     `yaml:"reset_window_alerts,omitempty" json:"resetWindowAlerts,omitempty"`
	ResetWindowLeadMinutes          int       `yaml:"reset_window_lead_minutes,omitempty" json:"resetWindowLeadMinutes,omitempty"`
	ResetWindowMinRemainingPercent  int       `yaml:"reset_window_min_remaining_percent,omitempty" json:"resetWindowMinRemainingPercent,omitempty"`
	UseBankedResets                 bool      `yaml:"use_banked_resets,omitempty" json:"useBankedResets,omitempty"`
	BankedResetLeadMinutes          int       `yaml:"banked_reset_lead_minutes,omitempty" json:"bankedResetLeadMinutes,omitempty"`
}

// RequireClaudeExtraUsageDisabled defaults to true (fail-closed) when omitted in YAML.
func (p PoolControllerConfig) RequireClaudeExtraUsageDisabled() bool {
	if p.ClaudeRequireExtraUsageDisabled == nil {
		return true
	}
	return *p.ClaudeRequireExtraUsageDisabled
}

// ResetWindowAlerts defaults to true when omitted in YAML.
func (p PoolControllerConfig) ResetWindowAlerts() bool {
	if p.ResetWindowAlertsEnabled == nil {
		return true
	}
	return *p.ResetWindowAlertsEnabled
}

type RouteRule struct {
	Match    []string `yaml:"match" json:"match"`
	Upstream string   `yaml:"upstream" json:"upstream"`
}

type ResourcesConfig struct {
	MaxConcurrent       int `yaml:"max_concurrent,omitempty" json:"maxConcurrent,omitempty"`
	InteractiveReserved int `yaml:"interactive_reserved,omitempty" json:"interactiveReserved,omitempty"`
}

type ClientConfig struct {
	DeviceKeys           map[string]string `yaml:"device_keys,omitempty" json:"-"`
	Key                  string            `yaml:"key,omitempty" json:"-"`
	UpstreamKey          string            `yaml:"upstream_key,omitempty" json:"-"`
	Interactive          bool              `yaml:"interactive,omitempty" json:"interactive,omitempty"`
	AllowWebSockets      bool              `yaml:"allow_websockets,omitempty" json:"allowWebSockets,omitempty"`
	AllowDeviceHeader    bool              `yaml:"allow_device_header,omitempty" json:"allowDeviceHeader,omitempty"`
	AllowThreadHeader    bool              `yaml:"allow_thread_header,omitempty" json:"allowThreadHeader,omitempty"`
	Routes               []string          `yaml:"routes,omitempty" json:"routes,omitempty"`
	AllowedModels        *[]string         `yaml:"allowed_models,omitempty" json:"allowedModels"`
	ForbidModelSubstring []string          `yaml:"forbid_model_substrings,omitempty" json:"forbidModelSubstrings,omitempty"`
	ProviderPins         map[string]string `yaml:"provider_pins,omitempty" json:"providerPins,omitempty"`
	Credits              string            `yaml:"credits,omitempty" json:"credits,omitempty"` // inherit | preserve
	MaxConcurrent        int               `yaml:"max_concurrent,omitempty" json:"maxConcurrent,omitempty"`
	RequestsPerDay       int               `yaml:"requests_per_day,omitempty" json:"requestsPerDay,omitempty"`
	TokensPerDay         int64             `yaml:"tokens_per_day,omitempty" json:"tokensPerDay,omitempty"`
	MaxOutputTokens      int               `yaml:"max_output_tokens,omitempty" json:"maxOutputTokens,omitempty"`
	MaxBodyBytes         int64             `yaml:"max_body_bytes,omitempty" json:"maxBodyBytes,omitempty"`
	CompressToolImages   bool              `yaml:"compress_tool_images,omitempty" json:"compressToolImages,omitempty"`
	CanonicalizeJSON     bool              `yaml:"canonicalize_json,omitempty" json:"canonicalizeJson,omitempty"`
	StrictRoutingFields  bool              `yaml:"strict_routing_fields,omitempty" json:"strictRoutingFields,omitempty"`
	NativeIdentity       string            `yaml:"native_identity,omitempty" json:"nativeIdentity,omitempty"`
}

type CompatConfig struct {
	SwitchboardAPI bool `yaml:"switchboard_api,omitempty" json:"switchboardApi,omitempty"`
}

// HasPool reports whether subscriptions can be connected to this gateway.
func (fc *FileConfig) HasPool() bool {
	for _, up := range fc.Upstreams {
		if up.PoolController != nil && up.PoolController.Enabled && (up.Embedded || up.ManagementKey != "") {
			return true
		}
	}
	return false
}

// DefaultStateDir returns the external live state directory (~/.config/conduit or CONDUIT_STATE_DIR).
func DefaultStateDir() string {
	if env := strings.TrimSpace(os.Getenv("CONDUIT_STATE_DIR")); env != "" {
		return ExpandPath(env)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".conduit"
	}
	return filepath.Join(home, ".config", "conduit")
}

// DefaultConfigPath returns ~/.config/conduit/config.yaml.
func DefaultConfigPath() string {
	if env := strings.TrimSpace(os.Getenv("CONDUIT_CONFIG")); env != "" {
		return ExpandPath(env)
	}
	return filepath.Join(DefaultStateDir(), "config.yaml")
}

// ExpandPath expands a leading ~/ to the user's home directory.
func ExpandPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	if trimmed == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return trimmed
	}
	if strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}

// LoadFile reads, applies defaults to, and validates a YAML FileConfig. It ignores names it
// does not know and lists them in Unknown. A gateway uses LoadForServing instead.
func LoadFile(path string) (*FileConfig, error) {
	resolved := ExpandPath(path)
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", resolved, err)
	}
	var cfg FileConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, &FileError{fmt.Sprintf("parse config %q: %s", resolved, parseProblem(raw, err))}
	}
	cfg.ConfigPath = resolved
	cfg.Unknown = unknownSettings(raw)
	if strings.TrimSpace(cfg.StateDir) == "" {
		cfg.StateDir = DefaultStateDir()
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		if len(cfg.Unknown) > 0 {
			// The setting that is missing is often there under a mistyped name.
			err = fmt.Errorf("%w. %s", err, listUnknown(cfg.Unknown))
		}
		return nil, err
	}
	return &cfg, nil
}

// FromSimpleConfig converts a legacy single-upstream Config (env/flags) into a
// full FileConfig so all gateway features share one code path.
func FromSimpleConfig(c Config) *FileConfig {
	pna := true
	persist := false
	dash := false
	fc := &FileConfig{
		Version: 1,
		Listeners: ListenersConfig{
			Local: LocalListenerConfig{
				Addr:         c.ListenAddr,
				RequireAuth:  c.ClientAPIKey != "",
				MaxBodyBytes: c.MaxBodyBytes,
				CORS: CORSFileConfig{
					AllowedOrigins:      append([]string(nil), c.AllowedOrigins...),
					AllowPrivateNetwork: &pna,
				},
			},
			Control: ControlListenerConfig{
				Dashboard: &dash,
			},
		},
		Timeouts: TimeoutsConfig{
			ResponseHeader: Duration{Duration: c.RequestTimeout},
			StreamIdle:     Duration{Duration: 15 * time.Minute},
			DrainShutdown:  Duration{Duration: 5 * time.Second},
			BodyRead:       Duration{Duration: 30 * time.Second},
		},
		Cooldowns: CooldownsConfig{
			Default: Duration{Duration: c.DefaultCooldown},
			Persist: &persist,
		},
		Upstreams: map[string]UpstreamConfig{
			"default": {
				Kind:         "openai",
				URL:          strings.TrimRight(strings.TrimSpace(c.UpstreamURL), "/"),
				APIKey:       c.UpstreamAPIKey,
				StaticModels: append([]string(nil), c.StaticModels...),
			},
		},
		Routes: []RouteRule{
			{Match: []string{"*"}, Upstream: "default"},
		},
	}
	if c.ClientAPIKey != "" {
		fc.Clients = map[string]ClientConfig{
			"default": {
				Key:               c.ClientAPIKey,
				Interactive:       true,
				AllowWebSockets:   true,
				AllowDeviceHeader: true,
				AllowThreadHeader: true,
				Routes:            AllRoutes(),
				Credits:           "inherit",
			},
		}
	}
	fc.ApplyDefaults()
	return fc
}

// AllRoutes returns the full set of supported inference route names.
func AllRoutes() []string {
	return []string{"models", "responses", "chat", "messages", "messages_count", "gemini"}
}

// ApplyDefaults populates safe defaults across a FileConfig.
func (fc *FileConfig) ApplyDefaults() {
	if fc.Version == 0 {
		fc.Version = 1
	}
	if fc.StateDir != "" {
		fc.StateDir = ExpandPath(fc.StateDir)
	}
	if strings.TrimSpace(fc.Listeners.Local.Addr) == "" {
		fc.Listeners.Local.Addr = "127.0.0.1:8317"
	}
	if fc.Listeners.Local.MaxBodyBytes == 0 {
		fc.Listeners.Local.MaxBodyBytes = 16 << 20
	}
	if len(fc.Listeners.Local.CORS.AllowedOrigins) == 0 {
		fc.Listeners.Local.CORS.AllowedOrigins = append([]string(nil), DefaultAllowedOrigins...)
	}
	for i := range fc.Listeners.Restricted {
		if fc.Listeners.Restricted[i].MaxBodyBytes == 0 {
			fc.Listeners.Restricted[i].MaxBodyBytes = fc.Listeners.Local.MaxBodyBytes
		}
	}
	for _, ctrl := range fc.Listeners.Controls() {
		if ctrl.UIOverridesDir != "" {
			ctrl.UIOverridesDir = ExpandPath(ctrl.UIOverridesDir)
		} else if fc.StateDir != "" {
			ctrl.UIOverridesDir = filepath.Join(fc.StateDir, "ui")
		}
		if ctrl.TLS != nil {
			ctrl.TLS.CertFile = ExpandPath(ctrl.TLS.CertFile)
			ctrl.TLS.KeyFile = ExpandPath(ctrl.TLS.KeyFile)
			ctrl.TLS.TLSJSONFile = ExpandPath(ctrl.TLS.TLSJSONFile)
		}
	}
	if fc.Timeouts.ResponseHeader.Duration <= 0 {
		fc.Timeouts.ResponseHeader.Duration = DefaultResponseHeader
	}
	if fc.Timeouts.StreamIdle.Duration <= 0 {
		fc.Timeouts.StreamIdle.Duration = 15 * time.Minute
	}
	if fc.Timeouts.DrainShutdown.Duration <= 0 {
		fc.Timeouts.DrainShutdown.Duration = 30 * time.Second
	}
	if fc.Timeouts.BodyRead.Duration <= 0 {
		fc.Timeouts.BodyRead.Duration = 30 * time.Second
	}
	if fc.Cooldowns.Default.Duration <= 0 {
		fc.Cooldowns.Default.Duration = 30 * time.Second
	}
	for name, up := range fc.Upstreams {
		up.URL = strings.TrimRight(strings.TrimSpace(up.URL), "/")
		if strings.TrimSpace(up.Kind) == "" {
			up.Kind = "openai"
		}
		if up.Binary != "" {
			up.Binary = ExpandPath(up.Binary)
		}
		if up.Config != "" {
			up.Config = ExpandPath(up.Config)
		}
		up.AuthDir = ExpandPath(up.AuthDir)
		if up.Embedded && up.AuthDir == "" && fc.StateDir != "" {
			up.AuthDir = filepath.Join(fc.StateDir, "accounts")
		}
		fc.Upstreams[name] = up
	}
	for name, cl := range fc.Clients {
		if strings.TrimSpace(cl.Credits) == "" {
			cl.Credits = "inherit"
		}
		if len(cl.Routes) == 0 {
			cl.Routes = AllRoutes()
		}
		if cl.MaxBodyBytes == 0 {
			cl.MaxBodyBytes = fc.Listeners.Local.MaxBodyBytes
		}
		fc.Clients[name] = cl
	}
	// If there is only one upstream and no explicit routes, route everything to it.
	if len(fc.Routes) == 0 && len(fc.Upstreams) == 1 {
		for name := range fc.Upstreams {
			fc.Routes = []RouteRule{{Match: []string{"*"}, Upstream: name}}
		}
	}
}

// Validate checks structural and security invariants of a FileConfig.
func (fc *FileConfig) Validate() error {
	if fc.Version != 1 {
		return fmt.Errorf("unsupported config version %d (expected 1)", fc.Version)
	}
	if !validListener(fc.Listeners.Local.Addr) {
		return errors.New("listeners.local.addr requires host:port")
	}
	if fc.Listeners.Local.MaxBodyBytes < 0 {
		return errors.New("listeners.local.max_body_bytes cannot be negative")
	}
	if len(fc.Upstreams) == 0 {
		return errors.New("at least one upstream must be configured")
	}
	embedded, controllers := 0, 0
	for name, up := range fc.Upstreams {
		if strings.TrimSpace(name) == "" {
			return errors.New("upstream name cannot be empty")
		}
		switch up.Kind {
		case "openai", "anthropic", "ollama", "cliproxyapi":
		default:
			return fmt.Errorf("upstream %q has unsupported kind %q", name, up.Kind)
		}
		if pc := up.PoolController; pc != nil && pc.BankedResetLeadMinutes != 0 && (pc.BankedResetLeadMinutes < 5 || pc.BankedResetLeadMinutes > 2880) {
			return fmt.Errorf("upstream %q: banked_reset_lead_minutes must be between 5 and 2880", name)
		}
		if up.PoolController != nil && up.PoolController.Enabled {
			if up.Kind != "cliproxyapi" {
				return fmt.Errorf("upstream %q requires kind cliproxyapi for pool_controller", name)
			}
			controllers++
		}
		if up.Embedded {
			embedded++
			if up.Kind != "cliproxyapi" || up.Managed || up.Binary != "" || len(up.Args) != 0 ||
				up.URL != "" || up.APIKey != "" || up.ManagementKey != "" || up.Config != "" {
				return fmt.Errorf("embedded upstream %q requires kind cliproxyapi without external URL, keys, binary, config or args", name)
			}
			if up.AuthDir == "" || fc.StateDir == "" || up.PoolController == nil || !up.PoolController.Enabled {
				return fmt.Errorf("embedded upstream %q requires state_dir, auth_dir and an enabled pool controller", name)
			}
			continue
		}
		if up.AuthDir != "" {
			return fmt.Errorf("auth_dir is only supported for embedded upstreams")
		}
		if _, err := ParseUpstreamURL(up.URL); err != nil {
			return fmt.Errorf("upstream %q: %w", name, err)
		}
	}
	if controllers > 1 {
		return errors.New("only one pool controller can be enabled per gateway")
	}
	if embedded > 0 && (embedded != 1 || controllers != 1) {
		return errors.New("embedded mode requires exactly one pool controller")
	}
	if embedded > 0 {
		local := fc.Listeners.Local
		if !local.RequireAuth && !localOnly(local.Addr) {
			return errors.New("embedded gateway requires authentication outside loopback")
		}
		for _, listener := range fc.Listeners.Restricted {
			if listener.RequireAuth != nil && !*listener.RequireAuth && !localOnly(listener.Addr) {
				return errors.New("embedded restricted listeners require authentication outside loopback")
			}
		}
	}
	for i, rule := range fc.Routes {
		if len(rule.Match) == 0 {
			return fmt.Errorf("routes[%d].match must contain at least one pattern", i)
		}
		if _, ok := fc.Upstreams[rule.Upstream]; !ok {
			return fmt.Errorf("routes[%d] references unknown upstream %q", i, rule.Upstream)
		}
	}
	if fc.Resources.MaxConcurrent < 0 || fc.Resources.InteractiveReserved < 0 {
		return errors.New("resources concurrency limits cannot be negative")
	}
	if fc.Resources.InteractiveReserved > 0 && (fc.Resources.MaxConcurrent == 0 || fc.Resources.InteractiveReserved > fc.Resources.MaxConcurrent) {
		return errors.New("resources.interactive_reserved requires resources.max_concurrent >= interactive_reserved")
	}
	seenAddrs := map[string]string{fc.Listeners.Local.Addr: "local"}
	for i, ctrl := range fc.Listeners.Controls() {
		if ctrl.Addr == "" {
			if i == 0 {
				continue
			}
			return errors.New("additional control listener requires addr")
		}
		if !validListener(ctrl.Addr) {
			return errors.New("control listener requires host:port")
		}
		if prev, dup := seenAddrs[ctrl.Addr]; dup {
			return fmt.Errorf("control listener addr %q conflicts with %s", ctrl.Addr, prev)
		}
		seenAddrs[ctrl.Addr] = "control"
		if !localOnly(ctrl.Addr) && ctrl.CloudflareAccess == nil && (ctrl.TLS == nil || ctrl.BasicAuthKey == "") {
			return errors.New("control listener requires access protection outside loopback (Cloudflare Access or TLS with basic_auth_key)")
		}
		if ctrl.BasicAuthKey != "" {
			if ctrl.CloudflareAccess != nil {
				return errors.New("choose either basic_auth_key or cloudflare_access per control listener")
			}
			scheme, ref, ok := strings.Cut(ctrl.BasicAuthKey, ":")
			if !ok || strings.TrimSpace(ref) == "" {
				return errors.New("basic_auth_key requires a secret reference")
			}
			switch scheme {
			case "env", "file", "store", "keychain", "secret-service", "cred-dir":
			default:
				return errors.New("basic_auth_key requires a secret reference")
			}
		}
		if i > 0 && ctrl.CloudflareAccess == nil && ctrl.BasicAuthKey == "" {
			return errors.New("additional control listener requires authentication")
		}
		if err := ctrl.validate(); err != nil {
			return err
		}
	}
	seenRestrictedNames := make(map[string]struct{}, len(fc.Listeners.Restricted))
	for i, rl := range fc.Listeners.Restricted {
		name := strings.TrimSpace(rl.Name)
		if name == "" || strings.TrimSpace(rl.Addr) == "" {
			return fmt.Errorf("listeners.restricted[%d] requires name and addr", i)
		}
		if !validListener(rl.Addr) {
			return fmt.Errorf("listeners.restricted[%d].addr requires host:port", i)
		}
		if _, dup := seenRestrictedNames[name]; dup {
			return fmt.Errorf("duplicate restricted listener name %q", name)
		}
		seenRestrictedNames[name] = struct{}{}
		if rl.RequireAuth != nil && !*rl.RequireAuth {
			return errors.New("restricted listeners require authentication")
		}
		if rl.MaxBodyBytes < 0 {
			return fmt.Errorf("restricted listener %q max_body_bytes cannot be negative", name)
		}
		if prev, dup := seenAddrs[rl.Addr]; dup {
			return fmt.Errorf("restricted listener %q addr %q conflicts with %s", rl.Name, rl.Addr, prev)
		}
		seenAddrs[rl.Addr] = "restricted:" + rl.Name
	}
	for name, cl := range fc.Clients {
		if !validClientNameRe.MatchString(name) {
			return fmt.Errorf("invalid client name %q (must match ^[a-z][a-z0-9-]{0,31}$)", name)
		}
		if cl.NativeIdentity != "" {
			if !validDeviceNameRe.MatchString(cl.NativeIdentity) || cl.UpstreamKey == "" || len(fc.Upstreams) != 1 {
				return fmt.Errorf("client %q native_identity requires a slug, upstream_key and one external CLIProxyAPI upstream", name)
			}
			for _, up := range fc.Upstreams {
				if up.Embedded || up.Kind != "cliproxyapi" {
					return errors.New("native_identity requires an external CLIProxyAPI upstream")
				}
			}
		}
		for device, ref := range cl.DeviceKeys {
			if !validDeviceNameRe.MatchString(device) || strings.TrimSpace(ref) == "" {
				return fmt.Errorf("client %q device_keys requires lowercase device slugs and nonempty keys", name)
			}
		}
		if cl.Credits != "inherit" && cl.Credits != "preserve" {
			return fmt.Errorf("client %q credits must be inherit or preserve", name)
		}
		if cl.MaxBodyBytes < 0 || cl.MaxConcurrent < 0 || cl.RequestsPerDay < 0 || cl.TokensPerDay < 0 || cl.MaxOutputTokens < 0 {
			return fmt.Errorf("client %q numeric limits cannot be negative", name)
		}
		for _, r := range cl.Routes {
			if !isValidRouteName(r) {
				return fmt.Errorf("client %q has unknown route %q", name, r)
			}
		}
	}
	if fc.Listeners.Local.DefaultClient != "" {
		if _, ok := fc.Clients[fc.Listeners.Local.DefaultClient]; !ok {
			return fmt.Errorf("listeners.local.default_client %q is not defined in clients", fc.Listeners.Local.DefaultClient)
		}
	}
	return nil
}

// Controls lists the primary control listener first and then each protected ingress.
func (l *ListenersConfig) Controls() []*ControlListenerConfig {
	out := []*ControlListenerConfig{&l.Control}
	for i := range l.AdditionalControls {
		out = append(out, &l.AdditionalControls[i])
	}
	return out
}

func (ctrl *ControlListenerConfig) validate() error {
	if ctrl.TLS != nil {
		t := ctrl.TLS
		hasPair := t.CertFile != "" && t.KeyFile != ""
		hasJSON := t.TLSJSONFile != ""
		if hasPair == hasJSON || (hasJSON && (t.CertFile != "" || t.KeyFile != "")) {
			return errors.New("listeners.control.tls requires either cert_file+key_file or tls_json_file")
		}
	}
	if ctrl.CloudflareAccess != nil {
		ca := ctrl.CloudflareAccess
		if origin, ok := ParseHTTPOrigin(ca.TeamOrigin); !ok || origin.Scheme != "https" {
			return errors.New("listeners.control.cloudflare_access.team_origin must be an https:// origin")
		}
		if strings.TrimSpace(ca.Audience) == "" {
			return errors.New("listeners.control.cloudflare_access.audience is required")
		}
	}
	return nil
}

func isValidRouteName(r string) bool {
	switch r {
	case "models", "responses", "chat", "messages", "messages_count", "gemini":
		return true
	default:
		return false
	}
}

func localOnly(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func (c ControlListenerConfig) IsLoopback() bool { return localOnly(c.Addr) }
func (c LocalListenerConfig) IsLoopback() bool   { return localOnly(c.Addr) }
