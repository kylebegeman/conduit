//go:build darwin || linux

package upgrade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Require --version, the flag shared by all releases. With a positional
// "version" argument, v0.2.0 starts a gateway instead of printing its version.
func fixtures(t *testing.T) func(string, string) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "cmd/conduit"), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.mod"), []byte("module github.com/kylebegeman/conduit\n\ngo 1.26\n"))
	write(t, filepath.Join(dir, "cmd/conduit/main.go"), []byte(`package main

import ("fmt"; "os")

var version = "dev"
func main() {
	if len(os.Args) != 2 || os.Args[1] != "--version" || os.Getenv("SENTINEL") != "" ||
		os.Getenv("HOME") == "" || os.Getenv("HOME") != os.Getenv("CONDUIT_STATE_DIR") {
		os.Exit(3)
	}
	if version == "bad" { fmt.Println("unexpected output"); return }
	fmt.Println("conduit", version)
}
`))
	return func(version, platform string) []byte {
		t.Helper()
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-ldflags", "-s -w -X main.version="+version, "-o", "fixture", "./cmd/conduit")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOOS="+platform, "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture build failed: %v\n%s", err, out)
		}
		return read(t, filepath.Join(dir, "fixture"))
	}
}

func write(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0700); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestReplace(t *testing.T) {
	t.Setenv("SENTINEL", "must not reach the candidate")
	build := fixtures(t)
	old := build("1.0.0", runtime.GOOS)
	next := build("1.0.1", runtime.GOOS)
	setup := func(t *testing.T) Request {
		t.Helper()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		req := Request{Source: filepath.Join(dir, "release"), Target: filepath.Join(dir, "conduit"), SHA256: sum(next)}
		write(t, req.Target, old)
		write(t, req.Source, next)
		if err := os.Chmod(req.Source, 0755); err != nil {
			t.Fatal(err)
		}
		return req
	}

	t.Run("upgrade and rollback", func(t *testing.T) {
		req := setup(t)
		req.SHA256 = strings.ToUpper(req.SHA256)
		req.CurrentSHA256 = sum(old)
		installed, err := Replace(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if installed.Version != "conduit 1.0.1" || installed.BackupSHA256 != sum(old) ||
			!bytes.Equal(read(t, req.Target), next) || !bytes.Equal(read(t, installed.Backup), old) ||
			!bytes.Equal(read(t, req.Source), next) {
			t.Fatalf("incorrect upgrade: %+v", installed)
		}
		if info, err := os.Stat(req.Target); err != nil || info.Mode().Perm() != 0700 {
			t.Fatalf("target permissions changed: %v %v", info, err)
		}
		rollback := Request{Target: req.Target, Source: installed.Backup, SHA256: installed.BackupSHA256, CurrentSHA256: sum(next)}
		restored, err := Replace(t.Context(), rollback)
		if err != nil {
			t.Fatal(err)
		}
		if restored.Version != "conduit 1.0.0" || restored.BackupSHA256 != sum(next) ||
			!bytes.Equal(read(t, req.Target), old) || !bytes.Equal(read(t, installed.Backup), old) ||
			!bytes.Equal(read(t, restored.Backup), next) {
			t.Fatalf("incorrect rollback: %+v", restored)
		}
		if _, err := Replace(t.Context(), rollback); err == nil || !strings.Contains(err.Error(), "--current-sha256") {
			t.Fatalf("accepted stale rollback: %v", err)
		}
	})

	t.Run("tampered backup", func(t *testing.T) {
		req := setup(t)
		installed, err := Replace(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		write(t, installed.Backup, []byte("changed after upgrade"))
		_, err = Replace(t.Context(), Request{
			Target: req.Target, Source: installed.Backup,
			SHA256: installed.BackupSHA256, CurrentSHA256: req.SHA256,
		})
		if err == nil || !strings.Contains(err.Error(), "source SHA-256") || !bytes.Equal(read(t, req.Target), next) {
			t.Fatalf("tampered rollback: %v", err)
		}
	})

	for _, name := range []string{
		"missing digest", "malformed digest", "wrong digest", "wrong current", "same file", "relative",
		"not Conduit", "wrong platform", "bad smoke", "symlink source", "symlink target", "symlink parent",
		"hardlink", "non-executable", "unsafe directory", "fifo", "locked",
	} {
		t.Run(name, func(t *testing.T) {
			req := setup(t)
			original := req.Target
			var err error
			var want string
			switch name {
			case "missing digest":
				req.SHA256 = ""
			case "malformed digest":
				req.SHA256 = strings.Repeat("z", 64)
			case "wrong digest":
				req.SHA256 = sum(old)
			case "wrong current":
				req.CurrentSHA256 = sum(next)
			case "same file":
				req.Source = req.Target
			case "relative":
				req.Target = "conduit"
			case "not Conduit":
				write(t, req.Source, []byte("not an executable"))
				req.SHA256 = sum(read(t, req.Source))
				want = "Go build"
			case "wrong platform", "bad smoke":
				platform, version := runtime.GOOS, "bad"
				want = "version check"
				if name == "wrong platform" {
					platform, version = "linux", "1.0.1"
					if runtime.GOOS == "linux" {
						platform = "darwin"
					}
					want = "binary platform"
				}
				body := build(version, platform)
				write(t, req.Source, body)
				req.SHA256 = sum(body)
			case "symlink source":
				err = os.Symlink(req.Source, req.Source+".link")
				req.Source += ".link"
			case "symlink target":
				err = os.Symlink(req.Target, req.Target+".link")
				req.Target += ".link"
			case "symlink parent":
				link := filepath.Join(filepath.Dir(original), "alias")
				err = os.Symlink(filepath.Dir(original), link)
				req.Target = filepath.Join(link, "conduit")
			case "hardlink":
				err = os.Link(req.Target, req.Target+".alias")
			case "non-executable":
				err = os.Chmod(req.Source, 0600)
			case "unsafe directory":
				err = os.Chmod(filepath.Dir(original), 0777)
			case "fifo":
				req.Source += ".fifo"
				err = unix.Mkfifo(req.Source, 0600)
			case "locked":
				dir, openErr := os.Open(filepath.Dir(original))
				if openErr != nil {
					t.Fatal(openErr)
				}
				defer dir.Close()
				err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
				want = "lock target"
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Replace(t.Context(), req); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected refusal including %q, got %v", want, err)
			}
			if !bytes.Equal(read(t, original), old) {
				t.Fatal("changed original")
			}
			if backups, err := filepath.Glob(original + ".backup-*"); err != nil || len(backups) != 0 {
				t.Fatalf("unexpected backups: %q %v", backups, err)
			}
		})
	}

	for _, name := range []string{"target", "stage", "source"} {
		t.Run("race replacing "+name, func(t *testing.T) {
			req := setup(t)
			var replaced string
			_, err := install(t.Context(), req, func(_ context.Context, staged *os.File) (string, error) {
				replaced = map[string]string{"target": req.Target, "stage": staged.Name(), "source": req.Source}[name]
				if err := os.Rename(replaced, replaced+".saved"); err != nil {
					t.Fatal(err)
				}
				write(t, replaced, []byte("other writer"))
				return "conduit 1.0.1", nil
			})
			if err == nil || string(read(t, replaced)) != "other writer" {
				t.Fatalf("clobbered concurrent writer: %v", err)
			}
			if name != "target" && !bytes.Equal(read(t, req.Target), old) {
				t.Fatal("changed original")
			}
		})
	}
}
