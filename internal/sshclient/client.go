package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

var (
	ErrNotExist         = errors.New("remote file does not exist")
	ErrVerify           = errors.New("remote read-back mismatch")
	ErrPassphraseNeeded = errors.New("ssh key is encrypted")
)

// IsTransportFailure reports errors for which the SSH connection should not be reused.
func IsTransportFailure(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) ||
		errors.As(err, new(*net.OpError)) || errors.As(err, new(*ssh.ExitMissingError))
}

const (
	MaxFileSize        = 10 << 20
	defaultDialTimeout = 10 * time.Second
	fileTimeout        = 60 * time.Second
	keepaliveInterval  = 15 * time.Second
	keepaliveRequest   = "keepalive@openssh.com"
	notExistExitCode   = 42
)

type Options struct {
	Host       string
	Port       int
	User       string
	KeyPath    string
	KnownHosts string
	Passphrase func() (string, error)
	Timeout    time.Duration
}

type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

type Client struct {
	conn      *ssh.Client
	agentConn net.Conn
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func Dial(ctx context.Context, opts Options) (*Client, error) {
	auth, agentConn, err := authMethods(ctx, opts)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port))
	hostKey, err := hostKeyCallback(opts)
	if err != nil {
		closeConn(agentConn)
		return nil, fmt.Errorf("known hosts %s: %w", opts.KnownHosts, err)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}
	config := &ssh.ClientConfig{
		User:              opts.User,
		Auth:              auth,
		HostKeyCallback:   hostKey,
		HostKeyAlgorithms: knownHostAlgorithms(opts.KnownHosts, opts.Host, opts.Port),
	}
	conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		closeConn(agentConn)
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		closeConn(agentConn)
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		closeConn(agentConn)
	})
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	stop()
	if ctxErr := ctx.Err(); ctxErr != nil {
		_ = conn.Close()
		closeConn(agentConn)
		return nil, ctxErr
	}
	if err != nil {
		_ = conn.Close()
		closeConn(agentConn)
		return nil, fmt.Errorf("ssh %s: %w", addr, err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sshConn.Close()
		closeConn(agentConn)
		return nil, fmt.Errorf("ssh %s: %w", addr, err)
	}
	client := &Client{
		conn:      ssh.NewClient(sshConn, chans, reqs),
		agentConn: agentConn,
		done:      make(chan struct{}),
	}
	go client.keepalive()
	return client, nil
}

func authMethods(ctx context.Context, opts Options) ([]ssh.AuthMethod, net.Conn, error) {
	var keys []ssh.Signer
	var keyErr error
	if opts.KeyPath != "" {
		key, err := loadKey(opts)
		if err != nil {
			if !errors.Is(err, ErrPassphraseNeeded) {
				return nil, nil, err
			}
			keyErr = err
		} else {
			keys = append(keys, key)
		}
	}
	var agentConn net.Conn
	var agentErr error
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = defaultDialTimeout
		}
		conn, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", sock) //nolint:gosec // SSH_AUTH_SOCK is the user's own agent socket
		if err != nil {
			agentErr = err
		} else {
			agentConn = conn
			_ = conn.SetDeadline(time.Now().Add(timeout))
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			signers, err := agent.NewClient(conn).Signers()
			stop()
			agentErr = err
			keys = append(keys, signers...)
		}
	}
	if err := ctx.Err(); err != nil {
		closeConn(agentConn)
		return nil, nil, err
	}
	if len(keys) == 0 {
		closeConn(agentConn)
		if keyErr != nil {
			return nil, nil, fmt.Errorf("%w; configure a passphrase or load it into ssh-agent", keyErr)
		}
		if agentErr != nil {
			return nil, nil, fmt.Errorf("no ssh authentication method configured: ssh agent: %w", agentErr)
		}
		return nil, nil, errors.New("no ssh authentication method configured")
	}
	return []ssh.AuthMethod{ssh.PublicKeys(keys...)}, agentConn, nil
}

func hostKeyCallback(opts Options) (ssh.HostKeyCallback, error) {
	check, err := knownhosts.New(opts.KnownHosts)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port))
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err
		}
		presented := ssh.FingerprintSHA256(key)
		if len(keyErr.Want) == 0 {
			return fmt.Errorf("host key for %s is not in %s: presented %s; add it with: %s: %w", addr, opts.KnownHosts, presented, keyscanHint(opts), keyErr)
		}
		accepted := make([]string, 0, len(keyErr.Want))
		for _, want := range keyErr.Want {
			accepted = append(accepted, ssh.FingerprintSHA256(want.Key))
		}
		return fmt.Errorf("host key for %s changed: presented %s, accepted %s: %w", addr, presented, strings.Join(accepted, ", "), keyErr)
	}, nil
}

