package statefile

import (
	"path/filepath"

	"github.com/gofrs/flock"
)

// Lock takes a state directory for this process, and reports false while another one has it.
// The operating system lets go of the lock when the process ends, however it ends, so the
// empty file that stays behind never blocks a start. Call EnsureStorage first.
func Lock(root string) (release func(), ok bool, err error) {
	lock := flock.New(filepath.Join(root, "state", "serve.lock"))
	if ok, err := lock.TryLock(); err != nil || !ok {
		return nil, false, err
	}
	return func() { _ = lock.Unlock() }, true, nil
}
