package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/sshclient"
	"github.com/neiromaster/domsync/internal/testutil/sshtest"
)

func TestE2E(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test SSH server executes sh")
	}
	router := sshtest.Start(t)
	vps := sshtest.Start(t)

	dir := t.TempDir()
	remoteDir := filepath.Join(dir, "remote")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	routerRemote := filepath.Join(remoteDir, "router.txt")
	vpsRemote := filepath.Join(remoteDir, "vps.txt")
	writeTestFile(t, routerRemote, "+.router-remote.example\n")
	writeTestFile(t, vpsRemote, "+.vps-remote.example\n")

	routerLocal := filepath.Join(dir, "router.txt")
	vpsLocal := filepath.Join(dir, "vps.txt")
	writeTestFile(t, routerLocal, "[media]\n+.router-local.example\n+.shared.example\n")
	writeTestFile(t, vpsLocal, "[ai]\n+.vps-local.example\n")

	writeTestFile(t, filepath.Join(dir, "router-key"), string(mustRead(t, router.KeyPath)))
	writeTestFile(t, filepath.Join(dir, "router-known-hosts"), string(mustRead(t, router.KnownHostsPath)))
	writeTestFile(t, filepath.Join(dir, "vps-key"), string(mustRead(t, vps.KeyPath)))
	writeTestFile(t, filepath.Join(dir, "vps-known-hosts"), string(mustRead(t, vps.KnownHostsPath)))

	cfgPath := filepath.Join(dir, "domsync.yaml")
	cfg := fmt.Sprintf(`version: 2
servers:
  - name: router
    host: %s
    port: %d
    user: u
    ssh_key: ./router-key
    known_hosts: ./router-known-hosts
    files:
      - source: ./router.txt
        target: %s
  - name: vps-1
    enabled: true
    host: %s
    port: %d
    user: u
    ssh_key: ./vps-key
    known_hosts: ./vps-known-hosts
    files:
      - source: ./vps.txt
        target: %s
`, router.Host, router.Port, routerRemote, vps.Host, vps.Port, vpsRemote)
	writeTestFile(t, cfgPath, cfg)

	args := []string{"--config", cfgPath, "--no-update-check"}
	var out, errOut bytes.Buffer
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q", errOut.String())
	}
	for _, want := range []string{"router (" + router.Host + ")", "vps-1 (" + vps.Host + ")", "записан"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}

	if got, want := string(mustRead(t, routerRemote)), "# [media]\n+.router-local.example\n+.shared.example\n# [other]\n+.router-remote.example\n"; got != want {
		t.Fatalf("router remote = %q, want %q", got, want)
	}
	if got, want := string(mustRead(t, vpsRemote)), "# [ai]\n+.vps-local.example\n# [other]\n+.vps-remote.example\n"; got != want {
		t.Fatalf("vps remote = %q, want %q", got, want)
	}
	if got := string(mustRead(t, routerLocal)); !strings.Contains(got, "[other]\n+.router-remote.example") {
		t.Fatalf("router local = %q", got)
	}
	if got := string(mustRead(t, vpsLocal)); !strings.Contains(got, "[other]\n+.vps-remote.example") {
		t.Fatalf("vps local = %q", got)
	}

	out.Reset()
	errOut.Reset()
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("second exit = %d, stderr = %s", code, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("second stderr = %q", errOut.String())
	}
	wantOut := fmt.Sprintf("router (%s)\n  %s → %s: без изменений\nvps-1 (%s)\n  %s → %s: без изменений\ndomsync: изменений нет (5 доменов, 4 секции)\n",
		router.Host, routerLocal, routerRemote, vps.Host, vpsLocal, vpsRemote)
	if out.String() != wantOut {
		t.Fatalf("second run output = %q, want %q", out.String(), wantOut)
	}
	if got, want := string(mustRead(t, routerRemote)), "# [media]\n+.router-local.example\n+.shared.example\n# [other]\n+.router-remote.example\n"; got != want {
		t.Fatalf("router remote after second run = %q, want %q", got, want)
	}
	if got, want := string(mustRead(t, vpsRemote)), "# [ai]\n+.vps-local.example\n# [other]\n+.vps-remote.example\n"; got != want {
		t.Fatalf("vps remote after second run = %q, want %q", got, want)
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSyncRemoteAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "target")
	alias := filepath.Join(dir, "alias")
	writeTestFile(t, p, "old.com\n")
	if err := os.Symlink(p, alias); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "domains.txt"), "new.com\n")
	cfg := writeRunConfig(t, env, dir, p, "")
	writeTestFile(t, cfg, string(mustRead(t, cfg))+"      - source: other.txt\n        target: "+alias+"\n")
	var out, stderr bytes.Buffer
	code := Run([]string{"--config", cfg, "--no-update-check"}, strings.NewReader(""), &out, &stderr)
	if code != 3 || string(mustRead(t, p)) != "old.com\n" {
		t.Fatalf("code=%d target=%q err=%s", code, mustRead(t, p), stderr.String())
	}
}

func TestSyncRemoteAliasAcrossServerNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "provider")
	alias := filepath.Join(dir, "alias")
	writeTestFile(t, target, "old.com\n")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "domains.txt"), "new.com\n")
	cfg := writeRunConfig(t, env, dir, target, "")
	body := string(mustRead(t, cfg))
	_, server, ok := strings.Cut(body, "  - name: router\n")
	if !ok {
		t.Fatal("missing server fixture")
	}
	second := strings.NewReplacer("./domains.txt", "./other.txt", target, alias).Replace(server)
	writeTestFile(t, cfg, body+"  - name: second\n"+second)
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, dialConfig)
	if ExitCode(err) != 3 || rep.Changed || rep.Servers[0].OK || rep.Servers[1].OK || string(mustRead(t, target)) != "old.com\n" {
		t.Fatalf("report=%+v err=%v target=%q", rep, err, mustRead(t, target))
	}
}

func TestSyncTargetLinksToOwnBackup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "provider")
	backup := target + ".domsync.bak"
	writeTestFile(t, backup, "old.com\n")
	if err := os.Symlink(backup, target); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "domains.txt")
	writeTestFile(t, source, "new.com\n")
	cfg := writeRunConfig(t, env, dir, target, "")
	for _, dry := range []bool{true, false} {
		rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg, DryRun: dry}, dialConfig)
		if ExitCode(err) != 3 || rep.Changed || string(mustRead(t, backup)) != "old.com\n" || string(mustRead(t, source)) != "new.com\n" {
			t.Errorf("dry=%v err=%v backup=%q source=%q", dry, err, mustRead(t, backup), mustRead(t, source))
		}
	}
}

type concurrentWriter struct {
	*sshclient.Client
}

func (r concurrentWriter) WriteFileAtomic(ctx context.Context, p string, b []byte, o sshclient.WriteOptions) (sshclient.WriteResult, error) {
	if err := os.WriteFile(p, []byte("edited.com\n"), 0600); err != nil {
		return sshclient.WriteResult{}, err
	}
	return r.Client.WriteFileAtomic(ctx, p, b, o)
}

func TestRemoteConflictAtWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "target")
	writeTestFile(t, p, "old.com\n")
	writeTestFile(t, filepath.Join(dir, "domains.txt"), "new.com\n")
	cfg := writeRunConfig(t, env, dir, p, "")
	rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg}, func(ctx context.Context, s config.Server) (Runner, error) {
		client, e := sshclient.Dial(ctx, sshclient.Options{Host: s.Host, Port: s.Port, User: s.User, KnownHosts: s.KnownHosts, KeyPath: s.SSHKey})
		return concurrentWriter{client}, e
	})
	if ExitCode(err) != 3 || rep.Changed || string(mustRead(t, p)) != "edited.com\n" {
		t.Fatalf("target=%q err=%v", mustRead(t, p), err)
	}
}

func TestSyncInvalidBackupPreviewMatchesWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	env := sshtest.Start(t)
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "provider")
			backup := target + ".domsync.bak"
			source := filepath.Join(dir, "domains.txt")
			writeTestFile(t, source, "new.com\n")
			writeTestFile(t, target, "old.com\n")
			if kind == "directory" {
				if err := os.Mkdir(backup, 0700); err != nil {
					t.Fatal(err)
				}
			} else {
				other := filepath.Join(dir, "other")
				writeTestFile(t, other, "keep.com\n")
				if err := os.Symlink(other, backup); err != nil {
					t.Fatal(err)
				}
			}
			cfg := writeRunConfig(t, env, dir, target, "")
			for _, dry := range []bool{true, false} {
				rep, err := Sync(t.Context(), SyncOptions{ConfigPath: cfg, DryRun: dry}, dialConfig)
				if ExitCode(err) != 3 || !strings.Contains(err.Error(), "backup") || rep.Changed || rep.OK {
					t.Errorf("dry=%v rep=%+v err=%v", dry, rep, err)
				}
				if string(mustRead(t, source)) != "new.com\n" || string(mustRead(t, target)) != "old.com\n" {
					t.Fatal("files changed")
				}
			}
		})
	}
}
