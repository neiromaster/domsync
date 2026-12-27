package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
)

func TestSyncWritesAndReports(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n+.new.com\n", "+.a.com\n")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Changed || len(f.writes) != 1 {
		t.Fatalf("report=%+v writes=%v", rep, f.writes)
	}
	if got := string(f.files["/remote/domains.txt"]); got != "# [media]\n+.a.com\n+.new.com\n" {
		t.Fatalf("remote = %q", got)
	}
	file := onlyFile(t, rep)
	if !strings.Contains(file.Router.Added[0], "+.new.com") {
		t.Fatalf("router added = %v", file.Router.Added)
	}
	if !file.OK || !file.Changed || !rep.Servers[0].OK || rep.Total != 2 {
		t.Fatalf("file = %+v server = %+v", file, rep.Servers[0])
	}
}

func TestSyncDryRunDoesNotWrite(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "")
	if _, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath, DryRun: true}, func(context.Context, config.Server) (Runner, error) { return f, nil }); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 0 || len(f.commands) != 0 {
		t.Fatalf("writes=%v commands=%v", f.writes, f.commands)
	}
}

func TestSyncStrictEscalatesWarning(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n-+.gone.com\n+.a.com\n", "")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath, Strict: true}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || !strings.Contains(err.Error(), "not found") || ExitCode(err) != 2 {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	if file := onlyFile(t, rep); file.OK || file.Error == nil || file.Error.Code != 2 {
		t.Fatalf("file = %+v", file)
	}
	if len(f.writes) != 0 {
		t.Fatalf("strict failure still wrote: %v", f.writes)
	}
}

func TestSyncWriteFailureDoesNotClaimWrite(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.new.com\n", "")
	f.writeErr = errors.New("connection lost")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || ExitCode(err) != 3 || rep == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("error = %v (code %d), report=%+v", err, ExitCode(err), rep)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if strings.Contains(human.String(), ", записан") {
		t.Fatalf("human claims a write: %q", human.String())
	}
	if !strings.Contains(human.String(), "роутер: +1 −0") {
		t.Fatalf("human = %q", human.String())
	}
}

func TestSyncSuccessRendersWritten(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.new.com\n", "")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if !strings.Contains(human.String(), "роутер: +1 −0, записан") {
		t.Fatalf("human = %q", human.String())
	}
}

