package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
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
	checkForUpdate(ctx, opts, cfg, rep)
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

	runner, err := dial(ctx, srv)
	if err != nil {
		result.OK = false
		result.SkippedPairs = len(srv.Files)
		result.Error = &report.ErrorInfo{Code: 3, Message: err.Error()}
		return result, withCode(3, err)
	}
	defer func() { _ = runner.Close() }()

	var firstErr error
	conflicts := remoteConflicts(ctx, runner, remoteFiles)
	for _, pair := range srv.Files {
		var file *report.FileResult
		err := conflicts[pair.Target]
		if err != nil {
			file = &report.FileResult{Source: pair.Source, Target: pair.Target, Error: &report.ErrorInfo{Code: 3, Message: err.Error()}}
			err = withCode(3, err)
		} else {
			file, err = syncPair(ctx, runner, pair, opts.DryRun, opts.Strict)
		}
		result.Files = append(result.Files, *file)
		result.Changed = result.Changed || file.Changed
		if err != nil {
			result.OK = false
			if firstErr == nil {
				firstErr = err
			}
		}
	}

	if !opts.DryRun && runsPostWrite(srv.PostWrite, result.Changed) {
		if err := runPostWrite(ctx, runner, srv.PostWrite, 1, &result); err != nil {
			result.OK = false
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return result, firstErr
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

func readLocal(path string) ([]byte, error) {
	file, err := os.Open(path) //nolint:gosec // path is the user-configured domain list location
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxLocalSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLocalSize {
		return nil, fmt.Errorf("%s: larger than %d bytes", path, maxLocalSize)
	}
	return data, nil
}

func reportMoves(moves []domainlist.Move) []report.Move {
	result := make([]report.Move, 0, len(moves))
	for _, move := range moves {
		result = append(result, report.Move{Pattern: move.Pattern, From: move.From, To: move.To})
	}
	return result
}
