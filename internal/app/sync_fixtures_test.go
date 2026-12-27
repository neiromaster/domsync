package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
)

type fakeRunner struct {
	files    map[string][]byte
	readErrs map[string]error
	writes   []string
	commands []string
	writeErr error
	cmdErr   error
}

func (f *fakeRunner) ResolvePath(_ context.Context, p string, _ bool) (string, error) { return p, nil }
func (f *fakeRunner) ReadFile(_ context.Context, p string) ([]byte, error) {
	if err, ok := f.readErrs[p]; ok {
		return nil, err
	}
	if b, ok := f.files[p]; ok {
		return b, nil
	}
	return nil, sshclient.ErrNotExist
}
func (f *fakeRunner) WriteFileAtomic(_ context.Context, p string, data []byte, _ sshclient.WriteOptions) (sshclient.WriteResult, error) {
	if f.writeErr != nil {
		return sshclient.WriteResult{}, f.writeErr
	}
	f.files[p] = data
	f.writes = append(f.writes, p)
	return sshclient.WriteResult{}, nil
}
func (f *fakeRunner) Run(_ context.Context, cmd string, _ time.Duration) (sshclient.CommandResult, error) {
	f.commands = append(f.commands, cmd)
	return sshclient.CommandResult{ExitCode: 0}, f.cmdErr
}
func (f *fakeRunner) Close() error { return nil }

type pairSpec struct {
	source string
	local  string
	target string
	remote string
}

type serverSpec struct {
	name     string
	files    []pairSpec
	postRun  string
	disabled bool
}

func dialRunners(t *testing.T, runners map[string]*fakeRunner) func(context.Context, config.Server) (Runner, error) {
	t.Helper()
	return func(_ context.Context, srv config.Server) (Runner, error) {
		runner, ok := runners[srv.Name]
		if !ok {
			return nil, fmt.Errorf("no fake runner for server %q", srv.Name)
		}
		return runner, nil
	}
}

func dialNever(t *testing.T) func(context.Context, config.Server) (Runner, error) {
	t.Helper()
	return func(context.Context, config.Server) (Runner, error) {
		t.Fatal("dial was called for a server that must be skipped")
		return nil, nil
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupServers(t *testing.T, servers []serverSpec) (string, map[string]*fakeRunner) {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "key"), "x")
	writeTestFile(t, filepath.Join(dir, "known_hosts"), "x")
	runners := make(map[string]*fakeRunner, len(servers))
	var body strings.Builder
	body.WriteString("version: 2\nservers:\n")
	for _, server := range servers {
		runner := &fakeRunner{files: map[string][]byte{}, readErrs: map[string]error{}}
		runners[server.name] = runner
		fmt.Fprintf(&body, "  - name: %s\n    host: %s.example\n    user: u\n    ssh_key: ./key\n    known_hosts: ./known_hosts\n", server.name, server.name)
		if server.disabled {
			body.WriteString("    enabled: false\n")
		}
		body.WriteString("    post_write:\n")
		if server.postRun != "" {
			fmt.Fprintf(&body, "      run: %s\n", server.postRun)
		}
		body.WriteString("      commands:\n        - /etc/init.d/openclash restart\n")
		body.WriteString("    files:\n")
		for _, pair := range server.files {
			writeTestFile(t, filepath.Join(dir, pair.source), pair.local)
			fmt.Fprintf(&body, "      - source: ./%s\n        target: %s\n", pair.source, pair.target)
			runner.files[pair.target] = []byte(pair.remote)
		}
	}
	cfgPath := filepath.Join(dir, "domsync.yaml")
	writeTestFile(t, cfgPath, body.String())
	return cfgPath, runners
}

func setupServer(t *testing.T, name string, files []pairSpec) (string, map[string]*fakeRunner) {
	t.Helper()
	return setupServers(t, []serverSpec{{name: name, files: files}})
}

func setupOne(t *testing.T, local, remote string) (string, *fakeRunner) {
	t.Helper()
	cfgPath, runners := setupServer(t, "router", []pairSpec{{source: "domains.txt", local: local, target: "/remote/domains.txt", remote: remote}})
	return cfgPath, runners["router"]
}

func setup(t *testing.T, local, remote string) (string, *fakeRunner) {
	t.Helper()
	return setupOne(t, local, remote)
}

func fileResult(t *testing.T, rep *report.Report, server, file int) report.FileResult {
	t.Helper()
	if server >= len(rep.Servers) {
		t.Fatalf("no server %d in %+v", server, rep.Servers)
	}
	if file >= len(rep.Servers[server].Files) {
		t.Fatalf("no file %d on server %d in %+v", file, server, rep.Servers[server])
	}
	return rep.Servers[server].Files[file]
}

func onlyFile(t *testing.T, rep *report.Report) report.FileResult {
	t.Helper()
	if len(rep.Servers) != 1 || len(rep.Servers[0].Files) != 1 {
		t.Fatalf("want one server with one file, got %+v", rep.Servers)
	}
	return rep.Servers[0].Files[0]
}

type editingRunner struct {
	*fakeRunner
	afterRead, afterWrite func()
}

func (r *editingRunner) ReadFile(ctx context.Context, p string) ([]byte, error) {
	b, err := r.fakeRunner.ReadFile(ctx, p)
	if r.afterRead != nil {
		r.afterRead()
		r.afterRead = nil
	}
	return b, err
}
func (r *editingRunner) WriteFileAtomic(ctx context.Context, p string, b []byte, o sshclient.WriteOptions) (sshclient.WriteResult, error) {
	res, err := r.fakeRunner.WriteFileAtomic(ctx, p, b, o)
	if r.afterWrite != nil {
		r.afterWrite()
	}
	return res, err
}
