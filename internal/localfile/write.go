package localfile

import (
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"
)

type StagedWrite struct {
	root         *os.Root
	name, target string
}

func (id Identity) StageWrite(data []byte) (_ *StagedWrite, err error) {
	root, err := id.openDirectory()
	if err != nil {
		return nil, err
	}
	stage := &StagedWrite{root: root, target: filepath.Base(id.destination)}
	defer func() {
		if err != nil {
			stage.Cleanup()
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
	if info := id.fileInfo; info != nil {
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

func (s *StagedWrite) Cleanup() {
	if s.name != "" {
		_ = s.root.Remove(s.name)
	}
	_ = s.root.Close()
}

func (s *StagedWrite) Commit() error {
	if err := s.root.Rename(s.name, s.target); err != nil {
		return err
	}
	s.name = ""
	return nil
}

func (id Identity) openDirectory() (*os.Root, error) {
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
