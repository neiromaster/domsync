package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/domainlist"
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
	remote, err := domainlist.ParseRemote(remoteBytes, pair.Target)
	if err != nil {
		return fail(2, err)
	}
	plan, err := prepared.BuildPlan(remote, pair.OtherSection)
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
	routerChanged := !bytes.Equal(renderedRemote, remoteBytes)
	localChanged := !bytes.Equal(renderedLocal, localBytes)

	result.OK = true
	result.Changed = dryRun && (routerChanged || localChanged)
	result.Total = plan.Count()
	result.Sections = plan.SectionCount()
	result.Router = &report.FileDelta{
		Path:    pair.Target,
		Changed: routerChanged,
		Skipped: dryRun && routerChanged,
		Added:   plan.RouterAdded,
		Removed: plan.RouterRemoved,
	}
	result.Local = &report.FileDelta{
		Path:    pair.Source,
		Changed: localChanged,
		Skipped: dryRun && localChanged,
		Added:   plan.LocalAdded,
		Removed: plan.LocalRemoved,
		Moved:   reportMoves(plan.LocalMoved),
	}
	if dryRun || (!routerChanged && !localChanged) {
		return result, nil
	}
	change := pairChange{beforeLocal: localBytes, beforeRemote: remoteBytes, local: renderedLocal, remote: renderedRemote}
	err = change.apply(ctx, runner, pair, result)
	result.Changed = result.Router.Written || result.Local.Written
	if err != nil {
		return fail(ExitCode(err), err)
	}
	return result, nil
}

type pairChange struct {
	beforeLocal, beforeRemote []byte
	local, remote             []byte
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

func (c pairChange) apply(ctx context.Context, runner Runner, pair config.Pair, result *report.FileResult) error {
	remote, err := readRemote(ctx, runner, pair.Target)
	if err != nil {
		return withCode(3, err)
	}
	if !sameSnapshot(c.beforeRemote, remote) {
		return withCode(3, fmt.Errorf("%s changed during sync", pair.Target))
	}
	var staged *stagedLocal
	if result.Local.Changed {
		staged, err = stageLocal(pair.SourceIdentity, c.local)
		if err != nil {
			return withCode(1, err)
		}
		defer staged.cleanup()
	}
	if err := checkLocal(pair, c.beforeLocal); err != nil {
		return withCode(1, err)
	}
	if result.Router.Changed {
		if err := ctx.Err(); err != nil {
			return withCode(3, err)
		}
		written, err := runner.WriteFileAtomic(ctx, pair.Target, c.remote, sshclient.WriteOptions{
			Expected:     c.beforeRemote,
			Mode:         pair.FileMode(),
			Backup:       pair.BackupEnabled(),
			BackupSuffix: pair.BackupSuffix,
		})
		result.Router.Backup = written.BackupPath
		result.Router.Unverified = written.Unverified
		if err != nil {
			return withCode(3, err)
		}
		result.Router.Written = true
	}
	if staged != nil {
		if result.Router.Written {
			if err := checkLocal(pair, c.beforeLocal); err != nil {
				return withCode(1, err)
			}
		}
		if err := ctx.Err(); err != nil {
			return withCode(3, err)
		}
		if err := staged.commit(); err != nil {
			return withCode(1, err)
		}
		result.Local.Written = true
	}
	return nil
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

func remoteConflicts(ctx context.Context, r Runner, pairs []config.Pair) remotePathCheck {
	check := remotePathCheck{conflicts: make(map[string]error)}
	seen := make(map[string]string)
	for _, pair := range pairs {
		paths := []string{pair.Target}
		if pair.BackupEnabled() {
			paths = append(paths, pair.Target+pair.BackupSuffix)
		}
		for i, path := range paths {
			if err := ctx.Err(); err != nil {
				check.unresolved = err
				return check
			}
			real, err := r.ResolvePath(ctx, path, i > 0)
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
