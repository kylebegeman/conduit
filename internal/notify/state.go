package notify

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

const (
	maxAccounts = 512
	maxWatches  = 256
	maxWindows  = 2048
)

// The file contains only timestamps, flags and opaque keys. In particular,
// never persist account names, watch text, model IDs or upstream errors here.
type memory struct {
	Version     int                `json:"version"`
	Health      incident           `json:"health"`
	Accounts    map[string]account `json:"accounts"`
	Unavailable map[string]bool    `json:"unavailable"`
	Windows     map[string]int64   `json:"windows"`
	Watches     map[string]watch   `json:"watches"`
}

type incident struct {
	Since    int64 `json:"since,omitempty"`
	Reported bool  `json:"reported,omitempty"`
}

type account struct {
	Login bool     `json:"login,omitempty"`
	Usage incident `json:"usage"`
	Paid  incident `json:"paid"`
}

type watch struct {
	CreatedAt    int64 `json:"createdAt"`
	AllowCredits bool  `json:"allowCredits,omitempty"`
	Reported     bool  `json:"reported,omitempty"`
	RetryUntil   int64 `json:"retryUntil,omitempty"`
}

func newMemory() memory {
	return memory{
		Version:     1,
		Accounts:    make(map[string]account),
		Unavailable: make(map[string]bool),
		Windows:     make(map[string]int64),
		Watches:     make(map[string]watch),
	}
}

func key(parts ...string) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validKeys[T any](entries map[string]T, limit int) bool {
	if entries == nil || len(entries) > limit {
		return false
	}
	for id := range entries {
		if _, err := hex.DecodeString(id); err != nil || len(id) != sha256.Size*2 {
			return false
		}
	}
	return true
}

func (m *monitor) load() error {
	info, err := os.Lstat(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return os.ErrInvalid
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		return err
	}
	var saved memory
	if json.Unmarshal(data, &saved) != nil || saved.Version != 1 ||
		!validKeys(saved.Accounts, maxAccounts) || !validKeys(saved.Watches, maxWatches) ||
		!validKeys(saved.Windows, maxWindows) || !validKeys(saved.Unavailable, maxAccounts) {
		return os.ErrInvalid
	}
	m.memory = saved
	if info.Mode().Perm() == 0o600 {
		m.lastSaved = data
	}
	return nil
}

func (m *monitor) save() error {
	if m.path == "" {
		return nil
	}
	data, err := json.Marshal(m.memory)
	if err != nil || bytes.Equal(data, m.lastSaved) {
		return err
	}
	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".notifications-*") // private (0600), same filesystem
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), m.path); err != nil {
		return err
	}
	m.lastSaved = data
	return nil
}
