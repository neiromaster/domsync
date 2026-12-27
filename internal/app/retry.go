package app

import (
	"context"
	"fmt"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
)

func retryPostWrite(ctx context.Context, cli CLI, dial func(context.Context, config.Server) (Runner, error)) (*report.Report, error) {
	cmd := cli.RetryPostWrite
	cfg, err := config.LoadForRetry(cli.Config, cmd.Server, cli.DryRun)
	if err != nil {
		return nil, err
	}
	for _, srv := range cfg.Servers {
		if srv.Name != cmd.Server {
			continue
		}
		post := srv.PostWrite
		if !srv.IsEnabled() || post.Run == "never" || len(post.Commands) == 0 {
			return nil, fmt.Errorf("server %q has no enabled post_write commands", srv.Name)
		}
		if cmd.From < 1 || cmd.From > len(post.Commands) {
			return nil, fmt.Errorf("--from must be between 1 and %d", len(post.Commands))
		}
		rep := &report.Report{
			OK: true, DryRun: cli.DryRun, Warnings: []string{},
			Servers: []report.ServerResult{{
				Name: srv.Name, Host: srv.Host, OK: true, Files: []report.FileResult{}, Commands: []report.Command{},
			}},
		}
		result := &rep.Servers[0]
		if cli.DryRun {
			for _, command := range post.Commands[cmd.From-1:] {
				result.Commands = append(result.Commands, report.Command{Command: command, Skipped: true})
			}
			return rep, nil
		}
		lock, err := acquireRunLock(config.LockPath(cfg.Path()))
		if err != nil {
			return nil, err
		}
		defer func() { _ = lock.release() }()
		runner, err := dial(ctx, srv)
		if err != nil {
			return nil, withCode(3, err)
		}
		defer func() { _ = runner.Close() }()
		result.Commands, err = runPostWrite(ctx, runner, srv.Name, post, cmd.From)
		if err != nil {
			rep.OK, result.OK = false, false
			return rep, err
		}
		return rep, nil
	}
	return nil, fmt.Errorf("unknown server %q", cmd.Server)
}