func TestSyncCreatesMissingLocalFileFromRouter(t *testing.T) {
	cfgPath, f := setupOne(t, "", "+.b.com\n+.a.com\n")
	localPath := filepath.Join(filepath.Dir(cfgPath), "domains.txt")
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "+.a.com\n+.b.com\n" {
		t.Fatalf("local = %q", got)
	}
	file := onlyFile(t, rep)
	if !file.Local.Written || !reflect.DeepEqual(file.Local.Added, []string{"+.a.com", "+.b.com"}) || rep.Total != 2 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestSyncEmptyLocalAndRouterIsANoop(t *testing.T) {
	cfgPath, f := setupOne(t, "", "")
	localPath := filepath.Join(filepath.Dir(cfgPath), "domains.txt")
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	if rep.Changed || len(f.writes) != 0 || len(f.commands) != 0 {
		t.Fatalf("report=%+v writes=%v commands=%v", rep, f.writes, f.commands)
	}
	if _, err := os.Stat(localPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("local file was created in an empty initial state: %v", err)
	}
}

func TestSyncLocalOnlyRewriteDoesNotRenderWritten(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.b.com\n+.a.com\n", "# [media]\n+.a.com\n+.b.com\n")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	file := onlyFile(t, rep)
	if file.Router.Changed || file.Router.Written || !file.Local.Changed || !file.Local.Written {
		t.Fatalf("file = %+v", file)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if strings.Contains(human.String(), ", записан") {
		t.Fatalf("human claims a write: %q", human.String())
	}
	if !strings.Contains(human.String(), "локально: +0 −0") {
		t.Fatalf("human = %q", human.String())
	}
}

func TestSyncRefusesWhenAnotherRunHoldsTheConfigLock(t *testing.T) {
	cfgPath, _ := setupOne(t, "[media]\n+.a.com\n", "# [media]\n+.a.com\n")
	held, err := acquireRunLock(config.LockPath(cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.release() }()
	_, err = Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, dialNever(t))
	if err == nil || ExitCode(err) != 1 {
		t.Fatalf("code=%d err=%v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "another domsync run is in progress") {
		t.Fatalf("err=%v", err)
	}
}

func TestSyncReleasesTheLock(t *testing.T) {
	cfgPath, f := setupOne(t, "+.a.com\n", "")
	for i := range 2 {
		if _, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil }); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
}

func TestSyncContinuesAfterOneServerFailsToDial(t *testing.T) {
	cfgPath, runners := setupServers(t, []serverSpec{
		{name: "dead", files: []pairSpec{{source: "dead.txt", local: "[media]\n+.a.com\n", target: "/dead/domains.txt"}}},
		{name: "live", files: []pairSpec{{source: "live.txt", local: "[media]\n+.a.com\n", target: "/live/domains.txt"}}},
	})
	dial := func(_ context.Context, srv config.Server) (Runner, error) {
		if srv.Name == "dead" {
			return nil, errors.New("dial tcp 10.0.0.1:22: connection refused")
		}
		return runners[srv.Name], nil
	}
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dial)
	if err == nil || ExitCode(err) != 3 || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	if len(rep.Servers) != 2 {
		t.Fatalf("servers = %+v", rep.Servers)
	}
	dead := rep.Servers[0]
	if dead.Name != "dead" || dead.OK || dead.Skipped || len(dead.Files) != 0 || dead.Error == nil || dead.Error.Code != 3 || dead.SkippedPairs != 1 {
		t.Fatalf("dead = %+v", dead)
	}
	live := rep.Servers[1]
	if live.Name != "live" || !live.OK || !live.Changed || len(live.Files) != 1 || len(live.Commands) != 1 {
		t.Fatalf("live = %+v", live)
	}
	if got := string(runners["live"].files["/live/domains.txt"]); got != "# [media]\n+.a.com\n" {
		t.Fatalf("live remote = %q", got)
	}
	if rep.OK || !rep.Changed || rep.Total != 1 || rep.Sections != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestSyncContinuesAfterOnePairFails(t *testing.T) {
	cfgPath, runners := setupServer(t, "router", []pairSpec{
		{source: "one.txt", local: "[media]\n+.a.com\n", target: "/srv/one.txt", remote: "+.a.com # inline\n"},
		{source: "two.txt", local: "[media]\n+.b.com\n", target: "/srv/two.txt"},
	})
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dialRunners(t, runners))
	if err == nil || ExitCode(err) != 2 {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	server := rep.Servers[0]
	if server.OK || len(server.Files) != 2 || server.SkippedPairs != 0 {
		t.Fatalf("server = %+v", server)
	}
	broken := fileResult(t, rep, 0, 0)
	if broken.OK || broken.Error == nil || broken.Error.Code != 2 {
		t.Fatalf("broken = %+v", broken)
	}
	healthy := fileResult(t, rep, 0, 1)
	if !healthy.OK || !healthy.Changed || healthy.Error != nil {
		t.Fatalf("healthy = %+v", healthy)
	}
	if got := string(runners["router"].files["/srv/two.txt"]); got != "# [media]\n+.b.com\n" {
		t.Fatalf("second remote = %q", got)
	}
	if writes := runners["router"].writes; !reflect.DeepEqual(writes, []string{"/srv/two.txt"}) {
		t.Fatalf("writes = %v", writes)
	}
}

func TestSyncStrictFailureIsScopedToThePair(t *testing.T) {
	cfgPath, runners := setupServer(t, "router", []pairSpec{
		{source: "one.txt", local: "[media]\n-+.gone.com\n+.a.com\n", target: "/srv/one.txt"},
		{source: "two.txt", local: "[media]\n+.b.com\n", target: "/srv/two.txt"},
	})
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath, Strict: true}, dialRunners(t, runners))
	if err == nil || ExitCode(err) != 2 || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	broken := fileResult(t, rep, 0, 0)
	if broken.OK || broken.Error == nil || broken.Error.Code != 2 {
		t.Fatalf("broken = %+v", broken)
	}
	healthy := fileResult(t, rep, 0, 1)
	if !healthy.OK || !healthy.Changed {
		t.Fatalf("healthy = %+v", healthy)
	}
	if got := string(runners["router"].files["/srv/two.txt"]); got != "# [media]\n+.b.com\n" {
		t.Fatalf("second remote = %q", got)
	}
}

