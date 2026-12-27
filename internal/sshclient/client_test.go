package sshclient

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neiromaster/domsync/internal/testutil/sshtest"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

func writeEncryptedKey(t *testing.T) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAuthMethodsEncryptedKeyWithoutAgentFails(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	_, _, err := authMethods(context.Background(), Options{KeyPath: writeEncryptedKey(t)})
	if !errors.Is(err, ErrPassphraseNeeded) {
		t.Fatalf("error = %v", err)
	}
}

func TestAuthMethodsEncryptedKeyFallsBackToAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sockets are not available")
	}
	dir, err := os.MkdirTemp("/tmp", "domsync-agent")
	if err != nil {
		t.Skipf("short temp dir unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "agent.sock")
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", sock)
	if err != nil {
		t.Skipf("unix socket unavailable: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { _ = agent.ServeAgent(keyring, conn) }()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)

	srv := sshtest.Start(t)
	other := sshtest.Start(t)
	key, err := os.ReadFile(srv.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ssh.ParseRawPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = keyring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	client, err := Dial(t.Context(), Options{Host: srv.Host, Port: srv.Port, KnownHosts: srv.KnownHostsPath, User: "u", KeyPath: other.KeyPath})
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	methods, agentConn, err := authMethods(context.Background(), Options{KeyPath: writeEncryptedKey(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if agentConn != nil {
			_ = agentConn.Close()
		}
	}()
	if len(methods) != 1 {
		t.Fatalf("methods = %d, want the agent fallback", len(methods))
	}
}

func TestReadFileAndRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test SSH server executes sh")
	}
	env := sshtest.Start(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "list.txt")
	if err := os.WriteFile(path, []byte("+.a.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	client, err := Dial(context.Background(), Options{
		Host: env.Host, Port: env.Port, User: "tester",
		KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	got, err := client.ReadFile(context.Background(), path)
	if err != nil || string(got) != "+.a.com\n" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if _, err := client.ReadFile(context.Background(), filepath.Join(dir, "missing")); !errors.Is(err, ErrNotExist) {
		t.Fatalf("missing = %v, want ErrNotExist", err)
	}
	res, err := client.Run(context.Background(), "printf hi; printf err >&2; exit 3", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || res.Stdout != "hi" || !strings.Contains(res.Stderr, "err") {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test SSH server executes sh")
	}
	env := sshtest.Start(t)
	client, err := Dial(context.Background(), Options{Host: env.Host, Port: env.Port, User: "u", KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.Run(ctx, "sleep 5", 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
}

func TestDialCancellationInterruptsHandshake(t *testing.T) {
	env := sshtest.Start(t)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var banner [1]byte
		if _, err := conn.Read(banner[:]); err == nil {
			cancel()
			<-t.Context().Done()
		}
	}()

	client, err := Dial(ctx, Options{
		Host: env.Host, Port: listener.Addr().(*net.TCPAddr).Port, User: "u",
		KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath, Timeout: time.Second,
	})
	if client != nil {
		_ = client.Close()
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context cancellation during the handshake", err)
	}
}

type stallingAgent struct {
	agent.Agent
	operation string
	cancel    context.CancelFunc
	release   <-chan struct{}
}

func (a stallingAgent) List() ([]*agent.Key, error) {
	a.stall("list")
	return a.Agent.List()
}

func (a stallingAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	a.stall("sign")
	return a.Agent.Sign(key, data)
}

func (a stallingAgent) stall(operation string) {
	if a.operation == operation {
		a.cancel()
		<-a.release
	}
}

func TestDialCancellationInterruptsAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix sockets")
	}
	env := sshtest.Start(t)
	key, err := os.ReadFile(env.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := ssh.ParseRawPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"list", "sign"} {
		t.Run(operation, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "domsync-agent")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			socket := filepath.Join(dir, "agent.sock")
			listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			t.Setenv("SSH_AUTH_SOCK", socket)
			keyring := agent.NewKeyring()
			if err := keyring.Add(agent.AddedKey{PrivateKey: privateKey}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_ = agent.ServeAgent(stallingAgent{keyring, operation, cancel, release}, conn)
			}()

			start := time.Now()
			client, err := Dial(ctx, Options{Host: env.Host, Port: env.Port, User: "u", KnownHosts: env.KnownHostsPath, Timeout: 2 * time.Second})
			if client != nil {
				_ = client.Close()
			}
			if elapsed := time.Since(start); elapsed >= time.Second || !errors.Is(err, context.Canceled) {
				t.Fatalf("elapsed=%v, error=%v, want prompt cancellation during agent %s", elapsed, err, operation)
			}
		})
	}
}

func TestClosedClientReportsClosedTransport(t *testing.T) {
	c := dial(t)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(t.Context(), "true", 0); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("error = %v, want closed transport", err)
	}
}

func TestUnknownHostKeyRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test SSH server executes sh")
	}
	env := sshtest.Start(t)
	empty := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Dial(context.Background(), Options{Host: env.Host, Port: env.Port, User: "u", KeyPath: env.KeyPath, KnownHosts: empty})
	if err == nil {
		t.Fatal("expected host key error")
	}
	presented := ssh.FingerprintSHA256(knownHostKey(t, env.KnownHostsPath))
	if !strings.Contains(err.Error(), "SHA256:") || !strings.Contains(err.Error(), presented) {
		t.Fatalf("error = %v, want presented fingerprint %s", err, presented)
	}
	if !strings.Contains(err.Error(), "ssh-keyscan") {
		t.Fatalf("error = %v, want ssh-keyscan hint", err)
	}
	if !errors.As(err, new(*knownhosts.KeyError)) {
		t.Fatalf("error = %v, want *knownhosts.KeyError in chain", err)
	}
}

func TestChangedHostKeyReportsFingerprints(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test SSH server executes sh")
	}
	env := sshtest.Start(t)
	_, wrongPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongSigner, err := ssh.NewSignerFromKey(wrongPrivate)
	if err != nil {
		t.Fatal(err)
	}
	changed := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{env.Addr}, wrongSigner.PublicKey()) + "\n"
	if err := os.WriteFile(changed, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Dial(context.Background(), Options{Host: env.Host, Port: env.Port, User: "u", KeyPath: env.KeyPath, KnownHosts: changed})
	if err == nil {
		t.Fatal("expected host key error")
	}
	presented := ssh.FingerprintSHA256(knownHostKey(t, env.KnownHostsPath))
	accepted := ssh.FingerprintSHA256(wrongSigner.PublicKey())
	if !strings.Contains(err.Error(), presented) || !strings.Contains(err.Error(), accepted) {
		t.Fatalf("error = %v, want fingerprints %s and %s", err, presented, accepted)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "changed") {
		t.Fatalf("error = %v, want changed-key message", err)
	}
	if !errors.As(err, new(*knownhosts.KeyError)) {
		t.Fatalf("error = %v, want *knownhosts.KeyError in chain", err)
	}
}

func knownHostKey(t *testing.T, path string) ssh.PublicKey {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		t.Fatalf("known_hosts = %q", data)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(strings.Join(fields[1:], " ")))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestTimeoutIncludesStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	for _, tc := range []struct {
		name                  string
		openDelay, startDelay time.Duration
	}{
		{"open", time.Second, 0}, {"start", 0, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := sshtest.StartWithDelay(t, tc.openDelay, tc.startDelay)
			c, err := Dial(t.Context(), Options{Host: srv.Host, Port: srv.Port, KnownHosts: srv.KnownHostsPath, User: "u", KeyPath: srv.KeyPath})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			start := time.Now()
			_, err = c.Run(t.Context(), "true", 50*time.Millisecond)
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 750*time.Millisecond {
				t.Fatalf("elapsed=%s err=%v", time.Since(start), err)
			}
		})
	}

}

