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

func (paths localPaths) check(name, field string, writable bool) (localPath, error) {
	info, err := os.Stat(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return localPath{}, fmt.Errorf("%s: %w", field, err)
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return localPath{}, fmt.Errorf("%s: %w", field, err)
		}
		if fi, e := os.Lstat(name); e == nil && fi.Mode()&os.ModeSymlink != 0 {
			return localPath{}, fmt.Errorf("%s: dangling symlink %q", field, name)
		}
		resolved = name
		if dir, e := filepath.EvalSymlinks(filepath.Dir(name)); e == nil {
			resolved = filepath.Join(dir, filepath.Base(name))
		}
	}
	for _, prev := range paths {
		if !prev.writable && !writable {
			continue
		}
		if prev.name == resolved || ((runtime.GOOS == "windows" || runtime.GOOS == "darwin") && strings.EqualFold(prev.name, resolved)) || (prev.info != nil && info != nil && os.SameFile(prev.info, info)) {
			return localPath{}, fmt.Errorf("%s %q conflicts with %s", field, name, prev.field)
		}
	}
	return localPath{resolved, field, info, writable}, nil
}

// CanUseCache keeps optional update checks from overwriting a file reserved by the run.
func (c *Config) CanUseCache(name string) bool {
	if name == "" {
		return false
	}
	_, err := c.paths.check(name, "update cache", true)
	return err == nil
}

func (c *Config) validatePaths() error {
	c.paths = nil
	add := func(name, field string, writable bool) error {
		if name == "" {
			return nil
		}
		p, err := c.paths.check(name, field, writable)
		if err != nil {
			return err
		}
		c.paths = append(c.paths, p)
		return nil
	}
	if err := add(c.path, "config", false); err != nil {
		return err
	}
	if err := add(LockPath(c.path), "lock", true); err != nil {
		return err
	}
	if err := add(c.Logging.File, "logging.file", true); err != nil {
		return err
	}
	for i, s := range c.Servers {
		if !s.IsEnabled() {
			continue
		}
		label := serverLabel(i, s)
		if err := add(s.SSHKey, label+".ssh_key", false); err != nil {
			return err
		}
		if err := add(s.KnownHosts, label+".known_hosts", false); err != nil {
			return err
		}
		for j, p := range s.Files {
			if err := add(p.Source, fmt.Sprintf("%s.files[%d].source", label, j), true); err != nil {
				return err
			}
		}
	}
	return nil
}
