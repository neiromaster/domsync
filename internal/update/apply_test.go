package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func zipArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func applyServer(t *testing.T, assetName string, archive []byte, checksums string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"v1.2.3","assets":[{"name":"` + assetName + `","browser_download_url":"` + "http://" + r.Host + `/dl/archive"},{"name":"checksums.txt","browser_download_url":"http://` + r.Host + `/dl/checksums"}]}`))
		case "/dl/checksums":
			_, _ = w.Write([]byte(checksums))
		case "/dl/archive":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestApplyVerifiesAndReplaces(t *testing.T) {
	archive := tarGz(t, map[string]string{"domsync": "new-binary", "README.md": "x"})
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  domsync_1.2.3_darwin_arm64.tar.gz\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"v1.2.3","assets":[{"name":"domsync_1.2.3_darwin_arm64.tar.gz","browser_download_url":"` + "http://" + r.Host + `/dl/archive"},{"name":"checksums.txt","browser_download_url":"http://` + r.Host + `/dl/checksums"}]}`))
		case "/dl/checksums":
			_, _ = w.Write([]byte(checksums))
		case "/dl/archive":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "domsync")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Apply(context.Background(), ApplyOptions{
		BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0",
		GOOS: "darwin", GOARCH: "arm64", Target: target, Client: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "v1.2.3" {
		t.Fatalf("version = %q", got)
	}
	body, _ := os.ReadFile(target)
	if string(body) != "new-binary" {
		t.Fatalf("binary = %q", body)
	}
}

func TestApplyChecksumMismatch(t *testing.T) {
	archive := tarGz(t, map[string]string{"domsync": "new-binary"})
	other := sha256.Sum256([]byte("not the archive"))
	checksums := hex.EncodeToString(other[:]) + "  domsync_1.2.3_darwin_arm64.tar.gz\n"
	srv := applyServer(t, "domsync_1.2.3_darwin_arm64.tar.gz", archive, checksums)
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "domsync")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Apply(context.Background(), ApplyOptions{
		BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0",
		GOOS: "darwin", GOARCH: "arm64", Target: target, Client: srv.Client(),
	})
	if err == nil {
		t.Fatal("expected checksum mismatch error")
	}
	if got != "" {
		t.Fatalf("version = %q, want empty", got)
	}
	body, _ := os.ReadFile(target)
	if string(body) != "old" {
		t.Fatalf("target modified on mismatch: %q", body)
	}
}

func TestApplyRejectsTraversal(t *testing.T) {
	archive := tarGz(t, map[string]string{"../evil": "payload"})
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  domsync_1.2.3_darwin_arm64.tar.gz\n"
	srv := applyServer(t, "domsync_1.2.3_darwin_arm64.tar.gz", archive, checksums)
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "domsync")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(context.Background(), ApplyOptions{
		BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0",
		GOOS: "darwin", GOARCH: "arm64", Target: target, Client: srv.Client(),
	})
	if err == nil {
		t.Fatal("expected traversal error")
	}
	body, _ := os.ReadFile(target)
	if string(body) != "old" {
		t.Fatalf("target modified on traversal: %q", body)
	}
}

func TestApplyVerifiesAndReplacesZip(t *testing.T) {
	archive := zipArchive(t, map[string]string{"domsync.exe": "new-binary", "README.md": "x"})
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  domsync_1.2.3_windows_amd64.zip\n"
	srv := applyServer(t, "domsync_1.2.3_windows_amd64.zip", archive, checksums)
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "domsync.exe")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Apply(context.Background(), ApplyOptions{
		BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0",
		GOOS: "windows", GOARCH: "amd64", Target: target, Client: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "v1.2.3" {
		t.Fatalf("version = %q", got)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "new-binary" {
		t.Fatalf("binary = %q", body)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %o, want 755", info.Mode().Perm())
	}
}

func TestApplyRejectsZipTraversal(t *testing.T) {
	archive := zipArchive(t, map[string]string{"../evil": "payload"})
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  domsync_1.2.3_windows_amd64.zip\n"
	srv := applyServer(t, "domsync_1.2.3_windows_amd64.zip", archive, checksums)
	defer srv.Close()
	target := filepath.Join(t.TempDir(), "domsync.exe")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(context.Background(), ApplyOptions{
		BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0",
		GOOS: "windows", GOARCH: "amd64", Target: target, Client: srv.Client(),
	})
	if err == nil {
		t.Fatal("expected traversal error")
	}
	if !strings.Contains(err.Error(), "../evil") {
		t.Fatalf("error does not name the offending entry: %v", err)
	}
	body, _ := os.ReadFile(target)
	if string(body) != "old" {
		t.Fatalf("target modified on traversal: %q", body)
	}
}

func TestApplySkipsNonUpgrade(t *testing.T) {
	archive := tarGz(t, map[string]string{"domsync": "older"})
	asset := AssetName("v1.2.3", "darwin", "arm64")
	sum := sha256.Sum256(archive)
	srv := applyServer(t, asset, archive, hex.EncodeToString(sum[:])+"  "+asset+"\n")
	defer srv.Close()
	for _, current := range []string{"1.2.3", "v1.3.5"} {
		target := filepath.Join(t.TempDir(), "domsync")
		if err := os.WriteFile(target, []byte("original"), 0o755); err != nil {
			t.Fatal(err)
		}
		tag, err := Apply(t.Context(), ApplyOptions{BaseURL: srv.URL, Repo: "o/r", Current: current, GOOS: "darwin", GOARCH: "arm64", Target: target, Client: srv.Client()})
		b, readErr := os.ReadFile(target)
		if err != nil || tag != current || readErr != nil || string(b) != "original" {
			t.Errorf("current=%s tag=%s data=%q err=%v readErr=%v", current, tag, b, err, readErr)
		}
	}
}

func TestApplyVerifiesManifestBeforeReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test verifier uses sh")
	}
	dir := t.TempDir()
	archive := tarGz(t, map[string]string{"domsync": "new"})
	sum := sha256.Sum256(archive)
	name := "domsync_1.2.3_darwin_arm64.tar.gz"
	manifest := hex.EncodeToString(sum[:]) + "  " + name + "\n"
	target := filepath.Join(dir, "domsync")
	verifier := filepath.Join(dir, "cosign")
	t.Setenv("MANIFEST", strings.TrimSpace(manifest))
	script := `#!/bin/sh
set -eu
test "$1" = verify-blob
test "$2" = --bundle
test "$(cat "$3")" = "signed"
test "$4" = --certificate-identity
test "$5" = "https://github.com/o/r/.github/workflows/release.yml@refs/tags/v1.2.3"
test "$6" = --certificate-oidc-issuer
test "$7" = https://token.actions.githubusercontent.com
test "$(cat "$8")" = "$MANIFEST"
`
	if err := os.WriteFile(verifier, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, bundle := range []string{"missing", "rejected", "signed"} {
		t.Run(bundle, func(t *testing.T) {
			if err := os.WriteFile(target, []byte("old"), 0700); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				base := "http://" + r.Host
				switch r.URL.Path {
				case "/repos/o/r/releases/latest":
					assets := []releaseAsset{{name, base + "/archive"}, {"checksums.txt", base + "/checksums"}}
					if bundle != "missing" {
						assets = append(assets, releaseAsset{"checksums.txt.sigstore.json", base + "/bundle"})
					}
					_ = json.NewEncoder(w).Encode(githubRelease{"v1.2.3", assets})
				case "/checksums":
					_, _ = w.Write([]byte(manifest))
				case "/bundle":
					_, _ = w.Write([]byte(bundle))
				case "/archive":
					if bundle != "signed" {
						t.Error("archive requested before signature verification")
					}
					_, _ = w.Write(archive)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			_, err := Apply(t.Context(), ApplyOptions{CosignPath: verifier, BaseURL: srv.URL, Repo: "o/r", Current: "v1.0.0", GOOS: "darwin", GOARCH: "arm64", Target: target, Client: srv.Client()})
			got, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if bundle == "signed" {
				if err != nil || string(got) != "new" {
					t.Fatalf("err=%v target=%q", err, got)
				}
			} else if err == nil || string(got) != "old" {
				t.Fatalf("err=%v target=%q", err, got)
			}
		})
	}
}
