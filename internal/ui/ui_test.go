package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
	bundle, err := manager.SaveOverrides(&layout, &theme, nil)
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
		if got.Masthead != tc.want || got.Version != 3 {
			t.Errorf("%s: masthead %q version %d, want %q version 3", name, got.Masthead, got.Version, tc.want)
		}
	}
	// The other choices in an older layout are kept.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "layout.json"), []byte(`{"version":2,"masthead":"dark","view":"bars"}`), 0o600)
	if got := NewManager(dir).LoadOverrides().Layout.View; got != "bars" {
		t.Errorf("an older layout lost its view: %q", got)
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
