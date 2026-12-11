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
