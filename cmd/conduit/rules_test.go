package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/kylebegeman/conduit/internal/pool"
)

// The terminal and the dashboard show one set of provider rules.
func TestProviderRulesMatchTheDashboard(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "connect", "providers.ts"))
	if err != nil {
		t.Fatal(err)
	}
	entry := regexp.MustCompile(`(?s)(\w+): \{\s*rule: "([^"]+)",\s*link: "([^"]+)", from: "([^"]+)",`)
	found := entry.FindAllStringSubmatch(string(raw), -1)
	if len(found) != len(providerRules) || len(found) != 4 {
		t.Fatalf("the dashboard has %d rules and the terminal %d", len(found), len(providerRules))
	}
	for _, m := range found {
		if got := providerRules[pool.Provider(m[1])]; got.text != m[2] || got.link != m[3] || got.from != m[4] {
			t.Errorf("%s differs:\n%q\n%q", m[1], got, m[2:])
		}
	}
	if got := providerRules[pool.ProviderClaude].text; got != "Anthropic does not permit other apps to use Claude.ai sign-ins or plan allowances, and can enforce this without notice." {
		t.Errorf("Claude's rule reads %q", got)
	}
}

// Windows reports every writable file as open to all, so only its own check may decide.
func TestInitUsesAClientKeyThatIsAlreadyThere(t *testing.T) {
	dir, store := t.TempDir(), t.TempDir()
	// An empty credentials folder keeps this away from the system secret store.
	t.Setenv("CREDENTIALS_DIRECTORY", store)
	key := filepath.Join(dir, "client.key")
	if err := os.WriteFile(key, []byte("fixture-key-of-many-characters\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if ref := initClientKeyRef(dir); ref != "file:"+key {
		t.Errorf("got %q", ref)
	}
}
