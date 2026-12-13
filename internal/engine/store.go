package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// CheckAccountDir checks metadata only. The SDK enumerates JSON files
// recursively, including any with an uppercase extension.
func CheckAccountDir(dir string) error {
	return filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, os.ErrNotExist) {
				return os.ErrNotExist
			}
			return errors.New("cannot inspect embedded account directory")
		}
		if path == dir && !entry.IsDir() {
			return errors.New("invalid embedded account directory")
		}
		if !entry.IsDir() && !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) ||
			(runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return errors.New("embedded accounts require private directories and private regular JSON files")
		}
		return nil
	})
}

// The SDK's file watcher normally copies the plan from saved metadata.
// Without it, startup would give every Codex login the Pro catalog.
type accountStore struct{ *sdkAuth.FileTokenStore }

func (s *accountStore) List(ctx context.Context) ([]*auth.Auth, error) {
	accounts, err := s.FileTokenStore.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		if a == nil || a.Provider != "codex" {
			continue
		}
		plan, _ := a.Metadata["plan_type"].(string)
		plan = strings.ToLower(strings.TrimSpace(plan))
		switch plan {
		case "team", "business", "go", "plus", "pro", "promax", "free":
		default:
			plan = "free"
		}
		if a.Attributes == nil {
			a.Attributes = make(map[string]string)
		}
		a.Attributes["plan_type"] = plan
	}
	return accounts, nil
}
