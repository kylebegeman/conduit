package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setHome moves the user's folder, which Windows names by another variable.
func setHome(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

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

func TestStartsAtLogin(t *testing.T) {
	const darwin, linux = "Library/LaunchAgents/dev.conduit.gateway.plist", ".config/systemd/user/conduit.service"
	yes, no := true, false
	for name, tc := range map[string]struct {
		platform string
		root     string // One file or directory of the system.
		home     string // The definition, if there is one.
		more     string
		want     *bool
	}{
		"a Mac with the service":         {platform: "darwin", home: darwin, want: &yes},
		"a Mac without it":               {platform: "darwin", want: &no},
		"the other platform's file":      {platform: "darwin", home: linux, want: &no},
		"Linux with the service":         {platform: "linux", root: "run/systemd/system/x", home: linux, want: &yes},
		"Linux without it":               {platform: "linux", root: "run/systemd/system/x", want: &no},
		"Linux without systemd":          {platform: "linux", home: linux},
		"a Docker container":             {platform: "linux", root: "run/systemd/system/x", more: ".dockerenv", home: linux},
		"a Podman container":             {platform: "linux", root: "run/systemd/system/x", more: "run/.containerenv", home: linux},
		"a platform that has no service": {platform: "windows", home: darwin},
	} {
		root, home := t.TempDir(), t.TempDir()
		for dir, files := range map[string][]string{root: {tc.root, tc.more}, home: {tc.home}} {
			for _, file := range files {
				if file == "" {
					continue
				}
				path := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		got := startsAtLogin(tc.platform, root, home)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
