package localfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteLocalAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domains.txt")
	stageAndCommitForTest(t, path, "+.a.com\n")
	got, _ := os.ReadFile(path)
	if string(got) != "+.a.com\n" {
		t.Fatalf("content = %q", got)
	}
}

func TestWriteLocalAtomicFollowsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(target, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	stageAndCommitForTest(t, link, "new\n")
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	if got, _ := os.ReadFile(target); string(got) != "new\n" {
		t.Fatalf("target = %q", got)
	}
}

func stageAndCommitForTest(t *testing.T, path, content string) {
	t.Helper()
	id, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := id.StageWrite([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	if err := staged.Commit(); err != nil {
		t.Fatal(err)
	}
}
