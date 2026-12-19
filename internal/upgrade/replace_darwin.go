package upgrade

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func exchange(fd int, a, b string) error {
	return unix.RenameatxNp(fd, a, fd, b, unix.RENAME_SWAP)
}

func versionCommand(ctx context.Context, f *os.File) (*exec.Cmd, error) {
	// macOS cannot exec /dev/fd/3. Address the open file by volume and
	// file ID so a pathname substitution cannot change the smoke binary.
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	path := fmt.Sprintf("/.vol/%d/%d", st.Dev, st.Ino)
	return exec.CommandContext(ctx, path, "--version"), nil
}
