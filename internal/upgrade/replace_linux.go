package upgrade

import (
	"context"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

func exchange(fd int, a, b string) error {
	return unix.Renameat2(fd, a, fd, b, unix.RENAME_EXCHANGE)
}

func versionCommand(ctx context.Context, f *os.File) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", "--version")
	cmd.ExtraFiles = []*os.File{f}
	return cmd, nil
}
