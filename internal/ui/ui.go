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

// LayoutWidget configures one card/widget inside a dashboard view.
type LayoutWidget struct {
	ID      string `json:"id"`
	Span    int    `json:"span,omitempty"` // 1..12 grid columns
	Enabled bool   `json:"enabled"`
}

// LayoutConfig controls the minimalist dashboard's visible navigation, overview
// widget layout, density, and custom branding—editable via ~/.config/conduit/ui/layout.json
// or the in-app Customize drawer without rebuilding Conduit.
type LayoutConfig struct {
	Version        int            `json:"version"`
	Title          string         `json:"title"`
	Subtitle       string         `json:"subtitle,omitempty"`
	Density        string         `json:"density"`        // compact | comfortable
	Appearance     string         `json:"appearance"`     // system | light | dark
	ShowRemaining  bool           `json:"showRemaining"`  // remaining % vs used %
	NavOrder       []string       `json:"navOrder"`       // ordered view IDs
	HiddenViews    []string       `json:"hiddenViews"`    // view IDs hidden from nav
	OverviewGrid   []LayoutWidget `json:"overviewGrid"`   // ordered widgets on Overview
}

// DefaultLayout returns the clean, minimalist default dashboard configuration.
func DefaultLayout() LayoutConfig {
	return LayoutConfig{
		Version:       1,
		Title:         "Conduit",
		Subtitle:      "Subscription Pool & Gateway",
		Density:       "comfortable",
		Appearance:    "system",
		ShowRemaining: true,
		NavOrder: []string{
			"overview",
			"limits",
			"resets",
			"models",
			"traffic",
			"clients",
			"connect",
			"settings",
		},
		HiddenViews: []string{},
		OverviewGrid: []LayoutWidget{
			{ID: "pool-summary", Span: 12, Enabled: true},
			{ID: "burn-order", Span: 7, Enabled: true},
			{ID: "reset-alerts", Span: 5, Enabled: true},
			{ID: "traffic-summary", Span: 6, Enabled: true},
			{ID: "client-budgets", Span: 6, Enabled: true},
		},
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
		var parsed LayoutConfig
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
		writeAsset(w, clean, data)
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
	writeAsset(w, "index.html", indexData)
}

func writeAsset(w http.ResponseWriter, name string, data []byte) {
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
	_, _ = w.Write(data)
}

func normalizeLayout(in LayoutConfig) LayoutConfig {
	def := DefaultLayout()
	if in.Version == 0 {
		in.Version = 1
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = def.Title
	}
	if in.Density != "compact" && in.Density != "comfortable" {
		in.Density = def.Density
	}
	if in.Appearance != "system" && in.Appearance != "light" && in.Appearance != "dark" {
		in.Appearance = def.Appearance
	}
	if len(in.NavOrder) == 0 {
		in.NavOrder = def.NavOrder
	}
	if in.HiddenViews == nil {
		in.HiddenViews = []string{}
	}
	if len(in.OverviewGrid) == 0 {
		in.OverviewGrid = def.OverviewGrid
	}
	return in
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
