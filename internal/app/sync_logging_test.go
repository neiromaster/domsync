package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
)

func withLogging(t *testing.T, cfgPath, logPath string) {
	t.Helper()
	body, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, []byte("logging:\n  file: "+logPath+"\n")...)
	if err := os.WriteFile(cfgPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSyncWritesLog(t *testing.T) {
	dir := t.TempDir()
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "# [other]\n.b.com\n")
	logPath := filepath.Join(dir, "domsync.log")
	withLogging(t, cfgPath, logPath)
	if _, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil }); err != nil {
		t.Fatal(err)
	}
	logged, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ok=true", "changed=true", "router_added=1", "local_added=1", "servers=router=ok"} {
		if !strings.Contains(string(logged), want) {
			t.Fatalf("log = %q, want %q", logged, want)
		}
	}
}

func TestSyncLogsFailuresAndKeepsTheFirstExitCode(t *testing.T) {
	dir := t.TempDir()
	cfgPath, runners := setupServers(t, []serverSpec{
		{name: "dead", files: []pairSpec{{source: "dead.txt", local: "[media]\n+.a.com\n", target: "/dead/domains.txt"}}},
		{name: "bad", files: []pairSpec{{source: "bad.txt", local: "not a valid line\n", target: "/bad/domains.txt"}}},
	})
	logPath := filepath.Join(dir, "domsync.log")
	withLogging(t, cfgPath, logPath)
	dial := func(_ context.Context, srv config.Server) (Runner, error) {
		if srv.Name == "dead" {
			return nil, errors.New("dial tcp: connection refused")
		}
		return runners[srv.Name], nil
	}
	_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dial)
	if ExitCode(err) != 3 {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	logged, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, want := range []string{"ok=false", "servers=dead=fail,bad=fail"} {
		if !strings.Contains(string(logged), want) {
			t.Fatalf("log = %q, want %q", logged, want)
		}
	}
}

func TestSyncLogFailureWarnsAlongsidePairFailure(t *testing.T) {
	dir := t.TempDir()
	cfgPath, f := setupOne(t, "not a valid line\n", "")
	logDir := filepath.Join(dir, "logs")
	if err := os.Mkdir(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	withLogging(t, cfgPath, logDir)
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || ExitCode(err) != 2 {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	if rep.OK {
		t.Fatalf("report OK = true: %+v", rep)
	}
	if len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "не удалось записать журнал") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
}

func TestSyncDryRunWritesNothingAndRunsNoCommands(t *testing.T) {
	dir := t.TempDir()
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "# [other]\n+.b.com\n")
	logPath := filepath.Join(dir, "domsync.log")
	withLogging(t, cfgPath, logPath)
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath, DryRun: true}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	file := onlyFile(t, rep)
	if !rep.DryRun || !rep.Changed || !file.Changed || !file.Router.Changed || !file.Local.Changed {
		t.Fatalf("report = %+v file = %+v", rep, file)
	}
	if !file.Router.Skipped || !file.Local.Skipped || file.Router.Written || file.Local.Written {
		t.Fatalf("deltas = %+v / %+v", file.Router, file.Local)
	}
	if len(f.writes) != 0 || len(f.commands) != 0 {
		t.Fatalf("writes=%v commands=%v", f.writes, f.commands)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dry run wrote a log line: %v", err)
	}
}
