package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed all:dist
var embeddedDist embed.FS

const maxOverrideBytes = 256 << 10 // 256 KiB

// dashboardCSP allows exactly the inline script the page was built with, the appearance
// bootstrap in web/index.html. React and the user-editable theme still need styles on
// individual elements.
func dashboardCSP(page []byte) string {
	allowed := "'self'"
	if _, rest, ok := bytes.Cut(page, []byte("<script>")); ok {
		if script, _, closed := bytes.Cut(rest, []byte("</script>")); closed {
			// Browsers hash the script after normalizing its line endings.
			digest := sha256.Sum256(bytes.ReplaceAll(script, []byte("\r\n"), []byte("\n")))
			allowed += " 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
		}
	}
	return "default-src 'none'; script-src " + allowed + "; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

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
	View          string   `json:"view"`          // dials | bars | cells | timeline | table
	Masthead      string   `json:"masthead"`      // match (follows the theme) | dark
	ShowRemaining bool     `json:"showRemaining"` // allowance left (true) or used (false)
	Tabs          []string `json:"tabs"`          // tab IDs in display order
	HiddenTabs    []string `json:"hiddenTabs"`    // tab IDs left off the page
	DefaultTab    string   `json:"defaultTab"`    // tab shown on load
}

// DefaultLayout returns the dashboard's default configuration.
func DefaultLayout() LayoutConfig {
	return LayoutConfig{
		Version:       4,
		Title:         "Conduit",
		Appearance:    "system",
		Accent:        "plum",
		Density:       "comfortable",
		View:          "dials",
		Masthead:      "match",
		ShowRemaining: true,
		Tabs:          []string{"accounts", "resets", "models", "traffic", "activity"},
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
	// LayoutError says why layout.json was left out. Its owner may be editing it by hand, so
	// nothing is saved over it until it can be read again.
	LayoutError string `json:"layoutError,omitempty"`
}

type overrideStatKey struct {
	exists  bool
	size    int64
	modNano int64
}

type cachedAsset struct {
	contentType  string
	cacheControl string
	csp          string // pages only
	raw          []byte
	rawLen       string
	gz           []byte
	gzLen        string
}

// Manager serves embedded dashboard assets alongside live ~/.config/conduit/ui/ overrides.
type Manager struct {
	overridesDir string
	saveMu       sync.Mutex // held from reading the saved layout to writing the changed one
	layoutPath   string
	themePath    string
	customPath   string
	staticFS     fs.FS

	overrideMu    sync.RWMutex
	overrideValid bool
	layoutKey     overrideStatKey
	themeKey      overrideStatKey
	customKey     overrideStatKey
	cachedBundle  OverrideBundle

	assetMu sync.RWMutex
	assets  map[string]*cachedAsset
}

func NewManager(overridesDir string) *Manager {
	sub, err := fs.Sub(embeddedDist, "dist")
	if err != nil {
		sub = embeddedDist
	}
	dir := strings.TrimSpace(overridesDir)
	m := &Manager{
		overridesDir: dir,
		staticFS:     sub,
		assets:       make(map[string]*cachedAsset, 16),
	}
	if dir != "" {
		m.layoutPath = filepath.Join(dir, "layout.json")
		m.themePath = filepath.Join(dir, "theme.css")
		m.customPath = filepath.Join(dir, "custom.css")
	}
	return m
}

func statOverrideFile(target string) overrideStatKey {
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxOverrideBytes {
		return overrideStatKey{}
	}
	return overrideStatKey{
		exists:  true,
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
	}
}

func cloneOverrideBundle(in OverrideBundle) OverrideBundle {
	out := in
	if in.Layout.Tabs != nil {
		out.Layout.Tabs = append([]string(nil), in.Layout.Tabs...)
	}
	if in.Layout.HiddenTabs != nil {
		out.Layout.HiddenTabs = append([]string(nil), in.Layout.HiddenTabs...)
	}
	return out
}

// LoadOverrides reads layout.json, theme.css, and custom.css from overridesDir (falling back to defaults).
// Results are cached and validated against Lstat (existence, size, modTime) so hand edits take effect
// immediately without re-reading or re-parsing unchanged files on every dashboard poll.
func (m *Manager) LoadOverrides() OverrideBundle {
	if m.overridesDir == "" {
		return OverrideBundle{
			OverridesDir: "",
			Layout:       DefaultLayout(),
		}
	}
	lk := statOverrideFile(m.layoutPath)
	tk := statOverrideFile(m.themePath)
	ck := statOverrideFile(m.customPath)

	m.overrideMu.RLock()
	if m.overrideValid && m.layoutKey == lk && m.themeKey == tk && m.customKey == ck {
		out := cloneOverrideBundle(m.cachedBundle)
		m.overrideMu.RUnlock()
		return out
	}
	m.overrideMu.RUnlock()

	bundle := OverrideBundle{
		OverridesDir: m.overridesDir,
		Layout:       DefaultLayout(),
	}
	if lk.exists {
		if raw, err := readBounded(m.layoutPath); err == nil {
			// Decode onto the defaults, so a hand-written file may leave any field out.
			parsed := DefaultLayout()
			if err := json.Unmarshal(raw, &parsed); err == nil {
				bundle.Layout = normalizeLayout(parsed)
			} else {
				bundle.LayoutError = err.Error()
			}
		}
	}
	if tk.exists {
		if raw, err := readBounded(m.themePath); err == nil {
			bundle.ThemeCSS = string(raw)
			bundle.HasThemeCSS = strings.TrimSpace(bundle.ThemeCSS) != ""
		}
	}
	if ck.exists {
		if raw, err := readBounded(m.customPath); err == nil {
			bundle.CustomCSS = string(raw)
			bundle.HasCustomCSS = strings.TrimSpace(bundle.CustomCSS) != ""
		}
	}

	m.overrideMu.Lock()
	m.cachedBundle = cloneOverrideBundle(bundle)
	m.layoutKey = lk
	m.themeKey = tk
	m.customKey = ck
	m.overrideValid = true
	m.overrideMu.Unlock()
	return bundle
}

// SaveOverrides changes the saved layout, and writes theme.css and custom.css where they are
// given, each atomically. One save runs at a time, so two that change different fields both stand.
func (m *Manager) SaveOverrides(change func(*LayoutConfig) error, themeCSS, customCSS *string) (OverrideBundle, error) {
	if m.overridesDir == "" {
		return m.LoadOverrides(), errors.New("UI overrides directory is not configured (running in ephemeral mode)")
	}
	if themeCSS != nil && len(*themeCSS) > maxOverrideBytes {
		return m.LoadOverrides(), errors.New("theme.css exceeds 256 KiB limit")
	}
	if customCSS != nil && len(*customCSS) > maxOverrideBytes {
		return m.LoadOverrides(), errors.New("custom.css exceeds 256 KiB limit")
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	var layout *LayoutConfig
	if change != nil {
		saved := m.LoadOverrides()
		if saved.LayoutError != "" {
			return saved, errors.New("layout.json has a mistake in it, so nothing was saved over it. Correct or delete the file first")
		}
		if err := change(&saved.Layout); err != nil {
			return m.LoadOverrides(), err
		}
		layout = &saved.Layout
	}
	if err := os.MkdirAll(m.overridesDir, 0o700); err != nil {
		return m.LoadOverrides(), err
	}
	invalidate := func() {
		m.overrideMu.Lock()
		m.overrideValid = false
		m.overrideMu.Unlock()
	}
	if layout != nil {
		norm := normalizeLayout(*layout)
		data, err := json.MarshalIndent(norm, "", "  ")
		if err != nil {
			return m.LoadOverrides(), err
		}
		if err := writeAtomic(m.layoutPath, data); err != nil {
			return m.LoadOverrides(), err
		}
		invalidate()
	}
	if themeCSS != nil {
		if err := writeAtomic(m.themePath, []byte(*themeCSS)); err != nil {
			return m.LoadOverrides(), err
		}
		invalidate()
	}
	if customCSS != nil {
		if err := writeAtomic(m.customPath, []byte(*customCSS)); err != nil {
			return m.LoadOverrides(), err
		}
		invalidate()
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
	clean := cleanStaticPath(r.URL.Path)
	if strings.Contains(clean, "..") {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if asset, ok := m.getAsset(clean); ok {
		writeCachedAsset(w, r, asset)
		return
	}
	// SPA client-side route fallback -> index.html (never for missing /assets/* files)
	if strings.HasPrefix(clean, "assets/") {
		http.NotFound(w, r)
		return
	}
	indexAsset, ok := m.getAsset("index.html")
	if !ok {
		http.NotFound(w, r)
		return
	}
	writeCachedAsset(w, r, indexAsset)
}

func cleanStaticPath(rawPath string) string {
	if rawPath == "" || rawPath == "/" {
		return "index.html"
	}
	// Fast path for already-clean paths without "." segments or duplicate slashes.
	if rawPath[0] == '/' && !strings.Contains(rawPath, "//") && !strings.Contains(rawPath, "/.") {
		clean := rawPath[1:]
		if clean == "" {
			return "index.html"
		}
		return clean
	}
	clean := strings.TrimPrefix(path.Clean("/"+rawPath), "/")
	if clean == "" || clean == "." {
		return "index.html"
	}
	return clean
}

func (m *Manager) getAsset(name string) (*cachedAsset, bool) {
	m.assetMu.RLock()
	asset, ok := m.assets[name]
	m.assetMu.RUnlock()
	if ok {
		return asset, true
	}

	data, err := fs.ReadFile(m.staticFS, name)
	if err != nil {
		return nil, false
	}

	var contentType, cacheControl string
	compressible := false
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		contentType = "text/html; charset=utf-8"
		cacheControl = "no-store"
		compressible = true
	case ".js", ".mjs":
		contentType = "application/javascript; charset=utf-8"
		cacheControl = "public, max-age=31536000, immutable"
		compressible = true
	case ".css":
		contentType = "text/css; charset=utf-8"
		cacheControl = "public, max-age=31536000, immutable"
		compressible = true
	case ".svg":
		contentType = "image/svg+xml"
		compressible = true
	case ".json":
		contentType = "application/json; charset=utf-8"
		compressible = true
	case ".woff2":
		contentType = "font/woff2"
		cacheControl = "public, max-age=31536000, immutable"
	default:
		contentType = http.DetectContentType(data)
	}

	asset = &cachedAsset{
		contentType:  contentType,
		cacheControl: cacheControl,
		raw:          data,
		rawLen:       strconv.Itoa(len(data)),
	}
	if strings.HasPrefix(contentType, "text/html") {
		asset.csp = dashboardCSP(data)
	}
	if compressible && len(data) >= 256 {
		var buf bytes.Buffer
		if zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression); err == nil {
			if _, werr := zw.Write(data); werr == nil && zw.Close() == nil && buf.Len() < len(data) {
				asset.gz = buf.Bytes()
				asset.gzLen = strconv.Itoa(len(asset.gz))
			}
		}
	}

	m.assetMu.Lock()
	if existing, exists := m.assets[name]; exists {
		m.assetMu.Unlock()
		return existing, true
	}
	m.assets[name] = asset
	m.assetMu.Unlock()
	return asset, true
}

func writeCachedAsset(w http.ResponseWriter, r *http.Request, asset *cachedAsset) {
	hdr := w.Header()
	hdr.Set("Content-Type", asset.contentType)
	if asset.csp != "" {
		hdr.Set("Content-Security-Policy", asset.csp)
	}
	if asset.cacheControl != "" {
		hdr.Set("Cache-Control", asset.cacheControl)
	}
	body := asset.raw
	bodyLen := asset.rawLen
	if len(asset.gz) > 0 {
		hdr.Add("Vary", "Accept-Encoding")
		if acceptsGzipEncoding(r.Header.Get("Accept-Encoding")) {
			hdr.Set("Content-Encoding", "gzip")
			body = asset.gz
			bodyLen = asset.gzLen
		}
	}
	hdr.Set("Content-Length", bodyLen)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body)
}

// acceptsGzipEncoding checks an Accept-Encoding header for a non-zero-q gzip token without allocating.
func acceptsGzipEncoding(ae string) bool {
	if ae == "" {
		return false
	}
	if ae == "gzip" {
		return true
	}
	for len(ae) > 0 {
		var item string
		if comma := strings.IndexByte(ae, ','); comma >= 0 {
			item = ae[:comma]
			ae = ae[comma+1:]
		} else {
			item = ae
			ae = ""
		}
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name := item
		params := ""
		if semi := strings.IndexByte(item, ';'); semi >= 0 {
			name = strings.TrimSpace(item[:semi])
			params = item[semi+1:]
		}
		if !strings.EqualFold(name, "gzip") {
			continue
		}
		if params == "" {
			return true
		}
		// Reject explicit q=0 / q=0.0 / q=0.000.
		rejected := false
		for len(params) > 0 {
			var p string
			if semi := strings.IndexByte(params, ';'); semi >= 0 {
				p = params[:semi]
				params = params[semi+1:]
			} else {
				p = params
				params = ""
			}
			p = strings.TrimSpace(p)
			if len(p) >= 2 && (p[0] == 'q' || p[0] == 'Q') && p[1] == '=' {
				val := strings.TrimSpace(p[2:])
				if isZeroQValue(val) {
					rejected = true
				}
			}
		}
		return !rejected
	}
	return false
}

func isZeroQValue(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			continue
		}
		if c == '0' {
			hasDigit = true
			continue
		}
		return false
	}
	return hasDigit
}

func normalizeLayout(in LayoutConfig) LayoutConfig {
	def := DefaultLayout()
	// Before version 3 the top band was dark unless changed, and nearly every saved layout
	// carries that default rather than a choice. Such a layout takes the new default once:
	// the band follows the theme. A layout saved since keeps whatever its owner picked.
	if in.Version < 3 {
		in.Masthead = def.Masthead
	}
	// Until version 4 every save wrote the whole layout, so the order below is the old
	// default rather than a choice. Any other order is kept.
	if in.Version < 4 && slices.Equal(cleanTabIDs(in.Tabs), []string{"accounts", "models", "resets", "traffic", "activity"}) {
		in.Tabs = def.Tabs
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