func TestReadRejectsInvalidFiles(t *testing.T) {
	c := dial(t)
	dir := t.TempDir()
	if _, err := c.ReadFile(t.Context(), dir); err == nil || errors.Is(err, ErrNotExist) {
		t.Errorf("directory: %v", err)
	}
	p := filepath.Join(dir, "large")
	if err := os.WriteFile(p, make([]byte, (10<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReadFile(t.Context(), p); err == nil {
		t.Error("oversized file accepted")
	}
}

func TestResolvePathsBoundsBatchesAndRetainsResults(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SSH fixture requires sh and Unix paths")
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	env := sshtest.Start(t)
	client, err := Dial(t.Context(), Options{
		Host: env.Host, Port: env.Port, User: "test", KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	dir := t.TempDir()
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]PathRequest, 51)
	for i := range paths[:50] {
		paths[i].Path = filepath.Join(dir, strings.Repeat("'", 200)+fmt.Sprint(i))
	}
	paths[50].Path = strings.Repeat("'", 33000)
	results, err := client.ResolvePaths(t.Context(), paths)
	if err != nil || len(results) != len(paths) {
		t.Fatalf("got %d results for %d requests, err=%v", len(results), len(paths), err)
	}
	for i, result := range results[:50] {
		if result.Err != nil || result.Real != filepath.Join(canonicalDir, filepath.Base(paths[i].Path)) {
			t.Fatalf("result %d: %+v", i, result)
		}
	}
	if results[50].Err == nil || results[50].Real != "" {
		t.Fatalf("oversized path was accepted: %+v", results[50])
	}
	if count := env.ExecCount(); count != 2 {
		t.Fatalf("expected command size to split into two SSH execs, got %d", count)
	}
}

func dialResolveFixture(t *testing.T, hook func(string, io.Writer, func()) string) *Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("SSH fixture requires sh and Unix paths")
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	env := sshtest.StartWithExecHook(t, hook)
	client, err := Dial(t.Context(), Options{
		Host: env.Host, Port: env.Port, User: "test", KeyPath: env.KeyPath, KnownHosts: env.KnownHostsPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestResolvePathsResetsTimeoutForCompletedRecords(t *testing.T) {
	client := dialResolveFixture(t, func(command string, _ io.Writer, _ func()) string {
		return strings.Replace(command, "resolve_record 0 ", `resolve() { sleep 0.08; printf '%s\n' "$1"; }
resolve_record 0 `, 1)
	})
	paths := []PathRequest{{Path: "/a"}, {Path: "/b"}, {Path: "/c"}, {Path: "/d"}, {Path: "/e"}, {Path: "/f"}}
	results, err := client.resolvePaths(t.Context(), paths, 300*time.Millisecond)
	if err != nil || len(results) != len(paths) {
		t.Fatalf("results=%+v, err=%v", results, err)
	}
	for i, result := range results {
		if result.Real != paths[i].Path || result.Err != nil {
			t.Fatalf("result %d: %+v", i, result)
		}
	}
}

func TestResolvePathsIncompleteRecordDoesNotResetTimeout(t *testing.T) {
	client := dialResolveFixture(t, func(_ string, _ io.Writer, _ func()) string {
		return `printf '0 +/a\0001 +/b'
for i in 1 2 3 4 5 6 7 8 9 10 11 12; do printf x; sleep 0.05; done
printf '\000'`
	})
	paths := []PathRequest{{Path: "/a"}, {Path: "/b"}}
	results, err := client.resolvePaths(t.Context(), paths, 250*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || len(results) != 1 || results[0].Real != "/a" || results[0].Err != nil {
		t.Fatalf("results=%+v, err=%v", results, err)
	}
}

func TestResolvePathsSeparatesCanonicalPathAndDiagnostics(t *testing.T) {
	client := dialResolveFixture(t, func(command string, _ io.Writer, _ func()) string {
		return strings.Replace(command, "resolve_record 0 ", `resolve() {
  case "$1" in
    /a) printf 'warning\n' >&2; printf '/canonical/a\n' ;;
    /b) printf 'unusable stdout\n'; printf 'permission denied\n' >&2; return 1 ;;
  esac
}
resolve_record 0 `, 1)
	})
	paths := []PathRequest{{Path: "/a"}, {Path: "/b"}}
	results, err := client.ResolvePaths(t.Context(), paths)
	if err != nil || len(results) != 2 || results[0].Real != "/canonical/a" || results[0].Err != nil ||
		results[1].Real != "" || results[1].Err == nil || results[1].Err.Error() != `cannot resolve remote path "/b": permission denied` {
		t.Fatalf("results=%+v, err=%v", results, err)
	}
}
