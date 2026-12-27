package localfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Identity records where a configured source resolves and whether its leaf exists.
type Identity struct {
	path, parent, destination string
	parentInfo, directoryInfo os.FileInfo
	fileInfo                  os.FileInfo
}

func Inspect(path string) (Identity, error) {
	parent, parentInfo, err := inspectParent(filepath.Dir(path))
	if err != nil {
		return Identity{}, err
	}
	id := Identity{
		path: path, parent: parent, parentInfo: parentInfo,
		destination: filepath.Join(parent, filepath.Base(path)), directoryInfo: parentInfo,
	}
	leaf, err := statIdentity(id.destination)
	if errors.Is(err, os.ErrNotExist) {
		return id, nil
	}
	if err != nil {
		return Identity{}, err
	}
	if leaf.Mode()&os.ModeSymlink != 0 {
		id.destination, err = filepath.EvalSymlinks(id.destination)
		if err != nil {
			return Identity{}, err
		}
		id.directoryInfo, err = statDirectory(filepath.Dir(id.destination))
		if err != nil {
			return Identity{}, err
		}
		leaf, err = statIdentity(id.destination)
		if err != nil {
			return Identity{}, err
		}
	}
	if !leaf.Mode().IsRegular() {
		return Identity{}, fmt.Errorf("%q is not a regular file", path)
	}
	id.fileInfo = leaf
	return id, nil
}

func inspectParent(path string) (string, os.FileInfo, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, fmt.Errorf("source parent %q: %w", path, err)
	}
	info, err := statDirectory(resolved)
	return resolved, info, err
}

func statDirectory(path string) (os.FileInfo, error) {
	info, err := statIdentity(path)
	if err != nil {
		return nil, fmt.Errorf("source parent %q: %w", path, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source parent %q is not a directory", path)
	}
	return info, nil
}

func (id Identity) Destination() string   { return id.destination }
func (id Identity) FileInfo() os.FileInfo { return id.fileInfo }

func (id Identity) Check() error {
	now, err := Inspect(id.path)
	if err != nil {
		return fmt.Errorf("%s changed during sync: %w", id.path, err)
	}
	if id.parent != now.parent || id.destination != now.destination ||
		!os.SameFile(id.parentInfo, now.parentInfo) || !os.SameFile(id.directoryInfo, now.directoryInfo) ||
		!sameLeaf(id.fileInfo, now.fileInfo) {
		return id.changed()
	}
	return nil
}

func sameLeaf(before, now os.FileInfo) bool {
	if before == nil || now == nil {
		return before == nil && now == nil
	}
	return os.SameFile(before, now) && before.Mode().Perm() == now.Mode().Perm()
}

func (id Identity) changed() error { return fmt.Errorf("%s changed during sync", id.path) }

// Read returns nil for a source that is still absent.
func (id Identity) Read(limit int) ([]byte, error) {
	file, err := id.open()
	if err != nil || file == nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s: larger than %d bytes", id.path, limit)
	}
	return data, nil
}

func (id Identity) open() (*os.File, error) {
	if err := id.Check(); err != nil {
		return nil, err
	}
	if id.fileInfo == nil {
		return nil, nil
	}
	file, err := os.Open(id.destination) //nolint:gosec // resolved user-configured source
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !sameLeaf(id.fileInfo, info) {
		err = id.changed()
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// OpenDirectory pins the destination directory for staging, cleanup and rename.
func (id Identity) OpenDirectory() (*os.Root, error) {
	root, err := os.OpenRoot(filepath.Dir(id.destination))
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err == nil && !os.SameFile(id.directoryInfo, info) {
		err = id.changed()
	}
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return root, nil
}
