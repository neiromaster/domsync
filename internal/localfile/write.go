package localfile

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

type StagedWrite struct {
	root         *os.Root
	name, target string
	file         *os.File
	identity     os.FileInfo
	mode         fs.FileMode
	data         []byte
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
	tmp, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	stage.name, stage.file = name, tmp
	stage.identity, err = tmp.Stat()
	if err != nil {
		return nil, err
	}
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
	info, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	stage.mode = info.Mode()
	stage.data = bytes.Clone(data)
	return stage, nil
}

func (s *StagedWrite) closeFile() error {
	if s.file == nil {
		return nil
	}
	file := s.file
	s.file = nil
	return file.Close()
}

func (s *StagedWrite) owns(info fs.FileInfo) bool {
	return s.identity != nil && info.Mode().IsRegular() && os.SameFile(s.identity, info)
}

func (s *StagedWrite) Cleanup() {
	if s.name != "" {
		info, err := s.root.Lstat(s.name)
		_ = s.closeFile()
		if err == nil && s.owns(info) {
			_ = s.root.Remove(s.name)
		}
	}
	_ = s.root.Close()
}

func (s *StagedWrite) Commit() error {
	if s.file == nil {
		return s.changed()
	}
	before, err := s.file.Stat()
	if err != nil {
		return err
	}
	if before.Mode() != s.mode || before.Size() != int64(len(s.data)) {
		return s.changed()
	}
	if err := s.checkContents(); err != nil {
		return err
	}
	info, err := s.root.Lstat(s.name)
	if err != nil || !s.owns(info) || info.Mode() != before.Mode() || info.Size() != before.Size() ||
		!info.ModTime().Equal(before.ModTime()) {
		return s.changed()
	}
	if err := s.closeFile(); err != nil {
		return err
	}
	if err := s.root.Rename(s.name, s.target); err != nil {
		return err
	}
	s.name = ""
	return nil
}

func (s *StagedWrite) checkContents() error {
	var buffer [32 << 10]byte
	for offset := 0; offset < len(s.data); {
		end := offset + min(len(s.data)-offset, len(buffer))
		chunk := buffer[:end-offset]
		if _, err := s.file.ReadAt(chunk, int64(offset)); err != nil {
			if errors.Is(err, io.EOF) {
				return s.changed()
			}
			return err
		}
		if !bytes.Equal(chunk, s.data[offset:end]) {
			return s.changed()
		}
		offset = end
	}
	return nil
}

func (s *StagedWrite) changed() error {
	return fmt.Errorf("staged write for %q changed during sync", s.target)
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
