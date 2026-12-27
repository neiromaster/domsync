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

func TestSyncRejectsChangedStagedLocalFile(t *testing.T) {
	for _, change := range []string{"replacement", "contents", "mode"} {
		t.Run(change, func(t *testing.T) {
			const original = "a.com\n"
			cfg, runner := setupOne(t, original, "b.com\n")
			dir := filepath.Dir(cfg)
			var staged string
			editor := &editingRunner{fakeRunner: runner, afterWrite: func() {
				matches, err := filepath.Glob(filepath.Join(dir, ".domsync-*.tmp"))
				if err != nil || len(matches) != 1 {
					t.Fatalf("staged files = %v, err = %v, want one", matches, err)
				}
				staged = matches[0]
				switch change {
				case "replacement":
					data := mustRead(t, staged)
					info, err := os.Stat(staged)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(staged, staged+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(staged, data, info.Mode().Perm()); err != nil {
						t.Fatal(err)
					}
				case "contents":
					data := mustRead(t, staged)
					data[0] = 'z'
					writeTestFile(t, staged, string(data))
				case "mode":
					if err := os.Chmod(staged, 0o400); err != nil {
						t.Fatal(err)
					}
				}
			}}
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
				return editor, nil
			})
			if ExitCode(err) != 1 {
				t.Errorf("exit = %d, want local failure; err = %v", ExitCode(err), err)
			}
			file := onlyFile(t, rep)
			if file.Router == nil || !file.Router.Written || file.Router.Unverified || file.Local == nil || file.Local.Written {
				t.Errorf("want confirmed remote-only write, got %+v", file)
			}
			if got := string(mustRead(t, filepath.Join(dir, "domains.txt"))); got != original {
				t.Errorf("source = %q, want %q", got, original)
			}
			if change == "replacement" {
				if got, want := string(mustRead(t, staged)), string(mustRead(t, staged+".old")); got != want {
					t.Errorf("replacement = %q, want %q", got, want)
				}
			}
		})
	}
}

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
