package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func LockPath(configPath string) string {
	name := filepath.Base(configPath)
	if ext := filepath.Ext(name); ext != "" && ext != name {
		name = strings.TrimSuffix(name, ext)
	}
	name = strings.TrimLeft(name, ".")
	return filepath.Join(filepath.Dir(configPath), "."+name+".lock")
}

type localPath struct {
	name, field string
	info        os.FileInfo
	writable    bool
}

type localPaths []localPath

type pathUse uint8

const (
	readPath pathUse = iota
	writePath
	reservedPath // unused in this operation, but must not be overwritten
)

// A cache write can create several missing directories. Resolve the closest
// existing ancestor, then append the missing suffix to its physical path.
func resolveLocalPath(name string, use pathUse) (string, error) {
	ancestor := name
	for links := 0; links <= 40; {
		resolved, err := filepath.EvalSymlinks(ancestor)
		if err == nil {
			if ancestor == name {
				return resolved, nil
			}
			suffix, err := filepath.Rel(ancestor, name)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) || ancestor == filepath.Dir(ancestor) {
			return "", err
		}
		if dest, e := os.Readlink(ancestor); e == nil {
			if use != reservedPath {
				return "", fmt.Errorf("dangling symlink %q", ancestor)
			}
			if !filepath.IsAbs(dest) {
				dest = filepath.Join(filepath.Dir(ancestor), dest)
			}
			suffix, err := filepath.Rel(ancestor, name)
			if err != nil {
				return "", err
			}
			name = filepath.Join(dest, suffix)
			ancestor = name
			links++
			continue
		}
		ancestor = filepath.Dir(ancestor)
	}
	return "", fmt.Errorf("too many links resolving %q", name)
}

func (paths localPaths) check(name, field string, use pathUse) (localPath, error) {
	optional := use == reservedPath
	writable := use == writePath
	info, err := os.Stat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) && !optional {
		return localPath{}, fmt.Errorf("%s: %w", field, err)
	}
	resolved, err := resolveLocalPath(name, use)
	if err != nil {
		if !optional {
			return localPath{}, fmt.Errorf("%s: %w", field, err)
		}
		// Inaccessible files from an unused server still reserve their names.
		resolved = name
	}
	candidate := localPath{resolved, field, info, writable}
	return candidate, paths.checkOverlap(name, candidate)
}

func (paths localPaths) checkOverlap(name string, candidate localPath) error {
	for _, prev := range paths {
		if !prev.writable && !candidate.writable {
			continue
		}
		if prev.overlaps(candidate) {
			return fmt.Errorf("%s %q conflicts with %s", candidate.field, name, prev.field)
		}
	}
	return nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (p localPath) overlaps(other localPath) bool {
	if samePath(p.name, other.name) {
		return true
	}
	if p.info != nil && other.info != nil {
		return os.SameFile(p.info, other.info)
	}
	return p.blocksParentOf(other) || other.blocksParentOf(p)
}

// An absent filename may also be a directory another path needs. In either
// order, creating a file there or making directories for the cache would
// prevent the other file from being created.
func (p localPath) blocksParentOf(other localPath) bool {
	if p.info != nil {
		return false
	}
	for dir := filepath.Dir(other.name); ; dir = filepath.Dir(dir) {
		if samePath(p.name, dir) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// CanUseCache keeps optional update checks from overwriting configured files.
func (c *Config) CanUseCache(name string) bool {
	if !filepath.IsAbs(name) {
		return false
	}
	cache, err := c.paths.check(name, "update cache", writePath)
	if err != nil {
		return false
	}
	return cache.info == nil || cache.info.Mode().IsRegular()
}

// CanRemoveCache checks configured paths without requiring a config or SSH credentials.
func CanRemoveCache(explicit, name string) bool {
	path, err := Discover(explicit)
	if err != nil {
		return errors.Is(err, errConfigNotFound)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	cfg, err := loadShape(path, validationScope{mode: retryPreviewValidation})
	return err == nil && cfg.validatePaths(retryValidation) == nil && cfg.CanUseCache(name)
}

// During a retry only the run lock is writable. Parked and unused files
// reserve their paths without having to exist on this machine.
func (c *Config) validatePaths(mode validationMode) error {
	c.paths = nil
	add := func(name, field string, use pathUse) error {
		if name == "" || (use == reservedPath && !filepath.IsAbs(name)) {
			return nil
		}
		p, err := c.paths.check(name, field, use)
		if err != nil {
			return err
		}
		c.paths = append(c.paths, p)
		return nil
	}
	if err := add(c.path, "config", readPath); err != nil {
		return err
	}
	if err := add(LockPath(c.path), "lock", writePath); err != nil {
		return err
	}
	logUse := writePath
	if mode == retryValidation {
		logUse = reservedPath
	}
	if err := add(c.Logging.File, "logging.file", logUse); err != nil {
		return err
	}
	for i, s := range c.Servers {
		sshUse, sourceUse := readPath, writePath
		if mode == retryValidation || !s.IsEnabled() {
			sshUse, sourceUse = reservedPath, reservedPath
		}
		label := serverLabel(i, s)
		if err := add(s.SSHKey, label+".ssh_key", sshUse); err != nil {
			return err
		}
		if err := add(s.KnownHosts, label+".known_hosts", sshUse); err != nil {
			return err
		}
		for j, p := range s.Files {
			field := fmt.Sprintf("%s.files[%d].source", label, j)
			if sourceUse == writePath {
				entry := localPath{p.SourceIdentity.Destination(), field, p.SourceIdentity.FileInfo(), true}
				if err := c.paths.checkOverlap(p.Source, entry); err != nil {
					return err
				}
				c.paths = append(c.paths, entry)
				continue
			}
			if err := add(p.Source, field, sourceUse); err != nil {
				return err
			}
		}
	}
	return nil
}
