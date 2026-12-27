package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
)

func rewriteTestSource(t *testing.T, cfg, source string) {
	t.Helper()
	body, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cfg, strings.Replace(string(body), "source: ./domains.txt", "source: ./"+source, 1))
}

func TestSyncSourceReplaced(t *testing.T) {
	for _, when := range []string{"dial", "remote read", "remote write"} {
		t.Run(when, func(t *testing.T) {
			const original = "a.com\n"
			const remote = "b.com\n"
			const target = "/remote/domains.txt"
			cfg, runner := setup(t, original, remote)
			path := filepath.Join(filepath.Dir(cfg), "domains.txt")
			other := filepath.Join(filepath.Dir(cfg), "replacement.txt")
			writeTestFile(t, other, original)
			replace := func() {
				if err := os.Rename(other, path); err != nil {
					t.Fatal(err)
				}
			}
			editor := &editingRunner{fakeRunner: runner}
			switch when {
			case "remote read":
				editor.afterRead = replace
			case "remote write":
				editor.afterWrite = replace
			}
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
				if when == "dial" {
					replace()
				}
				return editor, nil
			})
			if ExitCode(err) != 1 {
				t.Errorf("exit = %d, want 1; error = %v", ExitCode(err), err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != original {
				t.Errorf("local destination = %q, err = %v; want %q", got, err, original)
			}
			file := onlyFile(t, rep)
			if file.Local != nil && file.Local.Written {
				t.Error("reported local write")
			}
			if when != "remote write" && (len(runner.writes) != 0 || string(runner.files[target]) != remote) {
				t.Errorf("unexpected router write: %v, content = %q", runner.writes, runner.files[target])
			}
		})
	}
}

func TestSyncMissingSourceUnderParentLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions")
	}
	for _, name := range []string{"stable", "retargeted"} {
		t.Run(name, func(t *testing.T) {
			const remote = "b.com\n"
			cfg, runner := setup(t, "", remote)
			original, other := t.TempDir(), t.TempDir()
			link := filepath.Join(filepath.Dir(cfg), "linked")
			if err := os.Symlink(original, link); err != nil {
				t.Fatal(err)
			}
			rewriteTestSource(t, cfg, "linked/domains.txt")
			_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
				if name == "retargeted" {
					if err := os.Remove(link); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(other, link); err != nil {
						t.Fatal(err)
					}
				}
				return runner, nil
			})
			if name == "stable" {
				if err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(filepath.Join(original, "domains.txt")); err != nil || string(got) != remote {
					t.Fatalf("bootstrapped source = %q, err = %v", got, err)
				}
				return
			}
			if ExitCode(err) != 1 || len(runner.writes) != 0 {
				t.Errorf("exit = %d, writes = %v, err = %v", ExitCode(err), runner.writes, err)
			}
			for _, parent := range []string{original, other} {
				if _, err := os.Stat(filepath.Join(parent, "domains.txt")); !os.IsNotExist(err) {
					t.Errorf("source must remain absent in %q, got %v", parent, err)
				}
			}
		})
	}
}

func TestSyncSourceParentReplaced(t *testing.T) {
	cfg, runner := setup(t, "", "b.com\n")
	parent := filepath.Join(filepath.Dir(cfg), "source")
	oldParent := parent + "-old"
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	rewriteTestSource(t, cfg, "source/domains.txt")
	_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
		if err := os.Rename(parent, oldParent); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		return runner, nil
	})
	if ExitCode(err) != 1 || len(runner.writes) != 0 {
		t.Errorf("exit = %d, writes = %v, err = %v", ExitCode(err), runner.writes, err)
	}
	for _, dir := range []string{parent, oldParent} {
		if _, err := os.Stat(filepath.Join(dir, "domains.txt")); !os.IsNotExist(err) {
			t.Errorf("source must remain absent in %q, got %v", dir, err)
		}
	}
}

func TestSyncSourceModeChanged(t *testing.T) {
	for _, when := range []string{"remote read", "remote write"} {
		t.Run(when, func(t *testing.T) {
			const original = "a.com\n"
			const remote = "b.com\n"
			cfg, runner := setup(t, original, remote)
			path := filepath.Join(filepath.Dir(cfg), "domains.txt")
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			restricted := os.FileMode(0o600)
			if runtime.GOOS == "windows" {
				restricted = 0o444
			}
			restrict := func() {
				if err := os.Chmod(path, restricted); err != nil {
					t.Fatal(err)
				}
			}
			editor := &editingRunner{fakeRunner: runner}
			wantWrites := 0
			if when == "remote write" {
				editor.afterWrite = restrict
				wantWrites = 1
			} else {
				editor.afterRead = restrict
			}
			_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) {
				return editor, nil
			})
			if ExitCode(err) != 1 || len(runner.writes) != wantWrites {
				t.Errorf("exit = %d, writes = %v, want %d writes, err = %v", ExitCode(err), runner.writes, wantWrites, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != original {
				t.Errorf("local content = %q, err = %v; want %q", got, err, original)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != restricted {
				t.Errorf("local mode = %04o, want %04o", got, restricted)
			}
		})
	}
}

func TestSyncConflicts(t *testing.T) {
	for _, tc := range []string{"edit", "create", "delete", "remote", "after write"} {
		t.Run(tc, func(t *testing.T) {
			cfg, f := setupOne(t, "a.com\n", "b.com\n")
			p := filepath.Join(filepath.Dir(cfg), "domains.txt")
			remove := func() {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
			}
			r := &editingRunner{fakeRunner: f}
			edit := func() { writeTestFile(t, p, "edited.com\n") }
			switch tc {
			case "edit":
				r.afterRead = edit
			case "create":
				remove()
				r.afterRead = func() { writeTestFile(t, p, "") }
			case "delete":
				r.afterRead = remove
			case "remote":
				r.afterRead = func() { f.files["/remote/domains.txt"] = []byte("edited.com\n") }
			case "after write":
				r.afterWrite = edit
			}
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) { return r, nil })
			partial := tc == "after write"
			if err == nil || rep.Changed != partial || (len(f.writes) > 0) != partial || (len(f.commands) > 0) != partial {
				t.Fatalf("err=%v writes=%v commands=%v", err, f.writes, f.commands)
			}
			if (partial || tc == "edit") && string(mustRead(t, p)) != "edited.com\n" {
				t.Fatal("edit lost")
			}
		})
	}
}
