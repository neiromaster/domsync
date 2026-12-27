//go:build unix

package app

import (
	"errors"

	"golang.org/x/sys/unix"
)

func unlinkCacheDirectory(parent uintptr, name string) error {
	for {
		err := unix.Unlinkat(int(parent), name, unix.AT_REMOVEDIR)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
