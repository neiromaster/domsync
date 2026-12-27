package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/domainlist"
	"github.com/neiromaster/domsync/internal/localfile"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
)

func syncPair(ctx context.Context, runner Runner, pair config.Pair, dryRun, strict bool) (*report.FileResult, error) {
	result := &report.FileResult{
		Source:   pair.Source,
		Target:   pair.Target,
		Warnings: []string{},
	}
	fail := func(code int, err error) (*report.FileResult, error) {
		result.OK = false
		result.Error = &report.ErrorInfo{Code: code, Message: err.Error()}
		return result, withCode(code, err)
	}

	localBytes, err := pair.SourceIdentity.Read(maxLocalSize)
	if err != nil {
		return fail(1, err)
	}
	localFile, err := domainlist.ParseLocal(localBytes, pair.Source)
	if err != nil {
		return fail(2, err)
	}
	prepared, err := localFile.Prepare()
	if err != nil {
		return fail(2, err)
	}
	remoteBytes, err := readRemote(ctx, runner, pair.Target)
	if err != nil {
		return fail(3, err)
	}
	plan, err := prepared.BuildPlan(remoteBytes, pair.Target, pair.OtherSection)
	if err != nil {
		return fail(2, err)
	}
	result.Warnings = plan.Warnings
	if strict && len(plan.Warnings) > 0 {
		return fail(2, errors.New(strings.Join(plan.Warnings, "; ")))
	}

	renderedRemote := domainlist.RenderRemote(plan)
	renderedLocal := domainlist.RenderLocal(plan)
	if len(renderedLocal) > maxLocalSize || len(renderedRemote) > maxLocalSize {
		return fail(2, fmt.Errorf("merged file exceeds %d bytes", maxLocalSize))
	}
	change := pairChange{
		beforeLocal: localBytes, beforeRemote: remoteBytes,
		local: renderedLocal, remote: renderedRemote,
		localChanged:  !bytes.Equal(renderedLocal, localBytes),
		remoteChanged: !bytes.Equal(renderedRemote, remoteBytes),
	}

	result.OK = true
	result.Changed = dryRun && (change.remoteChanged || change.localChanged)
	result.Total = plan.Count()
	result.Sections = plan.SectionCount()
	result.Router = &report.FileDelta{
		Path:    pair.Target,
		Changed: change.remoteChanged,
		Skipped: dryRun && change.remoteChanged,
		Added:   plan.RouterAdded,
		Removed: plan.RouterRemoved,
	}
	result.Local = &report.FileDelta{
		Path:    pair.Source,
		Changed: change.localChanged,
		Skipped: dryRun && change.localChanged,
		Added:   plan.LocalAdded,
		Removed: plan.LocalRemoved,
		Moved:   reportMoves(plan.LocalMoved),
	}
	if dryRun || (!change.remoteChanged && !change.localChanged) {
		return result, nil
	}
	applied, err := change.apply(ctx, runner, pair)
	result.Router.Written = applied.remoteWritten
	result.Router.Backup = applied.remoteWrite.BackupPath
	result.Router.Unverified = applied.remoteWrite.Unverified
	result.Local.Written = applied.localWritten
	result.Changed = applied.remoteWritten || applied.localWritten
	if err != nil {
		return fail(ExitCode(err), err)
	}
	return result, nil
}

type pairChange struct {
	beforeLocal, beforeRemote   []byte
	local, remote               []byte
	localChanged, remoteChanged bool
}

type applyResult struct {
	localWritten, remoteWritten bool
	remoteWrite                 sshclient.WriteResult
}

func readRemote(ctx context.Context, r Runner, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := r.ReadFile(ctx, path)
	if errors.Is(err, sshclient.ErrNotExist) {
		return nil, nil
	}
	if data == nil && err == nil {
		return []byte{}, nil
	}
	return data, err
}

func sameSnapshot(before, now []byte) bool {
	return (before == nil) == (now == nil) && bytes.Equal(before, now)
}

