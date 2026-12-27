package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/localfile"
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
