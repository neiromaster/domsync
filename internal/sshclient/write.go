package sshclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"strings"
)

const (
	defaultWriteMode    fs.FileMode = 0o644
	defaultBackupSuffix             = ".domsync.bak"
)

type WriteOptions struct {
	Expected     []byte // nil means the target must still be absent.
	Mode         fs.FileMode
	Backup       bool
	BackupSuffix string
}

type WriteResult struct {
	Unverified bool
	BackupPath string
}

func (c *Client) WriteFileAtomic(ctx context.Context, path string, data []byte, opts WriteOptions) (WriteResult, error) {
	mode := opts.Mode.Perm()
	if mode == 0 {
		mode = defaultWriteMode
	}
	backup := ""
	if opts.Backup {
		suffix := opts.BackupSuffix
		if suffix == "" {
			suffix = defaultBackupSuffix
		}
		backup = path + suffix
	}
	ctx, cancel := withFileTimeout(ctx)
	defer cancel()
	result, err := c.runWithStdin(ctx, writeScript(path, backup, mode, opts.Expected, len(data)), bytes.NewReader(data), 0)
	if err != nil {
		return WriteResult{Unverified: true}, fmt.Errorf("write %s: %w", path, err)
	}
	if result.ExitCode != 0 {
		return WriteResult{}, fmt.Errorf("write %s: exit %d: %s", path, result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	backupPath := strings.TrimSuffix(result.Stdout, "\n")
	written, err := c.ReadFile(ctx, path)
	if err != nil {
		return WriteResult{BackupPath: backupPath, Unverified: true}, fmt.Errorf("verify %s: %w", path, err)
	}
	if !bytes.Equal(written, data) {
		return WriteResult{BackupPath: backupPath, Unverified: true}, fmt.Errorf("verify %s: read back %d bytes, wrote %d: %w", path, len(written), len(data), ErrVerify)
	}
	return WriteResult{BackupPath: backupPath}, nil
}

func writeScript(path, backup string, mode fs.FileMode, before []byte, size int) string {
	expected := ""
	if before != nil {
		expected = fmt.Sprintf("%x", sha256.Sum256(before))
	}
	return resolveScript + fmt.Sprintf(`set -eu
path=%s
backup=%s
target=$(resolve "$path")
if [ -d "$target" ]; then echo "domsync: target is a directory" >&2; exit 1; fi
if [ -n "$backup" ] && { [ -L "$backup" ] || [ -d "$backup" ]; }; then echo "invalid backup path" >&2; exit 1; fi
if [ -n "$backup" ]; then
  backup_target=$(resolve "$backup")
  if [ "$target" = "$backup_target" ]; then echo "target and backup share a path" >&2; exit 1; fi
fi
tmp=$(mktemp "$(dirname "$target")/.domsync.XXXXXX")
saved=''
trap 'rm -f "$tmp"; if [ -n "$saved" ]; then rm -f "$saved"; fi' EXIT
cat > "$tmp"
if [ "$(wc -c < "$tmp")" -ne %d ]; then echo "incomplete upload" >&2; exit 1; fi
chmod %04o "$tmp"
expected=%s
if [ -n "$backup" ] && [ -f "$target" ]; then
  saved=$(mktemp "$(dirname "$backup")/.domsync.XXXXXX")
  cp -p "$target" "$saved"
fi
actual=''
if [ -f "$target" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    sum=$(sha256sum < "$target")
  else
    sum=$(shasum -a 256 < "$target")
  fi
  actual=${sum%%%% *}
elif [ -e "$target" ] || [ -L "$target" ]; then
  echo "invalid target" >&2; exit 1
fi
if [ "$expected" != "$actual" ] || [ "$(resolve "$path")" != "$target" ]; then
  echo "target changed during sync" >&2; exit 1
fi
if [ -n "$saved" ]; then mv "$saved" "$backup"; fi
mv "$tmp" "$target"
if [ -n "$saved" ]; then printf '%%s\n' "$backup"; fi
`, shellQuote(path), shellQuote(backup), size, mode, shellQuote(expected))
}
