package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/neiromaster/domsync/internal/update"
	"golang.org/x/sys/windows"
)

func TestRunUninstallRemovesReadOnlyWindowsCacheDirectory(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "windows")
	if err := os.Remove(filepath.Join(env.cache, "update.json")); err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(env.cache)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(path, attrs|windows.FILE_ATTRIBUTE_READONLY); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if env.exists(env.cache) {
			_ = windows.SetFileAttributes(path, attrs)
		}
	})
	if got, err := windows.GetFileAttributes(path); err != nil || got&windows.FILE_ATTRIBUTE_READONLY == 0 {
		t.Fatalf("setting read-only cache directory: attrs=%#x err=%v", got, err)
	}
	assertUninstallRemoved(t, runUninstallJSON(t, env, false), env.binary, env.cache)
	if _, err := os.Lstat(env.cache); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read-only cache directory was not removed: %v", err)
	}
}
