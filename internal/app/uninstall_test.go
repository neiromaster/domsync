package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/update"
)

type uninstallEnv struct {
	commands
	binary string
	cache  string
	calls  []string
}

func newUninstallEnv(t *testing.T, kind update.InstallKind, goos string) *uninstallEnv {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := &uninstallEnv{
		commands: defaultCommands(),
		binary:   filepath.Join(dir, "domsync"),
		cache:    filepath.Join(dir, "cache", "domsync"),
	}
	if kind == update.InstallBrew {
		env.binary = filepath.Join(dir, "1.0", "domsync")
	}
	if kind == update.InstallNPM {
		env.binary = filepath.Join(dir, "@domsync", "domsync", "node_modules", "@domsync", "darwin-arm64", "domsync")
	}
	if kind == update.InstallNPM && goos == "windows" {
		env.binary += ".exe"
	}
	if err := os.MkdirAll(filepath.Dir(env.binary), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.binary, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOMSYNC_CONFIG", "")
	if err := os.WriteFile(filepath.Join(env.cache, "update.json"), []byte(`{"etag":"\"abc\"","tag":"v1.2.3"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	env.resolveExecutable = func() (string, error) { return env.binary, nil }
	env.detectInstall = func(string) update.InstallKind { return kind }
	env.userCacheDir = func() (string, error) { return env.cache, nil }
	env.isTerminal = func(io.Reader) bool { return true }
	env.currentGOOS = goos
	env.runExternal = func(_ context.Context, out, _ io.Writer, name string, args ...string) error {
		if args[0] == "root" || args[0] == "--caskroom" {
			_, err := io.WriteString(out, dir)
			return err
		}
		env.calls = append(env.calls, name+" "+strings.Join(args, " "))
		return nil
	}
	return env
}

func (e *uninstallEnv) exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestRunUninstallStandaloneRemovesBinaryAndCache(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if env.exists(env.binary) {
		t.Fatal("binary still exists")
	}
	if env.exists(env.cache) {
		t.Fatal("cache still exists")
	}
	if !strings.Contains(out.String(), env.binary) || !strings.Contains(out.String(), env.cache) {
		t.Fatalf("out=%q", out.String())
	}
}

func TestRunUninstallCancelsOnEnter(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{}}, strings.NewReader("\n"), &out, &errOut)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
	if !env.exists(env.binary) || !env.exists(env.cache) {
		t.Fatal("cancel removed files")
	}
	if !strings.Contains(errOut.String(), "[y/N]") {
		t.Fatalf("err=%q", errOut.String())
	}
}

func TestRunUninstallConfirmsOnYes(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{}}, strings.NewReader("y\n"), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if env.exists(env.binary) {
		t.Fatal("binary still exists")
	}
}

func TestRunUninstallRequiresYesWithoutTerminal(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	env.isTerminal = func(io.Reader) bool { return false }
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{}}, strings.NewReader(""), &out, &errOut)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
	if !env.exists(env.binary) {
		t.Fatal("binary removed without confirmation")
	}
	if !strings.Contains(errOut.String(), "--yes") {
		t.Fatalf("err=%q", errOut.String())
	}
}

func TestRunUninstallBrewRunsPackageManager(t *testing.T) {
	env := newUninstallEnv(t, update.InstallBrew, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	want := "brew uninstall --cask domsync"
	if len(env.calls) != 1 || env.calls[0] != want {
		t.Fatalf("calls=%v want [%q]", env.calls, want)
	}
	if env.exists(env.cache) {
		t.Fatal("cache still exists")
	}
	if !env.exists(env.binary) {
		t.Fatal("uninstall removed a file owned by brew")
	}
}

func TestRunUninstallNPMRunsPackageManager(t *testing.T) {
	env := newUninstallEnv(t, update.InstallNPM, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	want := "npm uninstall -g @domsync/domsync"
	if len(env.calls) != 1 || env.calls[0] != want {
		t.Fatalf("calls=%v want [%q]", env.calls, want)
	}
	if env.exists(env.cache) {
		t.Fatal("cache still exists")
	}
}

func TestRunUninstallNPMOnWindowsPrintsCommand(t *testing.T) {
	env := newUninstallEnv(t, update.InstallNPM, "windows")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 4 {
		t.Fatalf("code=%d", code)
	}
	if len(env.calls) != 0 {
		t.Fatalf("calls=%v, want none", env.calls)
	}
	if !strings.Contains(errOut.String(), "npm uninstall -g @domsync/domsync") {
		t.Fatalf("err=%q", errOut.String())
	}
	if env.exists(env.cache) {
		t.Fatal("cache still exists")
	}
}

func TestRunUninstallStopsWhenPackageManagerMissing(t *testing.T) {
	env := newUninstallEnv(t, update.InstallBrew, "darwin")
	env.runExternal = func(context.Context, io.Writer, io.Writer, string, ...string) error {
		return &exec.Error{Name: "brew", Err: exec.ErrNotFound}
	}
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 4 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if !env.exists(env.cache) || strings.Contains(errOut.String(), "brew uninstall") {
		t.Fatalf("ambiguous owner: %s", errOut.String())
	}
}

func TestRunUninstallDryRunKeepsEverything(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{DryRun: true, Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if !env.exists(env.binary) || !env.exists(env.cache) {
		t.Fatal("dry run removed files")
	}
	if !strings.Contains(out.String(), env.binary) {
		t.Fatalf("out=%q", out.String())
	}
}

func TestRunUninstallJSONSendsPackageManagerOutputToStderr(t *testing.T) {
	env := newUninstallEnv(t, update.InstallBrew, "darwin")
	var forwarded io.Writer
	orig := env.runExternal
	env.runExternal = func(_ context.Context, out, _ io.Writer, name string, args ...string) error {
		if args[0] == "--caskroom" {
			return orig(t.Context(), out, io.Discard, name, args...)
		}
		forwarded = out
		return nil
	}
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{JSON: true, Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if forwarded != &errOut {
		t.Fatal("package manager output would corrupt the JSON report")
	}
	assertUninstallRemoved(t, &out, filepath.Join(env.cache, "update.json"), env.cache)
}

func TestRunUninstallJSONReportsRemoved(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{JSON: true, Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	assertUninstallRemoved(t, &out, env.binary, filepath.Join(env.cache, "update.json"), env.cache)
}

func TestRunUninstallKeepsUnrelatedCacheFiles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dryRun bool
	}{
		{name: "uninstall"},
		{name: "preview", dryRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newUninstallEnv(t, update.InstallStandalone, "darwin")
			src := filepath.Join(env.cache, "domains.txt")
			cached := filepath.Join(env.cache, "update.json")
			if err := os.WriteFile(src, []byte("example.org\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			out := runUninstallJSON(t, env, tc.dryRun)
			if !env.exists(src) {
				t.Error("domain list was removed")
			}
			if env.exists(cached) != tc.dryRun || env.exists(env.binary) != tc.dryRun {
				t.Error("owned files did not match preview/uninstall mode")
			}
			assertUninstallRemoved(t, out, env.binary, cached)
		})
	}
}

func TestRunUninstallChecksUpdateJSONOwnership(t *testing.T) {
	const parked = `version: 2
servers:
  - name: parked
    enabled: false
    host: router.example
    user: root
    known_hosts: missing_known_hosts
    files:
      - source: cache/domsync/update.json
        target: /etc/domains.txt
`
	for _, tc := range []struct {
		name, data, config string
		remove             bool
	}{
		{name: "domain list", data: "[example]\nexample.org\n"},
		{name: "empty object", data: `{}`},
		{name: "noncanonical", data: `{"tag":"v1.2.3","etag":""}`},
		{name: "oversized", data: `{"etag":"` + strings.Repeat("x", 64<<10) + `","tag":"v1.2.3"}`},
		{name: "parked source", config: parked},
		{name: "invalid explicit config", config: "version: invalid\n"},
		{name: "owned cache", config: strings.Replace(parked, "cache/domsync/update.json", "domains.txt", 1), remove: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newUninstallEnv(t, update.InstallStandalone, "darwin")
			cached := filepath.Join(env.cache, "update.json")
			if tc.data != "" {
				writeTestFile(t, cached, tc.data)
			}
			want := string(mustRead(t, cached))
			configPath := ""
			if tc.config != "" {
				configPath = filepath.Join(filepath.Dir(env.binary), "custom.yaml")
				writeTestFile(t, configPath, tc.config)
			}
			wantRemoved := []string{env.binary}
			if tc.remove {
				wantRemoved = append(wantRemoved, cached, env.cache)
			}
			for _, dryRun := range []bool{true, false} {
				var out, stderr bytes.Buffer
				cli := CLI{Config: configPath, DryRun: dryRun, JSON: true, Uninstall: &UninstallCmd{Yes: true}}
				if code := env.runUninstall(t.Context(), cli, strings.NewReader(""), &out, &stderr); code != 0 {
					t.Fatalf("dry run %v: code=%d err=%q", dryRun, code, stderr.String())
				}
				assertUninstallRemoved(t, &out, wantRemoved...)
				if tc.remove && !dryRun {
					if env.exists(cached) || env.exists(env.cache) {
						t.Fatal("owned cache was not removed")
					}
				} else if got := string(mustRead(t, cached)); got != want {
					t.Fatalf("dry run %v: update.json contents changed", dryRun)
				}
			}
		})
	}
}

func TestRunUninstallKeepsCacheWhenDefaultConfigIsUnavailable(t *testing.T) {
	for _, kind := range []string{"loop", "dangling", "directory"} {
		t.Run(kind, func(t *testing.T) {
			env := newUninstallEnv(t, update.InstallStandalone, "darwin")
			t.Chdir(t.TempDir())
			const name = "domsync.yaml"
			if kind == "directory" {
				if err := os.Mkdir(name, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				target := name
				if kind == "dangling" {
					target = "missing.yaml"
				}
				if err := os.Symlink(target, name); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			cached := filepath.Join(env.cache, "update.json")
			before := mustRead(t, cached)
			for _, dryRun := range []bool{true, false} {
				var out, stderr bytes.Buffer
				cli := CLI{DryRun: dryRun, JSON: true, Uninstall: &UninstallCmd{Yes: true}}
				if code := env.runUninstall(t.Context(), cli, strings.NewReader(""), &out, &stderr); code != 0 {
					t.Fatalf("dry run %v: code=%d err=%q", dryRun, code, stderr.String())
				}
				assertUninstallRemoved(t, &out, env.binary)
				if !bytes.Equal(mustRead(t, cached), before) || env.exists(env.binary) != dryRun {
					t.Fatalf("unexpected uninstall result for dry run %v", dryRun)
				}
			}
		})
	}
}

func TestRunUninstallSkipsSymlinkedCache(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dryRun bool
	}{
		{name: "uninstall"},
		{name: "preview", dryRun: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newUninstallEnv(t, update.InstallStandalone, "darwin")
			target := filepath.Join(filepath.Dir(env.cache), "elsewhere")
			if err := os.Rename(env.cache, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, env.cache); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(target, "domains.txt")
			if err := os.WriteFile(src, []byte("example.org\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			out := runUninstallJSON(t, env, tc.dryRun)
			if !env.exists(env.cache) || !env.exists(src) || !env.exists(filepath.Join(target, "update.json")) {
				t.Error("uninstall touched the cache symlink or its target")
			}
			assertUninstallRemoved(t, out, env.binary)
		})
	}
}

func TestRunUninstallSkipsMissingCache(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	if err := os.Remove(filepath.Join(env.cache, "update.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(env.cache); err != nil {
		t.Fatal(err)
	}
	assertUninstallRemoved(t, runUninstallJSON(t, env, true), env.binary)
	assertUninstallRemoved(t, runUninstallJSON(t, env, false), env.binary)
}

func TestRunUninstallDoesNotReportMissingBinary(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	if err := os.Remove(env.binary); err != nil {
		t.Fatal(err)
	}
	assertUninstallRemoved(t, runUninstallJSON(t, env, false), filepath.Join(env.cache, "update.json"), env.cache)
}

func TestRunUninstallNPMOnWindowsPreviewsCacheOnly(t *testing.T) {
	env := newUninstallEnv(t, update.InstallNPM, "windows")
	assertUninstallRemoved(t, runUninstallJSON(t, env, true), filepath.Join(env.cache, "update.json"), env.cache)
}

func TestRunUninstallJSONReportsEmptyRemoved(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	if err := os.Remove(env.binary); err != nil {
		t.Fatal(err)
	}
	env.cache = filepath.Join(filepath.Dir(env.cache), "missing")
	out := runUninstallJSON(t, env, false)
	var rep report.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.Removed == nil || len(rep.Removed) != 0 {
		t.Fatalf("expected successful report with removed: []; got %s", out.String())
	}
}

func TestUninstallDirectoryRemovalPreservesReplacementFile(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	parent, err := os.OpenRoot(filepath.Dir(env.cache))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Close() })
	if err := os.Rename(env.cache, env.cache+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.cache, []byte("user data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeUninstallCacheDirectory(parent, filepath.Base(env.cache)); err == nil {
		t.Error("directory-only removal succeeded on a replacement file")
	}
	if data, err := os.ReadFile(env.cache); err != nil || string(data) != "user data" {
		t.Fatalf("replacement file changed: data=%q err=%v", data, err)
	}
}

func TestRunUninstallKeepsDirectoryNamedUpdateJSON(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	cached := filepath.Join(env.cache, "update.json")
	if err := os.Remove(cached); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cached, 0o700); err != nil {
		t.Fatal(err)
	}
	out := runUninstallJSON(t, env, false)
	if !env.exists(cached) {
		t.Error("uninstall removed an unrelated directory")
	}
	assertUninstallRemoved(t, out, env.binary)
}

func runUninstallJSON(t *testing.T, env *uninstallEnv, dryRun bool) *bytes.Buffer {
	t.Helper()
	var out, errOut bytes.Buffer
	code := env.runUninstall(t.Context(), CLI{DryRun: dryRun, JSON: true, Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	return &out
}

func assertUninstallRemoved(t *testing.T, out *bytes.Buffer, want ...string) {
	t.Helper()
	var rep report.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("json: %v (%q)", err, out.String())
	}
	if !rep.OK || !slices.Equal(rep.Removed, want) {
		t.Fatalf("ok=%v removed=%v want %v", rep.OK, rep.Removed, want)
	}
}

func TestRunDispatchesUninstall(t *testing.T) {
	env := newUninstallEnv(t, update.InstallStandalone, "darwin")
	var out, errOut bytes.Buffer
	code := env.run([]string{"uninstall", "--yes"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if env.exists(env.binary) {
		t.Fatal("binary still exists")
	}
}

func TestUninstallRejectsDifferentRoot(t *testing.T) {
	for _, osName := range []string{"darwin", "windows"} {
		env := newUninstallEnv(t, update.InstallNPM, osName)
		env.binary = filepath.Join(t.TempDir(), "node_modules", "@domsync", "darwin-arm64", "domsync")
		var out, stderr bytes.Buffer
		code := env.runUninstall(t.Context(), CLI{Uninstall: &UninstallCmd{Yes: true}}, strings.NewReader(""), &out, &stderr)
		if code != 4 || len(env.calls) > 0 || !env.exists(env.cache) {
			t.Fatalf("code=%d calls=%v", code, env.calls)
		}
	}
}
