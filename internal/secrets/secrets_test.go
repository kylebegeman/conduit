package secrets

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveEnvFileAndLiteral(t *testing.T) {
	ctx := context.Background()
	t.Setenv("CONDUIT_TEST_SECRET", "  super-secret-value  ")

	got, err := Resolve(ctx, "env:CONDUIT_TEST_SECRET")
	if err != nil || got != "super-secret-value" {
		t.Fatalf("env resolve = %q, %v", got, err)
	}
	if _, err := Resolve(ctx, "env:CONDUIT_UNSET_SECRET_XYZ"); err == nil {
		t.Fatal("expected error for unset env secret")
	}

	dir := t.TempDir()
	secretFile := filepath.Join(dir, "key.txt")
	if err := os.WriteFile(secretFile, []byte("file-key-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Resolve(ctx, "file:"+secretFile)
	if err != nil || got != "file-key-123" {
		t.Fatalf("file resolve = %q, %v", got, err)
	}

	// Literal fallback (including colons like sk-proj:abc)
	got, err = Resolve(ctx, "sk-literal-123")
	if err != nil || got != "sk-literal-123" {
		t.Fatalf("literal resolve = %q, %v", got, err)
	}
}

func TestResolveCredentialsDirectorySecurity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("systemd credentials need POSIX permission bits, so Windows refuses them all")
	}
	ctx := context.Background()
	rawDir := t.TempDir()
	// Resolve symlinks on macOS (/var -> /private/var)
	dir, err := filepath.EvalSymlinks(rawDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	credFile := filepath.Join(dir, "client-api-key")
	if err := os.WriteFile(credFile, []byte("cred-secret-xyz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", dir)

	got, err := Resolve(ctx, "cred-dir:client-api-key")
	if err != nil || got != "cred-secret-xyz" {
		t.Fatalf("cred-dir resolve = %q, %v", got, err)
	}

	// Reject world-readable credential files
	if err := os.Chmod(credFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(ctx, "cred-dir:client-api-key"); err == nil {
		t.Fatal("expected error for overly permissive credential file")
	}

	// Reject symlinks
	linkFile := filepath.Join(dir, "link-key")
	if err := os.Symlink(credFile, linkFile); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(ctx, "cred-dir:link-key"); err == nil {
		t.Fatal("expected error for symlinked credential file")
	}
}

func TestGenerateHexKeyAndHashing(t *testing.T) {
	k1, err := GenerateHexKey()
	if err != nil || len(k1) != 64 {
		t.Fatalf("GenerateHexKey = %q (%d), err=%v", k1, len(k1), err)
	}
	k2, err := GenerateHexKey()
	if err != nil || k1 == k2 {
		t.Fatalf("expected distinct keys")
	}
	if !EqualDigest(HashKey(k1), HashKey(k1)) {
		t.Fatal("EqualDigest returned false for identical keys")
	}
	if EqualDigest(HashKey(k1), HashKey(k2)) {
		t.Fatal("EqualDigest returned true for different keys")
	}
}

func TestFileReferenceRequiresPrivateRegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses ACLs instead of POSIX permission bits")
	}
	path := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0640, 0604, 0620, 0400, 0600} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		got, err := Resolve(t.Context(), "file:"+path)
		if mode&0077 != 0 {
			if err == nil || got != "" {
				t.Errorf("accepted shared secret file with mode %o", mode)
			}
		} else if err != nil || got != "fixture" {
			t.Errorf("private mode %o: %v", mode, err)
		}
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(t.Context(), "file:"+path+".link"); err == nil {
		t.Fatal("accepted symlink")
	}
	if err := os.Link(path, path+".other"); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(t.Context(), "file:"+path); err == nil {
		t.Error("accepted multiply linked secret")
	}
	if err := os.Remove(path + ".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, maxSecretBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(t.Context(), "file:"+path); err == nil {
		t.Fatal("accepted oversized file")
	}
}

func TestManagedCredentialLookupNeverWritesToNativeStore(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREDENTIALS_DIRECTORY", dir)
	store := func(context.Context, string, string, string) error {
		t.Error("attempted native write despite managed directory")
		return nil
	}
	if created, err := ensureKey(t.Context(), "fixture", "missing", store); err == nil || created {
		t.Error("failed managed lookup must be reported to the caller")
	}
}
