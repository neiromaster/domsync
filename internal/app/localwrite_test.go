package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
)

func TestFailedRemoteWriteCleansStagedLocalFile(t *testing.T) {
	for _, name := range []string{"stable parent", "moved parent"} {
		t.Run(name, func(t *testing.T) {
			if name == "moved parent" && runtime.GOOS == "windows" {
				t.Skip("renaming an open directory is not portable")
			}
			const original = "a.com\n"
			cfg, runner := setup(t, original, "b.com\n")
			dir := filepath.Join(filepath.Dir(cfg), "source")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dir, "domains.txt"), original)
			rewriteTestSource(t, cfg, "source/domains.txt")
			originalDir := dir
			runner.writeErr = errors.New("remote write failed")
			editor := &editingRunner{fakeRunner: runner, afterWrite: func() {
				matches, err := filepath.Glob(filepath.Join(dir, ".domsync-*.tmp"))
				if err != nil || len(matches) != 1 {
					t.Errorf("staged files during remote write = %v, err = %v, want one", matches, err)
				}
				if name == "moved parent" {
					originalDir += "-moved"
					if err := os.Rename(dir, originalDir); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}}
			_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
				return editor, nil
			})
			if ExitCode(err) != 3 {
				t.Errorf("exit = %d, want 3; err = %v", ExitCode(err), err)
			}
			if matches, err := filepath.Glob(filepath.Join(originalDir, ".domsync-*.tmp")); err != nil || len(matches) != 0 {
				t.Errorf("files left staged = %v, err = %v", matches, err)
			}
			if got, err := os.ReadFile(filepath.Join(originalDir, "domains.txt")); err != nil || string(got) != original {
				t.Errorf("local file = %q, err = %v, want %q", got, err, original)
			}
		})
	}
}