func TestSyncDisabledServerIsSkippedWithoutDialing(t *testing.T) {
	cfgPath, _ := setupServers(t, []serverSpec{{
		name:     "parked",
		disabled: true,
		files:    []pairSpec{{source: "parked.txt", local: "[media]\n+.a.com\n", target: "/parked/domains.txt"}},
	}})
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dialNever(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Servers) != 1 {
		t.Fatalf("servers = %+v", rep.Servers)
	}
	server := rep.Servers[0]
	if server.Name != "parked" || !server.OK || !server.Skipped || server.Files == nil || len(server.Files) != 0 || server.Error != nil {
		t.Fatalf("server = %+v", server)
	}
	if rep.Changed || !rep.OK || rep.Total != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestSyncReportsServerLevelErrorShape(t *testing.T) {
	cfgPath, _ := setupOne(t, "[media]\n+.a.com\n", "")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) {
		return nil, errors.New("dial tcp: connection refused")
	})
	if ExitCode(err) != 3 || rep == nil {
		t.Fatalf("error = %v (code %d), report = %+v", err, ExitCode(err), rep)
	}
	var buf bytes.Buffer
	if err := report.JSON(&buf, rep); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OK      bool `json:"ok"`
		Servers []struct {
			OK      bool              `json:"ok"`
			Skipped bool              `json:"skipped"`
			Files   []json.RawMessage `json:"files"`
			Error   *report.ErrorInfo `json:"error"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OK || len(doc.Servers) != 1 {
		t.Fatalf("doc = %+v in %s", doc, buf.String())
	}
	server := doc.Servers[0]
	if server.OK || server.Skipped || server.Files == nil || len(server.Files) != 0 {
		t.Fatalf("server = %+v in %s", server, buf.String())
	}
	if server.Error == nil || server.Error.Code != 3 || !strings.Contains(server.Error.Message, "connection refused") {
		t.Fatalf("server error = %+v in %s", server.Error, buf.String())
	}
}

func TestSyncExitCodeIsFirstFailureInOrder(t *testing.T) {
	cfgPath, runners := setupServer(t, "router", []pairSpec{
		{source: "one.txt", local: "[media]\n+.a.com\n", target: "/srv/one.txt", remote: "+.a.com # inline\n"},
		{source: "two.txt", local: "[media]\n+.b.com\n", target: "/srv/two.txt"},
	})
	runners["router"].readErrs["/srv/two.txt"] = errors.New("connection lost")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dialRunners(t, runners))
	if err == nil || ExitCode(err) != 2 {
		t.Fatalf("error = %v (code %d)", err, ExitCode(err))
	}
	if !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("first error lost: %v", err)
	}
	later := fileResult(t, rep, 0, 1)
	if later.OK || later.Error == nil || later.Error.Code != 3 {
		t.Fatalf("later = %+v", later)
	}
}

func TestValidateDuplicateRules(t *testing.T) {
	for _, data := range []string{"x.com\nX.com\n", "-x.com\n-x.com\n"} {
		cfg, _ := setupOne(t, data, "")
		r, err := validate(cfg)
		if err != nil || r.failureCode() != 2 {
			t.Fatalf("%q: %+v %v", data, r, err)
		}
	}
}
func TestOversizedSnapshotStopsBothWrites(t *testing.T) {
	local := "#" + strings.Repeat("x", maxLocalSize-10) + "\nx.com\n"
	cfg, f := setupOne(t, local, "remote.example\n")
	_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, dialRunners(t, map[string]*fakeRunner{"router": f}))
	if ExitCode(err) != 2 || len(f.writes) != 0 || len(f.commands) != 0 || string(mustRead(t, filepath.Join(filepath.Dir(cfg), "domains.txt"))) != local {
		t.Fatalf("oversized merge applied: %v", err)
	}
}

func TestDuplicateFailsBeforeRemoteRead(t *testing.T) {
	cfg, f := setupOne(t, "x.com\nX.com\n", "")
	f.readErrs["/remote/domains.txt"] = errors.New("remote failure")
	_, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, dialRunners(t, map[string]*fakeRunner{"router": f}))
	if ExitCode(err) != 2 {
		t.Fatalf("expected duplicate validation, got %v", err)
	}
}

type unverifiedRunner struct{ *fakeRunner }

func (r unverifiedRunner) WriteFileAtomic(context.Context, string, []byte, sshclient.WriteOptions) (sshclient.WriteResult, error) {
	return sshclient.WriteResult{Unverified: true, BackupPath: "/saved"}, sshclient.ErrVerify
}

func TestUnverifiedWritePreservesBackup(t *testing.T) {
	cfg, f := setupOne(t, "new.com\n", "old.com\n")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(context.Context, config.Server) (Runner, error) { return unverifiedRunner{f}, nil })
	delta := onlyFile(t, rep).Router
	if ExitCode(err) != 3 || rep.Changed || !delta.Unverified || delta.Written || delta.Backup != "/saved" || len(f.commands) != 0 {
		t.Fatalf("delta=%+v err=%v commands=%v", delta, err, f.commands)
	}
}
