package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
)

const (
	transportFirst  = "/remote/first.txt"
	transportSecond = "/remote/second.txt"
	transportThird  = "/remote/third.txt"
)

type transportRunner struct {
	*fakeRunner
	drop, target string
	cancel       context.CancelFunc
	resolveErr   map[string]error
	resolved     []string
	dropped      bool
	closed       int
}

func (r *transportRunner) failure(operation, path string) error {
	if r.dropped {
		return io.EOF
	}
	if operation != r.drop || path != r.target {
		return nil
	}
	r.dropped = true
	if r.cancel != nil {
		r.cancel()
		return context.Canceled
	}
	return fmt.Errorf("%s: %w", operation, context.DeadlineExceeded)
}

func (r *transportRunner) ResolvePath(ctx context.Context, path string, backup bool) (string, error) {
	r.resolved = append(r.resolved, path)
	if err := r.failure("resolve", path); err != nil {
		return "", err
	}
	if err := r.resolveErr[path]; err != nil {
		return "", err
	}
	return r.fakeRunner.ResolvePath(ctx, path, backup)
}

func (r *transportRunner) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if err := r.failure("read", path); err != nil {
		return nil, err
	}
	return r.fakeRunner.ReadFile(ctx, path)
}

func (r *transportRunner) WriteFileAtomic(ctx context.Context, path string, b []byte, opts sshclient.WriteOptions) (sshclient.WriteResult, error) {
	if r.dropped {
		return sshclient.WriteResult{}, io.EOF
	}
	result, err := r.fakeRunner.WriteFileAtomic(ctx, path, b, opts)
	if err != nil {
		return result, err
	}
	if err := r.failure("upload", path); err != nil {
		return sshclient.WriteResult{Unverified: true}, err
	}
	return result, nil
}

func (r *transportRunner) Run(ctx context.Context, cmd string, timeout time.Duration) (sshclient.CommandResult, error) {
	if r.dropped {
		return sshclient.CommandResult{}, io.EOF
	}
	result, err := r.fakeRunner.Run(ctx, cmd, timeout)
	if err != nil {
		return result, err
	}
	return result, r.failure("command", cmd)
}

func (r *transportRunner) Close() error {
	r.closed++
	return nil
}

func transportSpecs() []pairSpec {
	return []pairSpec{
		{source: "first.txt", local: "a.example\n", target: transportFirst},
		{source: "second.txt", local: "b.example\n", target: transportSecond},
		{source: "third.txt", local: "c.example\n", target: transportThird},
	}
}

func transportDial(t *testing.T, runners ...Runner) func(context.Context, config.Server) (Runner, error) {
	t.Helper()
	return func(_ context.Context, _ config.Server) (Runner, error) {
		if len(runners) == 0 {
			t.Fatal("unexpected dial")
		}
		r, rest := runners[0], runners[1:]
		runners = rest
		if r == nil {
			return nil, errors.New("reconnect refused")
		}
		return r, nil
	}
}

func TestSyncTransportRecovery(t *testing.T) {
	for _, operation := range []string{"resolve", "read", "upload"} {
		t.Run(operation, func(t *testing.T) {
			cfg, runners := setupServer(t, "router", transportSpecs()[:2])
			shared := runners["router"]
			first := &transportRunner{fakeRunner: shared, drop: operation, target: transportFirst}
			fresh := &transportRunner{fakeRunner: shared}
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, transportDial(t, first, fresh))
			failed, other := fileResult(t, rep, 0, 0), fileResult(t, rep, 0, 1)
			if ExitCode(err) != 3 || failed.Error == nil || !other.OK || other.Router == nil || !other.Router.Written {
				t.Fatalf("err=%v, failed=%+v, independent=%+v", err, failed, other)
			}
			wantWrites := []string{transportSecond}
			if operation == "upload" {
				if failed.Changed || failed.Router == nil || !failed.Router.Unverified || failed.Router.Written {
					t.Fatalf("ambiguous write claimed as confirmed: %+v", failed)
				}
				wantWrites = []string{transportFirst, transportSecond}
			}
			if !slices.Equal(shared.writes, wantWrites) || len(shared.commands) != 1 || first.closed != 1 || fresh.closed != 1 {
				t.Fatalf("writes=%v, commands=%v, closes=(%d, %d)", shared.writes, shared.commands, first.closed, fresh.closed)
			}
			wantPaths := []string{transportFirst, transportFirst + ".domsync.bak", transportSecond, transportSecond + ".domsync.bak"}
			if !slices.Equal(fresh.resolved, wantPaths) {
				t.Fatalf("revalidated paths = %v, want %v", fresh.resolved, wantPaths)
			}
		})
	}
}

