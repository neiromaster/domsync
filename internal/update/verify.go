package update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func verifyManifest(ctx context.Context, cosign, repo, tag string, manifest, bundle []byte) error {
	dir, err := os.MkdirTemp("", "domsync-verify-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	manifestPath := filepath.Join(dir, checksumsAssetName)
	bundlePath := filepath.Join(dir, bundleAssetName)
	if err := os.WriteFile(manifestPath, manifest, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(bundlePath, bundle, 0o600); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	identity := "https://github.com/" + repo + "/.github/workflows/release.yml@refs/tags/" + tag
	cmd := exec.CommandContext(ctx, cosign, "verify-blob", //nolint:gosec // executable resolved by exec.LookPath, arguments passed directly
		"--bundle", bundlePath,
		"--certificate-identity", identity,
		"--certificate-oidc-issuer", "https://token.actions.githubusercontent.com",
		manifestPath)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("cosign: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}
