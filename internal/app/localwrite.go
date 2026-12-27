package app

import (
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/neiromaster/domsync/internal/localfile"
)

type stagedLocal struct {
	root         *os.Root
	name, target string
}

func stageLocal(identity localfile.Identity, data []byte) (_ *stagedLocal, err error) {
	root, err := identity.OpenDirectory()
	if err != nil {
		return nil, err
	}
	stage := &stagedLocal{root: root, target: filepath.Base(identity.Destination())}
	defer func() {
		if err != nil {
			stage.cleanup()
		}
	}()

	name := ".domsync-" + rand.Text() + ".tmp"
	tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	stage.name = name
	defer func() { _ = tmp.Close() }()
	if _, err := tmp.Write(data); err != nil {
		return nil, err
	}
	mode := fs.FileMode(0o644)
	if info := identity.FileInfo(); info != nil {
		mode = info.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return stage, nil
}

func (s *stagedLocal) cleanup() {
	if s.name != "" {
		_ = s.root.Remove(s.name)
	}
	_ = s.root.Close()
}

func (s *stagedLocal) commit() error {
	if err := s.root.Rename(s.name, s.target); err != nil {
		return err
	}
	s.name = ""
	return nil
}
