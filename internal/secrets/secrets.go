package secrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	maxSecretBytes = 4096
	cmdTimeout     = 3 * time.Second
)

// HashKey returns a fixed-length SHA-256 digest suitable for constant-time comparison.
func HashKey(raw string) [32]byte {
	return sha256.Sum256([]byte(raw))
}

// EqualDigest compares two SHA-256 digests in constant time.
func EqualDigest(a, b [32]byte) bool {
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

// GenerateHexKey returns a cryptographically random 64-character lowercase hex key.
func GenerateHexKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random key: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// Resolve resolves a secret specification into its raw string value without ever
// including secret values in returned errors.
//
// Supported forms:
//   - "" (empty -> "")
//   - "env:VAR_NAME"
//   - "file:/abs/path"
//   - "cred-dir:filename" (reads $CREDENTIALS_DIRECTORY/filename with strict ownership/symlink checks)
//   - "keychain:service/account" (macOS Keychain)
//   - "secret-service:service/account" (Linux libsecret secret-tool)
//   - "store:service/account" (portable: CREDENTIALS_DIRECTORY -> Keychain on macOS -> Secret Service on Linux)
//   - literal string (returned trimmed, for backwards-compatible env/flag usage)
func Resolve(ctx context.Context, spec string) (string, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return "", nil
	}
	scheme, rest, hasScheme := strings.Cut(trimmed, ":")
	if !hasScheme {
		return trimmed, nil
	}

	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "env":
		name := strings.TrimSpace(rest)
		if name == "" {
			return "", errors.New("secret env reference requires a variable name")
		}
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			return "", fmt.Errorf("secret environment variable %q is unset or empty", name)
		}
		return v, nil

	case "file":
		return readSecretFile(strings.TrimSpace(rest))

	case "cred-dir":
		return readCredentialsDir(strings.TrimSpace(rest))

	case "keychain":
		svc, acct, err := SplitServiceAccount(rest)
		if err != nil {
			return "", err
		}
		return readKeychain(ctx, svc, acct)

	case "secret-service":
		svc, acct, err := SplitServiceAccount(rest)
		if err != nil {
			return "", err
		}
		return readSecretService(ctx, svc, acct)

	case "store":
		svc, acct, err := SplitServiceAccount(rest)
		if err != nil {
			return "", err
		}
		if os.Getenv("CREDENTIALS_DIRECTORY") != "" {
			return readCredentialsDir(acct)
		}
		switch runtime.GOOS {
		case "darwin":
			return readKeychain(ctx, svc, acct)
		case "linux":
			return readSecretService(ctx, svc, acct)
		default:
			return "", fmt.Errorf("secret store %q is not supported on %s", spec, runtime.GOOS)
		}

	default:
		// Treat unknown prefixes (for example keys that happen to contain ':')
		// as literal values for backward compatibility with raw API keys.
		return trimmed, nil
	}
}

// Store writes a secret to the OS secret store without passing the value on argv.
func Store(ctx context.Context, service, account, value string) error {
	if strings.TrimSpace(service) == "" || strings.TrimSpace(account) == "" {
		return errors.New("service and account are required")
	}
	if strings.TrimSpace(value) == "" {
		return errors.New("secret value cannot be empty")
	}
	if strings.ContainsAny(service+account+value, "\r\n\x00") {
		return errors.New("secret metadata or value contains invalid control characters")
	}

	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		cmd := exec.CommandContext(cctx, "/usr/bin/security", "-i")
		// Pass command via stdin so the secret never appears on process argv.
		line := fmt.Sprintf("add-generic-password -U -s %q -a %q -w %q\n", service, account, value)
		cmd.Stdin = strings.NewReader(line)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("store secret in macOS Keychain (%s/%s): %w", service, account, err)
		}
		return nil
	case "linux":
		cmd := exec.CommandContext(cctx, "/usr/bin/secret-tool", "store", "--label", "Conduit "+account, "service", service, "account", account)
		cmd.Stdin = strings.NewReader(value)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("store secret in Secret Service (%s/%s): %w", service, account, err)
		}
		return nil
	default:
		return fmt.Errorf("OS secret store is not supported on %s", runtime.GOOS)
	}
}

