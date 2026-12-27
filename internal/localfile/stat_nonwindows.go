//go:build !windows

package localfile

import "os"

func statIdentity(path string) (os.FileInfo, error) {
	return os.Lstat(path)
}
