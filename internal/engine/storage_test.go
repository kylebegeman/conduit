//go:build unix

package engine

import (
	"os"
	"path/filepath"
	"testing"

	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestEmbeddedAccountStorageCheckedBeforeSDKSetup(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	for _, tc := range []string{"shared directory", "shared credential", "linked credential", "shared inode"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "fixture.json")
			if err := os.WriteFile(file, []byte(`{"type":"codex","disabled":true}`), 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch tc {
			case "shared directory":
				err = os.Chmod(dir, 0755)
			case "shared credential":
				err = os.Chmod(file, 0644)
			case "shared inode":
				err = os.Link(file, filepath.Join(dir, "other"))
			case "linked credential":
				err = os.Symlink(file, filepath.Join(dir, "alias.JSON"))
			}
			if err != nil {
				t.Fatal(err)
			}
			// Stop at the existing payload guard even if the directory check regresses.
			reachedSDK := false
			_, err = start(t.Context(), dir, 0, func(cfg *sdk.Config) {
				reachedSDK = true
				cfg.Payload.Override = []sdk.PayloadRule{{Params: map[string]any{"test": true}}}
			}, nil)
			if err == nil || reachedSDK {
				t.Fatal("unsafe account storage reached SDK configuration")
			}
		})
	}
}
