package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/domainlist"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
	"github.com/neiromaster/domsync/internal/update"
	"github.com/neiromaster/domsync/internal/version"
)

type Runner interface {
	ResolvePath(ctx context.Context, path string, backup bool) (string, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFileAtomic(ctx context.Context, path string, data []byte, opts sshclient.WriteOptions) (sshclient.WriteResult, error)
	Run(ctx context.Context, command string, timeout time.Duration) (sshclient.CommandResult, error)
	Close() error
}

type SyncOptions struct {
	ConfigPath  string
	Strict      bool
	DryRun      bool
	CheckUpdate bool
	Verbose     bool
	Checker     *update.Checker
}

const maxLocalSize = sshclient.MaxFileSize

func Sync(ctx context.Context, opts SyncOptions, dial func(context.Context, config.Server) (Runner, error)) (*report.Report, error) {
	cfg, err := config.Load(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	lock, err := acquireRunLock(config.LockPath(cfg.Path()))
	if err != nil {
		return nil, withCode(1, err)
	}
	defer func() { _ = lock.release() }()

	rep := &report.Report{
		OK:       true,
		DryRun:   opts.DryRun,
		Servers:  make([]report.ServerResult, 0, len(cfg.Servers)),
		Warnings: []string{},
	}
	var firstErr error
	for _, srv := range cfg.Servers {
		result, err := syncServer(ctx, opts, srv, cfg.RemoteFiles(srv), dial)
		rep.Servers = append(rep.Servers, result)
		rep.OK = rep.OK && result.OK
		rep.Changed = rep.Changed || result.Changed
		for _, file := range result.Files {
			rep.Total += file.Total
			rep.Sections += file.Sections
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if !opts.DryRun {
		if logErr := appendLog(cfg, rep); logErr != nil {
			rep.OK = false
			rep.Warnings = append(rep.Warnings, "не удалось записать журнал: "+logErr.Error())
			if firstErr == nil {
				firstErr = withCode(1, withRunLevel(logErr))
			}
			return rep, firstErr
		}
	}
	if ctx.Err() == nil {
		checkForUpdate(ctx, opts, cfg, rep)
	}
	return rep, firstErr
}

func syncServer(ctx context.Context, opts SyncOptions, srv config.Server, remoteFiles []config.Pair, dial func(context.Context, config.Server) (Runner, error)) (report.ServerResult, error) {
	result := report.ServerResult{
		Name:     srv.Name,
		Host:     srv.Host,
		OK:       true,
		Files:    []report.FileResult{},
		Commands: []report.Command{},
	}
	if !srv.IsEnabled() {
		result.Skipped = true
		return result, nil
	}

	connect := func() (Runner, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return dial(ctx, srv)
	}
	runner, err := connect()
	if err != nil {
		result.OK = false
		result.SkippedPairs = len(srv.Files)
		result.Error = &report.ErrorInfo{Code: 3, Message: err.Error()}
		return result, withCode(3, err)
	}
	conn := syncConnection{runner: runner, connect: connect, remoteFiles: remoteFiles}
	defer conn.close()

	var initialCheck remotePathCheck
	if len(remoteFiles) > 1 || (len(remoteFiles) == 1 && remoteFiles[0].BackupEnabled()) {
		initialCheck = remoteConflicts(ctx, runner, remoteFiles)
		conn.conflicts = initialCheck.conflicts
		if target := initialCheck.interruptedTarget; target != "" {
			conn.invalidate(initialCheck.conflicts[target])
		}
	}

	var firstErr error
	recordError := func(err error) {
		if err != nil {
			result.OK = false
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if target := initialCheck.interruptedTarget; target != "" && !slices.ContainsFunc(srv.Files, func(pair config.Pair) bool { return pair.Target == target }) {
		err := fmt.Errorf("resolve shared remote paths for target %q: %w", target, initialCheck.conflicts[target])
		result.Error = &report.ErrorInfo{Code: 3, Message: err.Error()}
		recordError(withCode(3, err))
	}
	for _, pair := range srv.Files {
		var file *report.FileResult
		var err error
		if pair.Target == initialCheck.interruptedTarget {
			file, err = remotePairFailure(pair, initialCheck.conflicts[pair.Target])
		} else {
			file, err = conn.syncPair(ctx, pair, opts)
		}
		result.Files = append(result.Files, *file)
		result.Changed = result.Changed || file.Changed
		recordError(err)
	}

	if !opts.DryRun && len(srv.PostWrite.Commands) > 0 && runsPostWrite(srv.PostWrite, result.Changed) {
		if err := conn.ready(ctx); err != nil {
			result.Commands = append(result.Commands, report.Command{Command: srv.PostWrite.Commands[0], Skipped: true, Error: err.Error()})
			recordError(withCode(3, err))
		} else {
			recordError(runPostWrite(ctx, conn.runner, srv.PostWrite, 1, &result))
		}
	}
	if err := ctx.Err(); err != nil {
		recordError(withCode(3, err))
	}
	return result, firstErr
}

type syncConnection struct {
	runner      Runner
	connect     func() (Runner, error)
	remoteFiles []config.Pair
	conflicts   map[string]error
	failure     error
	reconnected bool
}

func (c *syncConnection) close() {
	if c.runner != nil {
		_ = c.runner.Close()
		c.runner = nil
	}
}

func (c *syncConnection) invalidate(err error) {
	c.close()
	c.failure = err
}

func (c *syncConnection) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.runner != nil {
		return nil
	}
	if c.reconnected {
		return c.failure
	}
	c.reconnected = true
	runner, err := c.connect()
	if err != nil {
		c.failure = fmt.Errorf("reconnect: %w", err)
		return c.failure
	}
	c.runner = runner
	check := remoteConflicts(ctx, runner, c.remoteFiles)
	if check.unresolved != nil {
		c.invalidate(fmt.Errorf("revalidate shared remote paths: %w", check.unresolved))
		return c.failure
	}
	c.conflicts = check.conflicts
	return ctx.Err()
}

func (c *syncConnection) syncPair(ctx context.Context, pair config.Pair, opts SyncOptions) (*report.FileResult, error) {
	if err := c.ready(ctx); err != nil {
		return remotePairFailure(pair, err)
	}
	if err := c.conflicts[pair.Target]; err != nil {
		return remotePairFailure(pair, err)
	}
	file, err := syncPair(ctx, c.runner, pair, opts.DryRun, opts.Strict)
	if ExitCode(err) == 3 && sshclient.IsTransportFailure(err) {
		c.invalidate(err)
	}
	return file, err
}

func remotePairFailure(pair config.Pair, err error) (*report.FileResult, error) {
	return &report.FileResult{Source: pair.Source, Target: pair.Target, Error: &report.ErrorInfo{Code: 3, Message: err.Error()}}, withCode(3, err)
}

func runsPostWrite(post config.PostWrite, changed bool) bool {
	switch post.Run {
	case "always":
		return true
	case "on_change":
		return changed
	default:
		return false
	}
}

func runPostWrite(ctx context.Context, runner Runner, post config.PostWrite, from int, server *report.ServerResult) error {
	timeout := time.Duration(post.Timeout)
	for i, command := range post.Commands[from-1:] {
		start := time.Now()
		result, err := runner.Run(ctx, command, timeout)
		entry := report.Command{
			Command:    command,
			ExitCode:   result.ExitCode,
			Stdout:     result.Stdout,
			Stderr:     result.Stderr,
			DurationMS: time.Since(start).Milliseconds(),
		}
		if err != nil {
			entry.Error = err.Error()
		}
		server.Commands = append(server.Commands, entry)
		if err != nil || result.ExitCode != 0 {
			return withCode(5, fmt.Errorf("server %s, post_write command %d: %w", server.Name, from+i, commandError(command, result, err)))
		}
	}
	return nil
}

func commandError(command string, result sshclient.CommandResult, err error) error {
	if err != nil {
		return fmt.Errorf("%q: %w", command, err)
	}
	return fmt.Errorf("%q: exit %d: %s", command, result.ExitCode, strings.TrimSpace(result.Stderr))
}

func checkForUpdate(ctx context.Context, opts SyncOptions, cfg *config.Config, rep *report.Report) {
	if !opts.CheckUpdate || opts.Checker == nil || !cfg.Update.CheckEnabled() {
		return
	}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	checker := *opts.Checker
	if opts.DryRun || !cfg.CanUseCache(checker.CachePath) {
		checker.CachePath = ""
	}
	info, err := checker.Check(checkCtx, version.Version)
	if err != nil {
		if opts.Verbose {
			rep.Warnings = append(rep.Warnings, "проверка обновления: "+err.Error())
		}
		return
	}
	if info.Available {
		rep.Update = &report.UpdateInfo{
			Current:   info.Current,
			Latest:    info.Latest,
			Available: true,
		}
	}
}

func reportMoves(moves []domainlist.Move) []report.Move {
	result := make([]report.Move, 0, len(moves))
	for _, move := range moves {
		result = append(result, report.Move{Pattern: move.Pattern, From: move.From, To: move.To})
	}
	return result
}