func TestSyncTransportKeepsConfirmedWriteWhenLastUploadIsUncertain(t *testing.T) {
	cfg, runners := setupServer(t, "router", transportSpecs()[:2])
	shared := runners["router"]
	first := &transportRunner{fakeRunner: shared, drop: "upload", target: transportSecond}
	fresh := &transportRunner{fakeRunner: shared}
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, transportDial(t, first, fresh))
	if ExitCode(err) != 3 || !rep.Changed || len(rep.Servers[0].Commands) != 1 || rep.Servers[0].Commands[0].Error != "" || len(shared.commands) != 1 {
		t.Fatalf("err=%v, server=%+v, executed=%v", err, rep.Servers[0], shared.commands)
	}
	if !slices.Equal(shared.writes, []string{transportFirst, transportSecond}) || first.closed != 1 || fresh.closed != 1 {
		t.Fatalf("writes=%v, closes=(%d, %d)", shared.writes, first.closed, fresh.closed)
	}
}

func TestSyncTransportReportsInterruptedSharedPath(t *testing.T) {
	files := transportSpecs()
	cfg, runners := setupServers(t, []serverSpec{{name: "router", files: files[:1]}, {name: "other", files: files[1:2]}})
	contents, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, cfg, strings.Replace(string(contents), "host: other.example", "host: router.example", 1))
	first := &transportRunner{fakeRunner: runners["router"], drop: "resolve", target: transportSecond}
	fresh := &transportRunner{fakeRunner: runners["router"]}
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, transportDial(t, first, fresh, runners["other"]))
	server := rep.Servers[0]
	if ExitCode(err) != 3 || !errors.Is(err, context.DeadlineExceeded) || server.OK || server.Error == nil || server.Error.Code != 3 || !strings.Contains(server.Error.Message, transportSecond) {
		t.Fatalf("err=%v, server=%+v", err, server)
	}
	if !fileResult(t, rep, 0, 0).OK || !fileResult(t, rep, 1, 0).OK {
		t.Fatalf("recovered pairs did not succeed: %+v", rep.Servers)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if !strings.Contains(human.String(), transportFirst) || !strings.Contains(human.String(), server.Error.Message) {
		t.Fatalf("human output hides the recovered file or server error: %s", &human)
	}
}

func TestSyncTransportReportsBlockedPostWrite(t *testing.T) {
	for _, reason := range []string{"reconnect refused", "permission denied"} {
		t.Run(reason, func(t *testing.T) {
			cfg, runners := setupServer(t, "router", transportSpecs()[:2])
			logPath := filepath.Join(t.TempDir(), "sync.log")
			withLogging(t, cfg, logPath)
			shared := runners["router"]
			first := &transportRunner{fakeRunner: shared, drop: "upload", target: transportSecond}
			var replacement Runner
			if reason == "permission denied" {
				replacement = &transportRunner{fakeRunner: shared, resolveErr: map[string]error{transportFirst: errors.New(reason)}}
			}
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, transportDial(t, first, replacement))
			server := rep.Servers[0]
			if ExitCode(err) != 3 || !errors.Is(err, context.DeadlineExceeded) || !server.Changed || len(shared.commands) != 0 {
				t.Fatalf("err=%v, server=%+v, executed=%v", err, server, shared.commands)
			}
			if len(server.Commands) != 1 || !server.Commands[0].Skipped || !strings.Contains(server.Commands[0].Error, reason) {
				t.Fatalf("blocked command not reported: %+v", server.Commands)
			}
			var human bytes.Buffer
			report.Human(&human, rep)
			if !strings.Contains(human.String(), reason) || strings.Contains(human.String(), "dry-run") {
				t.Fatalf("wrong reason for skipped command: %s", &human)
			}
			contents, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(strings.Fields(string(contents)), "commands=0") {
				t.Fatalf("skipped command counted in log: %s", contents)
			}
		})
	}
}

