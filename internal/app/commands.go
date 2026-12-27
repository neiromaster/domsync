package app

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"

	"github.com/neiromaster/domsync/internal/update"
	"golang.org/x/term"
)

type commands struct {
	resolveExecutable func() (string, error)
	userCacheDir      func() (string, error)
	currentGOOS       string
	isTerminal        func(io.Reader) bool
	runExternal       func(context.Context, io.Writer, io.Writer, string, ...string) error
	detectInstall     func(string) update.InstallKind
	newChecker        func() *update.Checker
	applyUpdate       func(context.Context, update.ApplyOptions) (string, error)
}

func defaultCommands() commands {
	return commands{
		resolveExecutable: update.ResolveExecutable,
		userCacheDir:      update.CacheDir,
		currentGOOS:       runtime.GOOS,
		detectInstall:     update.DetectInstall,
		newChecker:        update.NewChecker,
		applyUpdate:       update.Apply,
		isTerminal: func(r io.Reader) bool {
			file, ok := r.(*os.File)
			return ok && term.IsTerminal(int(file.Fd()))
		},
		runExternal: func(ctx context.Context, stdout, stderr io.Writer, name string, args ...string) error {
			command := exec.CommandContext(ctx, name, args...) //nolint:gosec // the command comes from a fixed table of package managers
			command.Stdout = stdout
			command.Stderr = stderr
			return command.Run()
		},
	}
}