func (c pairChange) apply(ctx context.Context, runner Runner, pair config.Pair) (applyResult, error) {
	var result applyResult
	remote, err := readRemote(ctx, runner, pair.Target)
	if err != nil {
		return result, withCode(3, err)
	}
	if !sameSnapshot(c.beforeRemote, remote) {
		return result, withCode(3, fmt.Errorf("%s changed during sync", pair.Target))
	}
	var staged *localfile.StagedWrite
	if c.localChanged {
		staged, err = pair.SourceIdentity.StageWrite(c.local)
		if err != nil {
			return result, withCode(1, err)
		}
		defer staged.Cleanup()
	}
	if err := checkLocal(pair, c.beforeLocal); err != nil {
		return result, withCode(1, err)
	}
	if c.remoteChanged {
		if err := ctx.Err(); err != nil {
			return result, withCode(3, err)
		}
		written, err := runner.WriteFileAtomic(ctx, pair.Target, c.remote, sshclient.WriteOptions{
			Expected:     c.beforeRemote,
			Mode:         pair.FileMode(),
			Backup:       pair.BackupEnabled(),
			BackupSuffix: pair.BackupSuffix,
		})
		result.remoteWrite = written
		if err != nil {
			return result, withCode(3, err)
		}
		result.remoteWritten = true
	}
	if staged != nil {
		if result.remoteWritten {
			if err := checkLocal(pair, c.beforeLocal); err != nil {
				return result, withCode(1, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return result, withCode(3, err)
		}
		if err := staged.Commit(); err != nil {
			return result, withCode(1, err)
		}
		result.localWritten = true
	}
	return result, nil
}

func checkLocal(pair config.Pair, expected []byte) error {
	now, err := pair.SourceIdentity.Read(maxLocalSize)
	if err != nil {
		return err
	}
	if !sameSnapshot(expected, now) {
		return fmt.Errorf("%s changed during sync", pair.Source)
	}
	return pair.SourceIdentity.Check()
}

type remotePathCheck struct {
	conflicts         map[string]error
	unresolved        error
	interruptedTarget string
}

type batchPathResolver interface {
	ResolvePaths(context.Context, []sshclient.PathRequest) ([]sshclient.PathResolution, error)
}

func pathRequests(pair config.Pair) []sshclient.PathRequest {
	paths := []sshclient.PathRequest{{Path: pair.Target}}
	if pair.BackupEnabled() {
		paths = append(paths, sshclient.PathRequest{Path: pair.Target + pair.BackupSuffix, Backup: true})
	}
	return paths
}

func remoteConflicts(ctx context.Context, r Runner, pairs []config.Pair) remotePathCheck {
	resolve := r.ResolvePath
	if batch, ok := r.(batchPathResolver); ok {
		var paths []sshclient.PathRequest
		for _, pair := range pairs {
			paths = append(paths, pathRequests(pair)...)
		}
		results, err := batch.ResolvePaths(ctx, paths)
		if (err == nil && len(results) != len(paths)) || (err != nil && len(results) >= len(paths)) {
			err = fmt.Errorf("invalid SSH path resolution count: %d of %d", len(results), len(paths))
		}
		if err != nil && !sshclient.IsTransportFailure(err) {
			results = nil
		}
		resolve = func(context.Context, string, bool) (string, error) {
			if len(results) == 0 {
				return "", err
			}
			result := results[0]
			results = results[1:]
			return result.Real, result.Err
		}
	}
	check := remotePathCheck{conflicts: make(map[string]error)}
	seen := make(map[string]string)
	for _, pair := range pairs {
		for _, request := range pathRequests(pair) {
			path := request.Path
			if err := ctx.Err(); err != nil {
				check.unresolved = err
				return check
			}
			real, err := resolve(ctx, path, request.Backup)
			if err != nil {
				check.conflicts[pair.Target] = err
				if check.unresolved == nil {
					check.unresolved = fmt.Errorf("resolve remote path %q: %w", path, err)
				}
				if sshclient.IsTransportFailure(err) {
					check.interruptedTarget = pair.Target
					return check
				}
				continue
			}
			if prev, ok := seen[real]; ok {
				if prev == pair.Target {
					check.conflicts[pair.Target] = fmt.Errorf("target %q and its backup share remote path %q", pair.Target, real)
					continue
				}
				conflict := fmt.Errorf("targets %q and %q share remote path %q", prev, pair.Target, real)
				check.conflicts[prev], check.conflicts[pair.Target] = conflict, conflict
			}
			seen[real] = pair.Target
		}
	}
	return check
}
