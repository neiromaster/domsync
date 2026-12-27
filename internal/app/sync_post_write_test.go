package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
)

func TestSyncNoChangesSkipsWriteAndCommand(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "# [media]\n+.a.com\n")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	if rep.Changed || len(f.writes) != 0 || len(f.commands) != 0 {
		t.Fatalf("report=%+v writes=%v commands=%v", rep, f.writes, f.commands)
	}
}

func TestSyncCommandFailure(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "")
	f.cmdErr = errors.New("exit 1")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || ExitCode(err) != 5 {
		t.Fatalf("error = %v, report=%+v", err, rep)
	}
	server := rep.Servers[0]
	if server.OK || server.Error != nil {
		t.Fatalf("server = %+v", server)
	}
	if len(server.Commands) != 1 || server.Commands[0].Error == "" {
		t.Fatalf("commands = %+v", server.Commands)
	}
}

func TestSyncTransportCommandFailureReported(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "")
	f.cmdErr = errors.New("connection lost")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || ExitCode(err) != 5 || rep == nil {
		t.Fatalf("error = %v, report=%+v", err, rep)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if !strings.Contains(human.String(), "ошибка: connection lost") || strings.Contains(human.String(), " — ok") {
		t.Fatalf("human = %q", human.String())
	}
	var jsonBuf bytes.Buffer
	if err := report.JSON(&jsonBuf, rep); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers []struct {
			Commands []report.Command `json:"commands"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(jsonBuf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Servers) != 1 || len(doc.Servers[0].Commands) != 1 || doc.Servers[0].Commands[0].Error != "connection lost" {
		t.Fatalf("servers = %+v in %s", doc.Servers, jsonBuf.String())
	}
}

func TestSyncCommandFailureStillRendersWritten(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.a.com\n", "")
	f.cmdErr = errors.New("exit 1")
	rep, err := Sync(context.Background(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err == nil || ExitCode(err) != 5 || rep == nil {
		t.Fatalf("error = %v (code %d), report=%+v", err, ExitCode(err), rep)
	}
	var human bytes.Buffer
	report.Human(&human, rep)
	if !strings.Contains(human.String(), "роутер: +1 −0, записан") {
		t.Fatalf("human = %q", human.String())
	}
}

func TestSyncPostWriteRunsWhenOnlyLocalChanged(t *testing.T) {
	cfgPath, f := setupOne(t, "[media]\n+.b.com\n+.a.com\n", "# [media]\n+.a.com\n+.b.com\n")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, func(context.Context, config.Server) (Runner, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	file := onlyFile(t, rep)
	if file.Router.Changed || !file.Local.Changed || !file.Changed {
		t.Fatalf("file = %+v", file)
	}
	if len(f.commands) != 1 || len(rep.Servers[0].Commands) != 1 {
		t.Fatalf("commands = %v, report = %+v", f.commands, rep.Servers[0].Commands)
	}
}

func TestSyncPostWriteNeverAndAlways(t *testing.T) {
	t.Run("never", func(t *testing.T) {
		cfgPath, runners := setupServers(t, []serverSpec{{
			name:    "router",
			postRun: "never",
			files:   []pairSpec{{source: "domains.txt", local: "[media]\n+.a.com\n", target: "/remote/domains.txt"}},
		}})
		f := runners["router"]
		rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dialRunners(t, runners))
		if err != nil {
			t.Fatal(err)
		}
		if len(f.writes) != 1 || len(f.commands) != 0 || len(rep.Servers[0].Commands) != 0 {
			t.Fatalf("writes=%v commands=%v report=%+v", f.writes, f.commands, rep.Servers[0].Commands)
		}
	})
	t.Run("always", func(t *testing.T) {
		cfgPath, runners := setupServers(t, []serverSpec{{
			name:    "router",
			postRun: "always",
			files:   []pairSpec{{source: "domains.txt", local: "[media]\n+.a.com\n", target: "/remote/domains.txt", remote: "# [media]\n+.a.com\n"}},
		}})
		f := runners["router"]
		rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfgPath}, dialRunners(t, runners))
		if err != nil {
			t.Fatal(err)
		}
		if rep.Changed || len(f.commands) != 1 || len(rep.Servers[0].Commands) != 1 {
			t.Fatalf("changed=%v commands=%v report=%+v", rep.Changed, f.commands, rep.Servers[0].Commands)
		}
	})
}

func TestWriteFailureSkipsOnChange(t *testing.T) {
	cfg, f := setupOne(t, "a.com\n", "b.com\n")
	f.writeErr = errors.New("write refused")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, dialRunners(t, map[string]*fakeRunner{"router": f}))
	if ExitCode(err) != 3 || rep.Changed || len(f.commands) > 0 || sumDeltas(rep).routerAdded != 0 {
		t.Fatalf("err=%v log=%s", err, logLine(rep))
	}
}
