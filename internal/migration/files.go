package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

var errInvalid = errors.New("invalid or unsupported data")

type inputDir struct {
	*os.Root
	info  os.FileInfo
	names map[string]bool
}

func openInput(path string) (*inputDir, error) {
	if path == "" {
		return nil, errInvalid
	}
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || !private(info) {
		return nil, errInvalid
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errInvalid
	}
	d := &inputDir{Root: root, info: info, names: make(map[string]bool)}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, errInvalid
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, errInvalid
	}
	defer dir.Close()
	names, err := dir.Readdirnames(4097)
	if err != nil && err != io.EOF || len(names) > 4096 {
		root.Close()
		return nil, errInvalid
	}
	for _, name := range names {
		d.names[name] = true
	}
	return d, nil
}

func (d *inputDir) same(other *inputDir) bool {
	return os.SameFile(d.info, other.info)
}

func (d *inputDir) has(name string) bool { return d.names[name] }

func (d *inputDir) read(name string, limit int64) ([]byte, error) {
	// os.Root permits links whose targets stay inside the root. Require
	// this exact directory entry and the descriptor to be the same file.
	entry, err := d.Lstat(name)
	if err != nil || !entry.Mode().IsRegular() || !private(entry) {
		return nil, errInvalid
	}
	f, err := d.OpenFile(name, readFlags, 0)
	if err != nil {
		return nil, errInvalid
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(entry, info) || !private(info) || info.Size() > limit {
		return nil, errInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != info.Size() || !validJSON(b) {
		return nil, errInvalid
	}
	return b, nil
}

// encoding/json normally accepts repeated keys and case aliases. Either can
// turn a saved budget or an empty allowlist into an unrestricted one.
func validJSON(b []byte) bool {
	if !utf8.Valid(b) || !json.Valid(b) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 32 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				t, err := dec.Token()
				k, ok := t.(string)
				key := strings.ToLower(k)
				if err != nil || !ok || seen[key] || !value(depth+1) {
					return false
				}
				seen[key] = true
			}
		case json.Delim('['):
			for dec.More() {
				if !value(depth + 1) {
					return false
				}
			}
		default:
			return depth != 0
		}
		_, err = dec.Token()
		return err == nil
	}
	return value(0)
}

func strict(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return errInvalid
	}
	return nil
}

// Resolve the existing parent and check directory identity, including aliases
// on case-insensitive filesystems. Never create a child in either input tree.
func destination(path string, source, accounts *inputDir) (string, error) {
	if path == "" {
		return "dry-run", nil
	}
	invalid := errors.New("--stage must name a new directory outside the inputs with an existing parent")
	abs, err := filepath.Abs(path)
	if err != nil || strings.TrimSpace(abs) != abs {
		return "", invalid
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", invalid
	}
	for cur := parent; ; cur = filepath.Dir(cur) {
		info, err := os.Stat(cur)
		if err != nil || !info.IsDir() || os.SameFile(info, source.info) || accounts != nil && os.SameFile(info, accounts.info) {
			return "", invalid
		}
		if cur == filepath.Dir(cur) {
			break
		}
	}
	dst := filepath.Join(parent, filepath.Base(abs))
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return "", invalid
	}
	return dst, nil
}

// Reserve the root exclusively, then create the config last. A failed write
// leaves an incomplete private directory for the operator to inspect. Never
// recursively delete a path that someone else could have replaced.
func writeStage(dst string, files map[string][]byte) error {
	if err := os.Mkdir(dst, 0700); err != nil {
		return errors.New("could not create a new private staging directory")
	}
	failed := errors.New("staging incomplete, do not use this directory")
	dir, err := openInput(dst)
	if err != nil {
		return failed
	}
	defer dir.Close()
	if len(dir.names) != 0 {
		return failed
	}
	for _, sub := range []string{"state", "accounts"} {
		if err := dir.Mkdir(sub, 0700); err != nil {
			return failed
		}
	}
	var names []string
	for name := range files {
		if name != "config.yaml" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range append(names, "config.yaml") {
		f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return failed
		}
		_, err = f.Write(files[name])
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err != nil || closeErr != nil {
			return failed
		}
	}
	return nil
}
