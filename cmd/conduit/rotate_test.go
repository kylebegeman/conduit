package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestRotateDevicePrivateFile(t *testing.T) {
	key := filepath.Join(t.TempDir(), "api.key")
	before := []byte("synthetic-old")
	if err := os.WriteFile(key, before, 0600); err != nil {
		t.Fatal(err)
	}
	c := config.ClientConfig{DeviceKeys: map[string]string{"tablet": "file:" + key}}
	fc := &config.FileConfig{Clients: map[string]config.ClientConfig{"app": c}}
	rotate := func(apply bool) error { return rotateKey(t.Context(), fc, "app", "tablet", apply) }
	if err := rotate(false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(key); !bytes.Equal(b, before) {
		t.Fatal("dry run changed key")
	}
	if err := rotate(true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(key); len(bytes.TrimSpace(b)) != 64 {
		t.Fatal("missing new key")
	}
	c.DeviceKeys["desktop"] = "file:" + key
	if rotate(true) == nil {
		t.Fatal("rotated shared key")
	}
	delete(c.DeviceKeys, "desktop")
	if runtime.GOOS == "windows" {
		return // Windows uses ACLs instead of POSIX permission bits and link counts.
	}
	if st, _ := os.Stat(key); st.Mode().Perm() != 0600 {
		t.Fatal("incorrect file permissions")
	}
	if err := os.Link(key, key+".other"); err != nil {
		t.Fatal(err)
	}
	if rotate(false) == nil || rotate(true) == nil {
		t.Error("accepted multiply linked key")
	}
	if err := os.Remove(key + ".other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if rotate(true) == nil {
		t.Fatal("rotated public file")
	}
}

func TestRotateStoreReferenceIdentity(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	fc := &config.FileConfig{Clients: map[string]config.ClientConfig{"app": {Key: "store:fixture / laptop"}}}
	check := func() error { return rotateKey(t.Context(), fc, "app", "", false) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"STORE:fixture/laptop", "Keychain:fixture/laptop", "secret-service: fixture/ laptop"} {
		fc.Clients["second"] = config.ClientConfig{Key: ref}
		if check() == nil {
			t.Errorf("accepted shared store reference %q", ref)
		}
	}
	fc.Clients["second"] = config.ClientConfig{Key: "store:fixture/other"}
	if err := check(); err != nil {
		t.Fatal(err)
	}
}
