//go:build unix

package app

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openCacheEntry(dir *os.File, name string) (*os.File, error) {
	for {
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err == nil {
			return os.NewFile(uintptr(fd), name), nil
		}
		if !errors.Is(err, unix.EINTR) {
			return nil, err
		}
	}
}

func unlinkCacheDirectory(parent uintptr, name string) error {
	for {
		err := unix.Unlinkat(int(parent), name, unix.AT_REMOVEDIR)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
