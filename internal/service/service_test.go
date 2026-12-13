package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTailFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "conduit.log")
	content := strings.Join([]string{"line1", "line2", "line3", "line4", "line5"}, "\n") + "\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := tailFile(p, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := "line3\nline4\nline5\n"
	if got != want {
		t.Fatalf("tailFile(3) = %q, want %q", got, want)
	}

	all, err := tailFile(p, 20)
	if err != nil {
		t.Fatal(err)
	}
	if all != content {
		t.Fatalf("tailFile(20) = %q, want %q", all, content)
	}
}

func TestXMLEscape(t *testing.T) {
	got := xmlEscape(`<a & "b" 'c'>`)
	want := "&lt;a &amp; &quot;b&quot; &apos;c&apos;&gt;"
	if got != want {
		t.Fatalf("xmlEscape = %q, want %q", got, want)
	}
}

func TestSystemdEscape(t *testing.T) {
	got := systemdEscape(`/home/user/my "dir"\%1`)
	want := `/home/user/my \"dir\"\\%%1`
	if got != want {
		t.Fatalf("systemdEscape = %q, want %q", got, want)
	}
}

func TestDefinitionReplacementAndSystemdPaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service")
	if err := writeDefinition(path, "first"); err != nil {
		t.Fatal(err)
	}
	if err := writeDefinition(path, "second"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if err := writeDefinition(path+".link", "changed"); err == nil {
		t.Fatal("followed a redirected service file")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "second" {
		t.Fatalf("unexpected definition %q %v", b, err)
	}
	if got := systemdArgument("/path/$HOME/%i\nunit"); got != `/path/$$HOME/%%i\nunit` {
		t.Fatalf("systemd argument %q", got)
	}
}
