// Package upgrade exchanges an installed Conduit executable with a trusted
// local build. Rollback uses the same operation with a saved backup as input.
package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type Request struct {
	Source, Target string
	SHA256         string // trusted digest of the input executable
	CurrentSHA256  string // optional precondition on the installed executable
}

type Result struct {
	Version      string
	Backup       string
	BackupSHA256 string
}

// Replace verifies the staged executable and keeps the displaced binary at
// an exclusive sibling path. It never downloads a release or manages services.
func Replace(ctx context.Context, req Request) (Result, error) {
	for _, path := range []string{req.Target, req.Source} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") {
			return Result{}, fmt.Errorf("expected a clean absolute binary path, got %q", path)
		}
	}
	if req.Source == req.Target {
		return Result{}, errors.New("source and target must differ")
	}
	if !validDigest(req.SHA256) {
		return Result{}, errors.New("--sha256 requires the trusted 64-digit hexadecimal SHA-256 of the binary")
	}
	if req.CurrentSHA256 != "" && !validDigest(req.CurrentSHA256) {
		return Result{}, errors.New("--current-sha256 must be a 64-digit hexadecimal SHA-256")
	}
	req.SHA256 = strings.ToLower(req.SHA256)
	req.CurrentSHA256 = strings.ToLower(req.CurrentSHA256)
	return replace(ctx, req)
}

func validDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
