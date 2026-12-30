package statefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockHasOneHolder(t *testing.T) {
	root := t.TempDir()
	if err := EnsureStorage(root); err != nil {
		t.Fatal(err)
	}
	release, ok, err := Lock(root)
	if err != nil || !ok {
		t.Fatalf("first: %v, %v", ok, err)
	}
	if _, ok, err := Lock(root); err != nil || ok {
		t.Fatalf("second while the first holds it: %v, %v", ok, err)
	}
	release()
	// The file stays, and means nothing without a holder.
	if _, err := os.Stat(filepath.Join(root, "state", "serve.lock")); err != nil {
		t.Fatal(err)
	}
	release, ok, err = Lock(root)
	if err != nil || !ok {
		t.Fatalf("after release: %v, %v", ok, err)
	}
	release()
}
