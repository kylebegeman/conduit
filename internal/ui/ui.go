package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

//go:embed all:dist
var embeddedDist embed.FS

const maxOverrideBytes = 256 << 10 // 256 KiB

const (
	maxLayoutTabs    = 32
	maxLayoutTabName = 64
	maxLayoutTitle   = 80
)

// LayoutConfig is the dashboard's saved appearance and tab arrangement. It lives in
// ~/.config/conduit/ui/layout.json, where it can be edited by hand, by an agent or from
// the dashboard's Settings window, and takes effect on reload without rebuilding Conduit.
//
// Tab IDs are owned by the dashboard (web/src/tabs/index.ts). The server stores them
// as given: an ID it has never heard of is kept, so a newer dashboard's tabs survive.
type LayoutConfig struct {
	Version       int      `json:"version"`
	Title         string   `json:"title"`
	Appearance    string   `json:"appearance"`    // system | light | dark
	Accent        string   `json:"accent"`        // plum | cobalt | any color as #rrggbb
	Density       string   `json:"density"`       // comfortable | compact
	View          string   `json:"view"`          // dials | bars | cells | timeline
	Masthead      string   `json:"masthead"`      // match (follows the theme) | dark
	ShowRemaining bool     `json:"showRemaining"` // allowance left (true) or used (false)
	Tabs          []string `json:"tabs"`          // tab IDs in display order
	HiddenTabs    []string `json:"hiddenTabs"`    // tab IDs left off the page
	DefaultTab    string   `json:"defaultTab"`    // tab shown on load
}

// DefaultLayout returns the dashboard's default configuration.
func DefaultLayout() LayoutConfig {
	return LayoutConfig{
		Version:       3,
		Title:         "Conduit",
		Appearance:    "system",
		Accent:        "plum",
		Density:       "comfortable",
		View:          "dials",
		Masthead:      "match",
		ShowRemaining: true,
		Tabs:          []string{"accounts", "models", "resets", "traffic", "activity"},
		HiddenTabs:    []string{},
		DefaultTab:    "accounts",
	}
}

// OverrideBundle describes runtime customization files on disk.
type OverrideBundle struct {
	OverridesDir string       `json:"overridesDir"`
	Layout       LayoutConfig `json:"layout"`
	ThemeCSS     string       `json:"themeCss"`
	CustomCSS    string       `json:"customCss"`
	HasThemeCSS  bool         `json:"hasThemeCss"`
	HasCustomCSS bool         `json:"hasCustomCss"`
}

// Manager serves embedded dashboard assets alongside live ~/.config/conduit/ui/ overrides.
type Manager struct {
	overridesDir string
	staticFS     fs.FS
}

func NewManager(overridesDir string) *Manager {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		sub = embeddedDist
	}
	return &Manager{
		overridesDir: strings.TrimSpace(overridesDir),
		staticFS:     sub,
	}
}

// LoadOverrides reads layout.json, theme.css, and custom.css from overridesDir (falling back to defaults).
func (m *Manager) LoadOverrides() OverrideBundle {
	bundle := OverrideBundle{
		OverridesDir: m.overridesDir,
		Layout:       DefaultLayout(),
	}
	if m.overridesDir == "" {
		return bundle
	}
	if raw, err := readBounded(filepath.Join(m.overridesDir, "layout.json")); err == nil {
		// Decode onto the defaults, so a hand-written file may leave any field out.
		parsed := DefaultLayout()
		if err := json.Unmarshal(raw, &parsed); err == nil {
			bundle.Layout = normalizeLayout(parsed)
		}
	}
	if raw, err := readBounded(filepath.Join(m.overridesDir, "theme.css")); err == nil {
		bundle.ThemeCSS = string(raw)
		bundle.HasThemeCSS = strings.TrimSpace(bundle.ThemeCSS) != ""
	}
	if raw, err := readBounded(filepath.Join(m.overridesDir, "custom.css")); err == nil {
		bundle.CustomCSS = string(raw)
		bundle.HasCustomCSS = strings.TrimSpace(bundle.CustomCSS) != ""
	}
	return bundle
}

// SaveOverrides writes layout.json, theme.css, and/or custom.css atomically to overridesDir.
func (m *Manager) SaveOverrides(layout *LayoutConfig, themeCSS, customCSS *string) (OverrideBundle, error) {
	if m.overridesDir == "" {
		return m.LoadOverrides(), errors.New("UI overrides directory is not configured (running in ephemeral mode)")
	}
	if err := os.MkdirAll(m.overridesDir, 0o700); err != nil {
		return m.LoadOverrides(), err
	}
	if layout != nil {
		norm := normalizeLayout(*layout)
		data, err := json.MarshalIndent(norm, "", "  ")
		if err != nil {
			return m.LoadOverrides(), err
		}
		if err := writeAtomic(filepath.Join(m.overridesDir, "layout.json"), data); err != nil {
			return m.LoadOverrides(), err
		}
	}
	if themeCSS != nil {
		if len(*themeCSS) > maxOverrideBytes {
			return m.LoadOverrides(), errors.New("theme.css exceeds 256 KiB limit")
		}
		if err := writeAtomic(filepath.Join(m.overridesDir, "theme.css"), []byte(*themeCSS)); err != nil {
			return m.LoadOverrides(), err
		}
	}
	if customCSS != nil {
		if len(*customCSS) > maxOverrideBytes {
			return m.LoadOverrides(), errors.New("custom.css exceeds 256 KiB limit")
		}
		if err := writeAtomic(filepath.Join(m.overridesDir, "custom.css"), []byte(*customCSS)); err != nil {
			return m.LoadOverrides(), err
		}
	}
	return m.LoadOverrides(), nil
}

