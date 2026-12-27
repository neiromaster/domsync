package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
)

type commandRunner interface {
	Run(ctx context.Context, command string, timeout time.Duration) (sshclient.CommandResult, error)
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

func runPostWrite(ctx context.Context, runner commandRunner, server string, post config.PostWrite, from int) ([]report.Command, error) {
	commands := make([]report.Command, 0, len(post.Commands)-from+1)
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
		commands = append(commands, entry)
		if err != nil || result.ExitCode != 0 {
			return commands, withCode(5, fmt.Errorf("server %s, post_write command %d: %w", server, from+i, commandError(command, result, err)))
		}
	}
	return commands, nil
}

func commandError(command string, result sshclient.CommandResult, err error) error {
	if err != nil {
		return fmt.Errorf("%q: %w", command, err)
	}
	return fmt.Errorf("%q: exit %d: %s", command, result.ExitCode, strings.TrimSpace(result.Stderr))
}