func TestSyncTransportDoesNotReplayCommand(t *testing.T) {
	cfg, runners := setupServer(t, "router", transportSpecs()[:1])
	shared := runners["router"]
	first := &transportRunner{fakeRunner: shared, drop: "command", target: "/etc/init.d/openclash restart"}
	var dials int
	dial := func(context.Context, config.Server) (Runner, error) {
		dials++
		return first, nil
	}
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, dial)
	if ExitCode(err) != 5 || !rep.Changed || len(shared.commands) != 1 || dials != 1 || first.closed != 1 {
		t.Fatalf("err=%v, server=%+v, executed=%v, dials=%d, closes=%d", err, rep.Servers[0], shared.commands, dials, first.closed)
	}
}

func TestSyncTransportCancellationStopsOtherServers(t *testing.T) {
	files := transportSpecs()
	cfg, runners := setupServers(t, []serverSpec{{name: "first", files: files[:2]}, {name: "other", files: files[2:]}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := &transportRunner{fakeRunner: runners["first"], drop: "read", target: transportFirst, cancel: cancel}
	other := &transportRunner{fakeRunner: runners["other"]}
	rep, err := Sync(ctx, SyncOptions{ConfigPath: cfg}, transportDial(t, first, other))
	if ExitCode(err) != 3 || !errors.Is(err, context.Canceled) || rep.Changed || len(first.commands) != 0 || first.closed != 1 || len(other.resolved) != 0 || other.closed != 0 {
		t.Fatalf("err=%v, changed=%v, commands=%v, other paths=%v, closes=(%d, %d)", err, rep.Changed, first.commands, other.resolved, first.closed, other.closed)
	}
}

type cancelingUploadRunner struct {
	*fakeRunner
	cancel context.CancelFunc
}

func (r cancelingUploadRunner) WriteFileAtomic(ctx context.Context, path string, b []byte, opts sshclient.WriteOptions) (sshclient.WriteResult, error) {
	result, err := r.fakeRunner.WriteFileAtomic(ctx, path, b, opts)
	if err == nil && opts.Backup {
		result.BackupPath = path + opts.BackupSuffix
	}
	r.cancel()
	return result, err
}

func TestSyncCancellationBeforeLocalCommit(t *testing.T) {
	const local = "a.example\n"
	cfg, runner := setupOne(t, local, "+.b.example\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rep, err := Sync(ctx, SyncOptions{ConfigPath: cfg}, transportDial(t, cancelingUploadRunner{runner, cancel}))
	file := onlyFile(t, rep)
	if ExitCode(err) != 3 || !errors.Is(err, context.Canceled) || !file.Changed || !file.Router.Written || file.Local.Written || len(runner.commands) != 0 {
		t.Fatalf("err=%v, file=%+v, commands=%v", err, file, runner.commands)
	}
	if got := file.Router.Backup; got != "/remote/domains.txt.domsync.bak" {
		t.Fatalf("confirmed router backup = %q", got)
	}
	contents, err := os.ReadFile(file.Source)
	if err != nil || string(contents) != local {
		t.Fatalf("local = %q, err=%v", contents, err)
	}
}

func TestSyncTransportBlocksRemainingPairs(t *testing.T) {
	for _, failure := range []string{"reconnect", "shared path", "second drop"} {
		t.Run(failure, func(t *testing.T) {
			cfg, runners := setupServer(t, "router", transportSpecs())
			shared := runners["router"]
			first := &transportRunner{fakeRunner: shared, drop: "read", target: transportFirst}
			fresh := &transportRunner{fakeRunner: shared}
			var replacement Runner = fresh
			switch failure {
			case "reconnect":
				replacement = nil
			case "shared path":
				fresh.resolveErr = map[string]error{transportFirst + ".domsync.bak": errors.New("permission denied")}
			case "second drop":
				fresh.drop, fresh.target = "read", transportSecond
			}
			dial := transportDial(t, first, replacement)
			var dials int
			rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(ctx context.Context, srv config.Server) (Runner, error) {
				dials++
				return dial(ctx, srv)
			})
			third := fileResult(t, rep, 0, 2)
			if ExitCode(err) != 3 || third.Error == nil || third.Error.Code != 3 || dials != 2 || len(shared.writes) != 0 || len(shared.commands) != 0 {
				t.Fatalf("err=%v, third=%+v, dials=%d, writes=%v, commands=%v", err, third, dials, shared.writes, shared.commands)
			}
			if first.closed != 1 || (replacement != nil && fresh.closed != 1) {
				t.Fatalf("closes=(%d, %d)", first.closed, fresh.closed)
			}
		})
	}
}