// ServeThemeCSS serves ~/.config/conduit/ui/theme.css directly with no-store caching.
func (m *Manager) ServeThemeCSS(w http.ResponseWriter, _ *http.Request) {
	b := m.LoadOverrides()
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(b.ThemeCSS))
}

// ServeCustomCSS serves ~/.config/conduit/ui/custom.css directly with no-store caching.
func (m *Manager) ServeCustomCSS(w http.ResponseWriter, _ *http.Request) {
	b := m.LoadOverrides()
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(b.CustomCSS))
}

// ServeStatic handles embedded SPA static files with safe path cleaning and index.html fallback.
func (m *Manager) ServeStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	if strings.Contains(clean, "..") {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if data, err := fs.ReadFile(m.staticFS, clean); err == nil {
		writeAsset(w, r.Method, clean, data)
		return
	}
	// SPA client-side route fallback -> index.html (never for missing /assets/* files)
	if strings.HasPrefix(clean, "assets/") {
		http.NotFound(w, r)
		return
	}
	indexData, err := fs.ReadFile(m.staticFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeAsset(w, r.Method, "index.html", indexData)
}

func writeAsset(w http.ResponseWriter, method, name string, data []byte) {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
	case ".js", ".mjs":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case ".json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	case ".woff2":
		w.Header().Set("Content-Type", "font/woff2")
	default:
		w.Header().Set("Content-Type", http.DetectContentType(data))
	}
	w.WriteHeader(http.StatusOK)
	if method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func normalizeLayout(in LayoutConfig) LayoutConfig {
	def := DefaultLayout()
	// Before version 3 the top band was dark unless changed, and nearly every saved layout
	// carries that default rather than a choice. Such a layout takes the new default once:
	// the band follows the theme. A layout saved since keeps whatever its owner picked.
	if in.Version < 3 {
		in.Masthead = def.Masthead
	}
	in.Version = def.Version
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		in.Title = def.Title
	}
	if runes := []rune(in.Title); len(runes) > maxLayoutTitle {
		in.Title = string(runes[:maxLayoutTitle])
	}
	if in.Appearance != "system" && in.Appearance != "light" && in.Appearance != "dark" {
		in.Appearance = def.Appearance
	}
	in.Accent = strings.ToLower(strings.TrimSpace(in.Accent))
	if in.Accent != "plum" && in.Accent != "cobalt" && !isHexColor(in.Accent) {
		in.Accent = def.Accent
	}
	if in.Density != "compact" && in.Density != "comfortable" {
		in.Density = def.Density
	}
	// View names are owned by the dashboard (web/src/prefs.ts), like tab IDs: keep any
	// short name, so a newer dashboard's views survive an older server.
	in.View = strings.TrimSpace(in.View)
	if in.View == "" || len(in.View) > maxLayoutTabName {
		in.View = def.View
	}
	if in.Masthead != "dark" && in.Masthead != "match" {
		in.Masthead = def.Masthead
	}
	in.Tabs = cleanTabIDs(in.Tabs)
	if len(in.Tabs) == 0 {
		in.Tabs = def.Tabs
	}
	in.HiddenTabs = cleanTabIDs(in.HiddenTabs)
	in.DefaultTab = strings.TrimSpace(in.DefaultTab)
	if in.DefaultTab == "" || len(in.DefaultTab) > maxLayoutTabName {
		in.DefaultTab = def.DefaultTab
	}
	return in
}

// isHexColor reports whether s is a color written as #rrggbb. The value is placed into the
// page as a CSS custom property, so nothing looser than six hex digits is accepted.
func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// cleanTabIDs trims, de-duplicates and bounds a list of tab IDs. It never returns nil,
// so the JSON the dashboard reads always holds an array.
func cleanTabIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > maxLayoutTabName || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) == maxLayoutTabs {
			break
		}
	}
	return out
}

func readBounded(target string) ([]byte, error) {
	info, err := os.Lstat(target)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxOverrideBytes {
		return nil, errors.New("override file must be a regular file <= 256 KiB")
	}
	return os.ReadFile(target)
}

func writeAtomic(target string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(target), ".conduit-ui-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, target)
}