// EnsureKey checks whether service/account exists in the OS secret store and
// generates + stores a 64-hex key if missing.
func EnsureKey(ctx context.Context, service, account string) (created bool, err error) {
	return ensureKey(ctx, service, account, Store)
}

func ensureKey(ctx context.Context, service, account string, store func(context.Context, string, string, string) error) (created bool, err error) {
	existing, err := Resolve(ctx, fmt.Sprintf("store:%s/%s", service, account))
	if err == nil && existing != "" {
		return false, nil
	}
	// A managed directory is authoritative for store: reads. Writing a
	// native entry would modify a different key and still leave this one missing.
	if os.Getenv("CREDENTIALS_DIRECTORY") != "" {
		return false, err
	}
	key, err := GenerateHexKey()
	if err != nil {
		return false, err
	}
	if err := store(ctx, service, account, key); err != nil {
		return false, err
	}
	return true, nil
}

// SplitServiceAccount normalizes the service/account portion for reads and rotation.
func SplitServiceAccount(raw string) (string, string, error) {
	svc, acct, ok := strings.Cut(strings.TrimSpace(raw), "/")
	svc = strings.TrimSpace(svc)
	acct = strings.TrimSpace(acct)
	if !ok || svc == "" || acct == "" || strings.Contains(acct, "/") || strings.ContainsAny(svc+acct, "\r\n\x00") {
		return "", "", errors.New("invalid secret reference: expected service/account")
	}
	return svc, acct, nil
}

func readSecretFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("secret file path is required")
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand home directory: %w", err)
		}
		path = filepath.Join(home, path[2:])
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("stat secret file %q: %w", path, err)
	}
	if !privateSecretFile(info) {
		return "", fmt.Errorf("secret file %q must be a private regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open secret file %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) || !privateSecretFile(opened) {
		return "", errors.New("secret file changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxSecretBytes+1))
	if err != nil {
		return "", fmt.Errorf("read secret file %q: %w", path, err)
	}
	if len(raw) > maxSecretBytes {
		return "", fmt.Errorf("secret file %q exceeds %d bytes", path, maxSecretBytes)
	}
	val := strings.TrimSpace(string(raw))
	if val == "" {
		return "", fmt.Errorf("secret file %q is empty", path)
	}
	return val, nil
}

func privateSecretFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0)
}

func readCredentialsDir(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return "", fmt.Errorf("invalid credential name %q", name)
	}
	dir := strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY"))
	if dir == "" {
		return "", errors.New("CREDENTIALS_DIRECTORY is not set")
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("CREDENTIALS_DIRECTORY must be an absolute path")
	}
	cleanDir := filepath.Clean(dir)
	resolvedDir, err := filepath.EvalSymlinks(cleanDir)
	if err != nil || resolvedDir != cleanDir {
		return "", errors.New("CREDENTIALS_DIRECTORY must be a canonical path without symlinks")
	}
	dirInfo, err := os.Lstat(cleanDir)
	if err != nil || !dirInfo.IsDir() {
		return "", errors.New("CREDENTIALS_DIRECTORY must be an accessible directory")
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return "", errors.New("CREDENTIALS_DIRECTORY must not allow group or world access")
	}
	target := filepath.Join(cleanDir, name)
	info, err := os.Lstat(target)
	if err != nil {
		return "", fmt.Errorf("credential %q not accessible in CREDENTIALS_DIRECTORY", name)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("credential %q must be a regular file without symlinks", name)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("credential %q must not allow group or world access", name)
	}
	return readSecretFile(target)
}

func readKeychain(ctx context.Context, service, account string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read macOS Keychain item %s/%s: %w", service, account, err)
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return "", fmt.Errorf("macOS Keychain item %s/%s is empty", service, account)
	}
	return val, nil
}

func readSecretService(ctx context.Context, service, account string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "/usr/bin/secret-tool", "lookup", "service", service, "account", account)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read Secret Service item %s/%s: %w", service, account, err)
	}
	val := strings.TrimSpace(string(out))
	if val == "" {
		return "", fmt.Errorf("Secret Service item %s/%s is empty", service, account)
	}
	return val, nil
}
