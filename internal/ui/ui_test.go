package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLoadOverridesKeepsDefaultsForOmittedFields(t *testing.T) {
	dir := t.TempDir()
	// A hand-written file that sets two fields and leaves the rest out.
	if err := os.WriteFile(filepath.Join(dir, "layout.json"), []byte(`{"title":"My Pool","appearance":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := NewManager(dir).LoadOverrides().Layout
	want := DefaultLayout()
	want.Title = "My Pool"
	want.Appearance = "dark"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("layout = %+v, want %+v", got, want)
	}
	if !got.ShowRemaining {
		t.Fatal("showRemaining must stay true when the file omits it")
	}
}

func TestLoadOverridesIgnoresFieldsFromOlderLayouts(t *testing.T) {
	dir := t.TempDir()
	old := `{"version":1,"title":"Conduit","subtitle":"x","navOrder":["overview","limits"],"overviewGrid":[{"id":"pool-summary","span":12,"enabled":true}]}`
	if err := os.WriteFile(filepath.Join(dir, "layout.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	got := NewManager(dir).LoadOverrides().Layout
	if !reflect.DeepEqual(got, DefaultLayout()) {
		t.Fatalf("an older layout should fall back to defaults, got %+v", got)
	}
}

func TestNormalizeLayoutRepairsBadValues(t *testing.T) {
	long := make([]byte, maxLayoutTabName+1)
	for i := range long {
		long[i] = 'a'
	}
	got := normalizeLayout(LayoutConfig{
		Title:      "   ",
		Appearance: "neon",
		Accent:     "teal; background:url(x)",
		Density:    "huge",
		View:       "  ",
		Masthead:   "neon",
		Tabs:       []string{" traffic ", "traffic", "", "future-tab", string(long)},
		HiddenTabs: nil,
		DefaultTab: "",
	})
	def := DefaultLayout()
	if got.Title != def.Title || got.Appearance != def.Appearance || got.Accent != def.Accent || got.Density != def.Density ||
		got.View != def.View || got.Masthead != def.Masthead {
		t.Fatalf("bad values were not repaired: %+v", got)
	}
	// Unknown tab IDs are kept: the dashboard, not the server, decides which tabs exist.
	if want := []string{"traffic", "future-tab"}; !reflect.DeepEqual(got.Tabs, want) {
		t.Fatalf("tabs = %v, want %v", got.Tabs, want)
	}
	if got.HiddenTabs == nil {
		t.Fatal("hiddenTabs must encode as an array, never null")
	}
	if got.DefaultTab != def.DefaultTab {
		t.Fatalf("defaultTab = %q, want %q", got.DefaultTab, def.DefaultTab)
	}
}

func TestSaveOverridesRoundTrips(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ui")
	manager := NewManager(dir)
	layout := DefaultLayout()
	layout.Accent = "#0f766e"
	layout.View = "timeline"
	layout.Masthead = "match"
	layout.Tabs = []string{"traffic", "accounts"}
	layout.HiddenTabs = []string{"activity"}
	theme := ":root { --iris-accent: #0a6b5c; }"
	bundle, err := manager.SaveOverrides(replaceWith(layout), &theme, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bundle.Layout, layout) || bundle.ThemeCSS != theme || !bundle.HasThemeCSS {
		t.Fatalf("saved bundle = %+v", bundle)
	}
	if again := manager.LoadOverrides(); !reflect.DeepEqual(again.Layout, layout) {
		t.Fatalf("reloaded layout = %+v, want %+v", again.Layout, layout)
	}
}

func TestNormalizeLayoutAccent(t *testing.T) {
	for in, want := range map[string]string{
		"plum":      "plum",
		"cobalt":    "cobalt",
		" #0F766E ": "#0f766e",
		"#fff":      "plum",
		"0f766e":    "plum",
		"#0f766g":   "plum",
		"":          "plum",
	} {
		if got := normalizeLayout(LayoutConfig{Accent: in}).Accent; got != want {
			t.Errorf("accent %q normalized to %q, want %q", in, got, want)
		}
	}
}

func TestTopBandFollowsTheThemeUnlessChosenSinceVersion3(t *testing.T) {
	if got := DefaultLayout().Masthead; got != "match" {
		t.Fatalf("the top band should follow the theme by default, got %q", got)
	}
	for name, tc := range map[string]struct {
		file string
		want string
	}{
		"a layout saved while dark was the default follows the theme": {`{"version":2,"masthead":"dark","view":"bars"}`, "match"},
		"a layout that chose dark since keeps it":                     {`{"version":3,"masthead":"dark"}`, "dark"},
		"a hand-written layout with no version keeps its choice":      {`{"masthead":"dark"}`, "dark"},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "layout.json"), []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		got := NewManager(dir).LoadOverrides().Layout
		if got.Masthead != tc.want || got.Version != 4 {
			t.Errorf("%s: masthead %q version %d, want %q version 4", name, got.Masthead, got.Version, tc.want)
		}
	}
	// The other choices in an older layout are kept.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "layout.json"), []byte(`{"version":2,"masthead":"dark","view":"bars"}`), 0o600)
	if got := NewManager(dir).LoadOverrides().Layout.View; got != "bars" {
		t.Errorf("an older layout lost its view: %q", got)
	}
}

func TestTabOrderFromBeforeVersion4IsKeptOnlyIfChosen(t *testing.T) {
	old := []string{"accounts", "models", "resets", "traffic", "activity"}
	own := []string{"traffic", "accounts", "models", "resets", "activity"}
	for name, tc := range map[string]struct {
		in   LayoutConfig
		want []string
	}{
		"the old default moves on":    {LayoutConfig{Version: 3, Tabs: old}, DefaultLayout().Tabs},
		"another order stays":         {LayoutConfig{Version: 3, Tabs: own}, own},
		"the same order chosen since": {LayoutConfig{Version: 4, Tabs: old}, old},
	} {
		if got := normalizeLayout(tc.in).Tabs; !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func replaceWith(next LayoutConfig) func(*LayoutConfig) error {
	return func(saved *LayoutConfig) error { *saved = next; return nil }
}

// Someone is halfway through editing the file. A choice made on the page must not cost them
// what they wrote.
func TestUnreadableLayoutIsReportedAndKept(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "layout.json")
	const typo = `{"title":"Mine",}`
	if err := os.WriteFile(file, []byte(typo), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(dir)
	if got := m.LoadOverrides(); got.LayoutError == "" || got.Layout.Title != "Conduit" {
		t.Fatalf("a broken layout passed silently: %+v", got)
	}
	css := "body {}"
	if _, err := m.SaveOverrides(replaceWith(DefaultLayout()), &css, nil); err == nil || !strings.Contains(err.Error(), "layout.json") {
		t.Fatalf("saved over a file nobody could read: %v", err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != typo {
		t.Fatalf("the file now holds %s", raw)
	}
	if got, err := m.SaveOverrides(nil, &css, nil); err != nil || got.ThemeCSS != css {
		t.Fatalf("a stylesheet does not depend on the layout: %v", err)
	}
	if err := os.WriteFile(file, []byte(`{"title":"Mine"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := m.LoadOverrides(); got.LayoutError != "" || got.Layout.Title != "Mine" {
		t.Fatalf("a repaired layout is still reported: %+v", got)
	}
}

func TestNormalizeLayoutTitleRuneSafeTruncation(t *testing.T) {
	// 85 multi-byte runes would split a UTF-8 sequence if truncated by byte length.
	title := strings.Repeat("é", maxLayoutTitle+5)
	got := normalizeLayout(LayoutConfig{Title: title}).Title
	if !utf8.ValidString(got) {
		t.Fatalf("truncated title is invalid UTF-8: %q", got)
	}
	if len([]rune(got)) != maxLayoutTitle {
		t.Fatalf("truncated rune length = %d, want %d", len([]rune(got)), maxLayoutTitle)
	}
}

func TestLoadOverridesStatCacheInvalidatesOnHandEditAndDelete(t *testing.T) {
	dir := t.TempDir()
	mgr := NewManager(dir)

	// 1. Missing files -> default, cached.
	b1 := mgr.LoadOverrides()
	if b1.Layout.Title != "Conduit" || b1.HasThemeCSS {
		t.Fatalf("unexpected initial bundle: %+v", b1)
	}
	// Mutating returned slice must not poison cache.
	b1.Layout.Tabs[0] = "corrupted"
	if got := mgr.LoadOverrides().Layout.Tabs[0]; got == "corrupted" {
		t.Fatal("mutating returned Tabs slice poisoned cache")
	}

	// 2. Hand-create layout.json & theme.css -> cache invalidates immediately.
	layoutFile := filepath.Join(dir, "layout.json")
	themeFile := filepath.Join(dir, "theme.css")
	if err := os.WriteFile(layoutFile, []byte(`{"title":"Hand Edited"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(themeFile, []byte(":root{--a:1;}"), 0o600); err != nil {
		t.Fatal(err)
	}
	b2 := mgr.LoadOverrides()
	if b2.Layout.Title != "Hand Edited" || b2.ThemeCSS != ":root{--a:1;}" || !b2.HasThemeCSS {
		t.Fatalf("hand edit not picked up: %+v", b2)
	}

	// 3. Same-length hand edit with updated mtime -> cache invalidates.
	if err := os.WriteFile(layoutFile, []byte(`{"title":"Hand Edit 2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(layoutFile, future, future); err != nil {
		t.Fatal(err)
	}
	if got := mgr.LoadOverrides().Layout.Title; got != "Hand Edit 2" {
		t.Fatalf("mtime update not picked up, got %q", got)
	}

	// 4. Delete theme.css -> falls back cleanly.
	if err := os.Remove(themeFile); err != nil {
		t.Fatal(err)
	}
	b4 := mgr.LoadOverrides()
	if b4.HasThemeCSS || b4.ThemeCSS != "" {
		t.Fatalf("deleted theme.css still cached: %+v", b4)
	}
}

func TestServeStaticGzipAndHeadParity(t *testing.T) {
	mgr := NewManager("")

	// Uncompressed index.html
	rawReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/", nil)
	rawRec := httptest.NewRecorder()
	mgr.ServeStatic(rawRec, rawReq)
	if rawRec.Code != http.StatusOK || rawRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("raw status=%d ce=%q", rawRec.Code, rawRec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rawRec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", rawRec.Header().Get("Vary"))
	}

	// Gzipped index.html
	gzReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/", nil)
	gzReq.Header.Set("Accept-Encoding", "br, gzip;q=0.8")
	gzRec := httptest.NewRecorder()
	mgr.ServeStatic(gzRec, gzReq)
	if gzRec.Code != http.StatusOK || gzRec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("gz status=%d ce=%q", gzRec.Code, gzRec.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	if !bytes.Equal(decoded, rawRec.Body.Bytes()) {
		t.Fatal("decompressed gzip response differs from raw response")
	}

	// gzip;q=0 must NOT send gzip
	q0Req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/", nil)
	q0Req.Header.Set("Accept-Encoding", "gzip;q=0")
	q0Rec := httptest.NewRecorder()
	mgr.ServeStatic(q0Rec, q0Req)
	if q0Rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("gzip;q=0 should not be compressed, got %q", q0Rec.Header().Get("Content-Encoding"))
	}

	// HEAD must send headers and empty body
	headReq := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:8318/", nil)
	headReq.Header.Set("Accept-Encoding", "gzip")
	headRec := httptest.NewRecorder()
	mgr.ServeStatic(headRec, headReq)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 || headRec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("HEAD status=%d len=%d ce=%q", headRec.Code, headRec.Body.Len(), headRec.Header().Get("Content-Encoding"))
	}
}

// Two devices, or an agent that sends its changes side by side.
func TestLayoutSavesAtTheSameMomentAllStand(t *testing.T) {
	m := NewManager(t.TempDir())
	for round := range 20 {
		title, accent := fmt.Sprint("Round ", round), []string{"cobalt", "plum"}[round%2]
		var both sync.WaitGroup
		for _, change := range []func(*LayoutConfig) error{
			func(saved *LayoutConfig) error { saved.Title = title; return nil },
			func(saved *LayoutConfig) error { saved.Accent = accent; return nil },
		} {
			both.Go(func() {
				if _, err := m.SaveOverrides(change, nil, nil); err != nil {
					t.Error(err)
				}
			})
		}
		both.Wait()
		if got := m.LoadOverrides().Layout; got.Title != title || got.Accent != accent {
			t.Fatalf("round %d kept title %q and accent %q", round, got.Title, got.Accent)
		}
	}
}

func TestOverrideSizeValidationPrecedesAllWrites(t *testing.T) {
	m := NewManager(t.TempDir())
	original := DefaultLayout()
	original.Title = "Original"
	css := "body {}"
	if _, err := m.SaveOverrides(replaceWith(original), &css, &css); err != nil {
		t.Fatal(err)
	}
	next := DefaultLayout()
	updated := "html {}"
	oversize := strings.Repeat(" ", maxOverrideBytes+1)
	if _, err := m.SaveOverrides(replaceWith(next), &updated, &oversize); err == nil {
		t.Fatal("accepted oversize CSS")
	}
	got := NewManager(m.overridesDir).LoadOverrides()
	if got.Layout.Title != original.Title || got.ThemeCSS != css || got.CustomCSS != css {
		t.Fatal("validation failure applied part of the change")
	}
}

func TestDashboardContentSecurityPolicy(t *testing.T) {
	m := NewManager("")
	for _, route := range []string{"/", "/index.html", "/traffic"} {
		rec := httptest.NewRecorder()
		m.ServeStatic(rec, httptest.NewRequest("GET", route, nil))
		_, rest, ok := strings.Cut(rec.Body.String(), "<script>")
		script, _, closed := strings.Cut(rest, "</script>")
		if !ok || !closed {
			t.Fatal("missing appearance bootstrap")
		}
		digest := sha256.Sum256([]byte(strings.ReplaceAll(script, "\r\n", "\n")))
		want := "script-src 'self' 'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
		directives := strings.Split(rec.Header().Get("Content-Security-Policy"), "; ")
		for _, rule := range []string{want, "default-src 'none'", "connect-src 'self'", "base-uri 'none'", "form-action 'none'", "frame-ancestors 'none'"} {
			if !slices.Contains(directives, rule) {
				t.Errorf("%s: missing %s", route, rule)
			}
		}
	}
}
