// Package statefile opens private files in Conduit's state directory.
// Callers own the directory and publish replacements by atomic rename.
package statefile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errPrivate = errors.New("expected a private regular state file")

// Private reports whether a file or directory has owner-only access.
// A regular file must also have a single link on Unix.
func Private(info os.FileInfo) bool {
	return (info.IsDir() || info.Mode().IsRegular()) && private(info)
}

// EnsureStorage checks both directories before accepting clients or writing
// starter files. The configured root may be a deliberate mount or symlink,
// but the internal state directory must be a real child of that root.
func EnsureStorage(root string) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() || !protectedDir(info) {
		return errors.New("state_dir must be owned by the service user and writable only by that user")
	}
	dir := filepath.Join(root, "state")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !protectedDir(info) {
		return errors.New("state must be an owned directory without links or shared write access")
	}
	return nil
}

func openExisting(path string, flags int) (*os.File, os.FileInfo, error) {
	entry, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !entry.Mode().IsRegular() || !private(entry) {
		return nil, nil, errPrivate
	}
	f, err := os.OpenFile(path, flags|openFlags, 0)
	if err != nil {
		// Only an absent directory entry can mean fresh accounting state.
		return nil, nil, errPrivate
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(entry, info) || !private(info) {
		f.Close()
		return nil, nil, errPrivate
	}
	return f, info, nil
}

// Read refuses a file that changes size while being read. A positive limit
// also bounds the initial file size.
func Read(path string, limit int64) ([]byte, error) {
	f, info, err := openExisting(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if limit > 0 && info.Size() > limit {
		return nil, errors.New("state file too large")
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errors.New("could not read a complete state file")
	}
	return data, nil
}

// Append opens an existing journal without truncating or creating it.
func Append(path string) (*os.File, error) {
	f, _, err := openExisting(path, os.O_WRONLY|os.O_APPEND)
	return f, err
}