func keyscanHint(opts Options) string {
	hint := "ssh-keyscan -H"
	if opts.Port != 22 {
		hint += " -p " + strconv.Itoa(opts.Port)
	}
	return hint + " " + shellQuote(opts.Host) + " >> " + shellQuote(opts.KnownHosts)
}

func loadKey(opts Options) (ssh.Signer, error) {
	data, err := os.ReadFile(opts.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("ssh key %s: %w", opts.KeyPath, err)
	}
	key, err := ssh.ParsePrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if opts.Passphrase == nil {
			return nil, fmt.Errorf("ssh key %s: %w", opts.KeyPath, ErrPassphraseNeeded)
		}
		passphrase, passErr := opts.Passphrase()
		if passErr != nil {
			return nil, fmt.Errorf("ssh key %s: passphrase: %w", opts.KeyPath, passErr)
		}
		key, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
	}
	if err != nil {
		return nil, fmt.Errorf("ssh key %s: %w", opts.KeyPath, err)
	}
	return key, nil
}

func closeConn(conn net.Conn) {
	if conn != nil {
		_ = conn.Close()
	}
}

func (c *Client) keepalive() {
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if _, _, err := c.conn.SendRequest(keepaliveRequest, true, nil); err != nil {
				return
			}
		}
	}
}

func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		closeConn(c.agentConn)
		c.closeErr = c.conn.Close()
	})
	return c.closeErr
}

func (c *Client) ReadFile(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := withFileTimeout(ctx)
	defer cancel()
	command := fmt.Sprintf(`path=%s
if [ -f "$path" ]; then
  cat "$path"
elif [ -e "$path" ] || [ -L "$path" ]; then
  echo "not a regular file" >&2
  exit 1
else
  exit %d
fi`, shellQuote(path), notExistExitCode)
	result, err := c.Run(ctx, command, 0)
	if err != nil {
		return nil, err
	}
	switch {
	case result.ExitCode == notExistExitCode:
		return nil, fmt.Errorf("%s: %w", path, ErrNotExist)
	case result.ExitCode != 0:
		return nil, fmt.Errorf("read %s: exit %d: %s", path, result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	return []byte(result.Stdout), nil
}

func (c *Client) Run(ctx context.Context, command string, timeout time.Duration) (CommandResult, error) {
	return c.runWithStdin(ctx, command, nil, timeout)
}

func (c *Client) runWithStdin(ctx context.Context, command string, stdin io.Reader, timeout time.Duration) (CommandResult, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	select {
	case <-c.done:
		return CommandResult{}, net.ErrClosed
	default:
	}
	// SSH has no per-channel deadlines. Closing the transport also interrupts
	// channel creation and the exec acknowledgement before Wait starts.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	session, err := c.conn.NewSession()
	if err != nil {
		if ctx.Err() != nil {
			return CommandResult{}, ctx.Err()
		}
		return CommandResult{}, fmt.Errorf("open session: %w", err)
	}
	defer func() { _ = session.Close() }()
	var stdout, stderr limitedOutput
	session.Stdout = &stdout
	session.Stderr = &stderr
	session.Stdin = stdin
	err = session.Run(command)
	if ctx.Err() != nil {
		return CommandResult{}, ctx.Err()
	}
	if stdout.overflow || stderr.overflow {
		return CommandResult{}, fmt.Errorf("SSH output exceeds %d bytes", MaxFileSize)
	}
	result := CommandResult{Stdout: stdout.buf.String(), Stderr: stderr.buf.String()}
	if err == nil {
		return result, nil
	}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		result.ExitCode = exitErr.ExitStatus()
		return result, nil
	}
	return result, fmt.Errorf("run command: %w", err)
}

type limitedOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (o *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := MaxFileSize - o.buf.Len(); n > remaining {
		o.overflow = true
		p = p[:remaining]
	}
	_, _ = o.buf.Write(p)
	return n, nil
}

func withFileTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, fileTimeout)
}

func (c *Client) ResolvePath(ctx context.Context, path string, backup bool) (string, error) {
	resolver := "resolve "
	if backup {
		resolver = "resolve_backup "
	}
	result, err := c.Run(ctx, resolveScript+resolver+shellQuote(path), fileTimeout)
	if err != nil {
		return "", err
	}
	real := strings.TrimSuffix(result.Stdout, "\n")
	if result.ExitCode != 0 || !strings.HasPrefix(real, "/") || strings.ContainsAny(real, "\r\n") {
		return "", fmt.Errorf("cannot resolve remote path %q: %s", path, strings.TrimSpace(result.Stderr))
	}
	return real, nil
}
