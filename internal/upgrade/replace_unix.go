//go:build darwin || linux

package upgrade

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func replace(ctx context.Context, req Request) (Result, error) {
	return install(ctx, req, smokeVersion)
}

func install(ctx context.Context, req Request, smoke func(context.Context, *os.File) (string, error)) (Result, error) {
	dir, err := openDir(filepath.Dir(req.Target))
	if err != nil {
		return Result{}, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return Result{}, err
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
		return Result{}, errors.New("target directory must belong to you and disallow group and other writes")
	}
	// The directory remains locked across the inode exchange. Locking just
	// the installed file would let a second updater lock the new inode.
	fd := int(dir.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return Result{}, fmt.Errorf("cannot lock target directory for upgrade: %w", err)
	}
	current, err := readBinary(req.Target)
	if err != nil {
		return Result{}, fmt.Errorf("target: %w", err)
	}
	defer current.Close()
	if current.info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return Result{}, errors.New("target must belong to you")
	}
	if req.CurrentSHA256 != "" && current.digest != req.CurrentSHA256 {
		return Result{}, errors.New("target SHA-256 does not match --current-sha256")
	}
	if err := checkBuild(current.File); err != nil {
		return Result{}, fmt.Errorf("target: %w", err)
	}

	source, err := readBinary(req.Source)
	if err != nil {
		return Result{}, fmt.Errorf("source: %w", err)
	}
	defer source.Close()
	if source.digest != req.SHA256 {
		return Result{}, errors.New("source SHA-256 does not match --sha256")
	}
	if source.digest == current.digest {
		return Result{}, errors.New("target already contains this binary")
	}

	// Reserve the eventual backup name exclusively. A single atomic exchange
	// publishes the verified candidate and preserves the original inode.
	backup := req.Target + ".backup-" + rand.Text()
	name := filepath.Base(backup)
	stageFD, err := unix.Openat(fd, name, unix.O_CREAT|unix.O_EXCL|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return Result{}, fmt.Errorf("reserve backup path: %w", err)
	}
	stage := os.NewFile(uintptr(stageFD), backup)
	stagedInfo, err := stage.Stat()
	if err != nil {
		stage.Close()
		return Result{}, err
	}
	swapped := false
	defer func() {
		if !swapped && matches(fd, name, stagedInfo) {
			_ = unix.Unlinkat(fd, name, 0)
		}
	}()
	err = writeStage(stage, source, current.info.Mode().Perm())
	closeErr := stage.Close() // Linux cannot exec a file with an open writer.
	if err != nil || closeErr != nil {
		return Result{}, fmt.Errorf("stage binary: %w", errors.Join(err, closeErr))
	}
	candidate, err := readBinary(backup)
	if err != nil {
		return Result{}, err
	}
	defer candidate.Close()
	if !os.SameFile(stagedInfo, candidate.info) || candidate.digest != req.SHA256 {
		return Result{}, errors.New("staged binary changed")
	}
	if err := checkBuild(candidate.File); err != nil {
		return Result{}, fmt.Errorf("source: %w", err)
	}
	version, err := smoke(ctx, candidate.File)
	if err != nil {
		return Result{}, fmt.Errorf("staged version check: %w", err)
	}

	for _, b := range []*binary{source, current, candidate} {
		if err := b.verify(b.Name()); err != nil {
			return Result{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	target := filepath.Base(req.Target)
	if !matches(fd, name, candidate.info) || !matches(fd, target, current.info) {
		return Result{}, errors.New("target or staged binary changed before exchange")
	}
	if err := exchange(fd, name, target); err != nil {
		return Result{}, fmt.Errorf("atomic exchange failed (requires filesystem support): %w", err)
	}
	swapped = true
	if err := errors.Join(dir.Sync(), current.verify(backup), candidate.verify(req.Target)); err != nil {
		return Result{}, fmt.Errorf("binary exchange completed but verification failed: %w. Keep the service stopped and inspect %q and %q", err, req.Target, backup)
	}
	return Result{Version: version, Backup: backup, BackupSHA256: current.digest}, nil
}

func writeStage(dst *os.File, source *binary, mode os.FileMode) error {
	h := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(dst, h), source.File, source.info.Size()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != source.digest {
		return errors.New("source changed during copy")
	}
	if err := dst.Chmod(mode); err != nil {
		return err
	}
	return dst.Sync()
}

// Pin each component independently. A single O_NOFOLLOW on the executable
// would still traverse symlinks in the containing path.
func openDir(path string) (*os.File, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "" {
			continue
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if err != nil {
			return nil, fmt.Errorf("open directory %q without symlinks: %w", path, err)
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

func matches(fd int, name string, info os.FileInfo) bool {
	var at unix.Stat_t
	st := info.Sys().(*syscall.Stat_t)
	return unix.Fstatat(fd, name, &at, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		at.Dev == st.Dev && at.Ino == st.Ino && at.Nlink == 1
}

type binary struct {
	*os.File
	info   os.FileInfo
	digest string
}

func readBinary(path string) (*binary, error) {
	dir, err := openDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// Reject devices and FIFOs before opening them. Still use O_NONBLOCK
	// and check the opened inode in case the directory entry is replaced.
	var entry unix.Stat_t
	name := filepath.Base(path)
	if err := unix.Fstatat(int(dir.Fd()), name, &entry, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, fmt.Errorf("stat %q: %w", path, err)
	}
	if entry.Mode&unix.S_IFMT != unix.S_IFREG || entry.Nlink != 1 {
		return nil, fmt.Errorf("%q must be a regular file without symlinks or extra hard links", path)
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open binary %q without symlinks: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	if entry.Dev != st.Dev || entry.Ino != st.Ino || st.Nlink != 1 {
		f.Close()
		return nil, fmt.Errorf("%q changed while opening", path)
	}
	mode := info.Mode()
	if mode != mode.Perm() || mode&0100 == 0 || mode&0022 != 0 {
		f.Close()
		return nil, fmt.Errorf("%q must be owner-executable without special permissions or group and other writes", path)
	}
	h := sha256.New()
	if _, err := io.CopyN(h, io.NewSectionReader(f, 0, info.Size()), info.Size()); err != nil {
		f.Close()
		return nil, err
	}
	return &binary{File: f, info: info, digest: fmt.Sprintf("%x", h.Sum(nil))}, nil
}

func (b *binary) verify(path string) error {
	got, err := readBinary(path)
	if err != nil {
		return err
	}
	defer got.Close()
	if !os.SameFile(b.info, got.info) || b.info.Mode() != got.info.Mode() ||
		!b.info.ModTime().Equal(got.info.ModTime()) || got.digest != b.digest {
		return fmt.Errorf("binary %q changed during replacement", path)
	}
	return nil
}

func checkBuild(f *os.File) error {
	info, err := buildinfo.Read(f)
	if err != nil {
		return fmt.Errorf("read Go build information: %w", err)
	}
	if info.Path != "github.com/kylebegeman/conduit/cmd/conduit" {
		return errors.New("expected a Conduit executable")
	}
	var goos, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			goos = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	if goos != runtime.GOOS || arch != runtime.GOARCH {
		return fmt.Errorf("binary platform %s/%s, need %s/%s", goos, arch, runtime.GOOS, runtime.GOARCH)
	}
	return nil
}
