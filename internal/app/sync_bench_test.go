package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/localfile"
	"github.com/neiromaster/domsync/internal/sshclient"
	"github.com/neiromaster/domsync/internal/testutil/sshtest"
)

func BenchmarkSyncPairMatched(b *testing.B) {
	var list strings.Builder
	for i := range 10000 {
		fmt.Fprintf(&list, "host%05d.example\n", i)
	}
	pair := config.Pair{Source: filepath.Join(b.TempDir(), "domains.txt"), Target: "/provider"}
	data := []byte(list.String())
	if err := os.WriteFile(pair.Source, data, 0o600); err != nil {
		b.Fatal(err)
	}
	id, err := localfile.Inspect(pair.Source)
	if err != nil {
		b.Fatal(err)
	}
	pair.SourceIdentity = id
	runner := &fakeRunner{files: map[string][]byte{pair.Target: data}}
	b.ReportAllocs()
	for b.Loop() {
		file, err := syncPair(b.Context(), runner, pair, false, false)
		if err != nil || file.Changed || file.Total != 10000 {
			b.Fatalf("file=%+v err=%v", file, err)
		}
	}
}

func BenchmarkRemoteConflicts(b *testing.B) {
	for _, delay := range []time.Duration{0, 5 * time.Millisecond} {
		b.Run("counting/"+delay.String(), func(b *testing.B) {
			runner := &countingResolver{delay: delay}
			benchRemoteConflicts(b, runner, func() int64 { return runner.calls })
		})
		for _, mode := range []string{"unbatched", "batched"} {
			b.Run("loopback/"+mode+"/"+delay.String(), func(b *testing.B) {
				if runtime.GOOS == "windows" {
					b.Skip("SSH fixture requires sh and Unix paths")
				}
				b.Setenv("SSH_AUTH_SOCK", "")
				env := sshtest.StartWithDelay(b, 0, delay)
				client, err := sshclient.Dial(b.Context(), sshclient.Options{
					Host: env.Host, Port: env.Port, User: "test", KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath,
				})
				if err != nil {
					b.Fatal(err)
				}
				defer func() { _ = client.Close() }()
				var runner Runner = client
				if mode == "unbatched" {
					runner = singlePathRunner{client}
				}
				benchRemoteConflicts(b, runner, env.ExecCount)
			})
		}
	}
}

type singlePathRunner struct{ Runner }

func benchRemoteConflicts(b *testing.B, runner Runner, count func() int64) {
	dir := b.TempDir()
	pairs := make([]config.Pair, 20)
	for i := range pairs {
		target := filepath.Join(dir, fmt.Sprintf("domains-%02d.txt", i))
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			b.Fatal(err)
		}
		pairs[i] = config.Pair{Target: target, BackupSuffix: ".bak"}
	}
	before := count()
	b.ReportAllocs()
	for b.Loop() {
		check := remoteConflicts(b.Context(), runner, pairs)
		if check.unresolved != nil || len(check.conflicts) != 0 {
			b.Fatalf("resolve paths: %+v", check)
		}
	}
	b.ReportMetric(float64(count()-before)/float64(b.N), "execs/op")
}

type countingResolver struct {
	fakeRunner
	delay time.Duration
	calls int64
}

func (r *countingResolver) ResolvePath(_ context.Context, path string, _ bool) (string, error) {
	r.calls++
	time.Sleep(r.delay)
	return path, nil
}
