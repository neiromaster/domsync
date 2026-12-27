package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/update"
)

func (d commands) runUninstall(ctx context.Context, cli CLI, stdin io.Reader, stdout, stderr io.Writer) int {
	execPath, err := d.resolveExecutable()
	if err != nil {
		return uninstallFailure(cli, stdout, stderr, 1, "domsync: "+err.Error())
	}
	cacheDir, err := d.userCacheDir()
	if err != nil {
		cacheDir = ""
	}
	kind := d.detectInstall(execPath)
	command := uninstallPackageCommand(kind)

	removed := []string{execPath}
	if cacheDir != "" {
		removed = append(removed, cacheDir)
	}

	if command != nil {
		if err := d.verifyOwner(ctx, kind, execPath); err != nil {
			return uninstallFailure(cli, stdout, stderr, 4, "domsync: "+err.Error())
		}
	}
	if cli.DryRun {
		return uninstallSuccess(cli, stdout, stderr, removed, true)
	}
	if cli.Uninstall == nil || !cli.Uninstall.Yes {
		if !d.isTerminal(stdin) {
			return uninstallFailure(cli, stdout, stderr, 4, "domsync: удаление без вопроса требует --yes")
		}
		fmt.Fprint(stderr, "Удалить domsync и созданные им файлы? [y/N] ")
		if !confirmedByUser(stdin) {
			return uninstallFailure(cli, stdout, stderr, 4, "domsync: удаление отменено")
		}
	}

	switch kind {
	case update.InstallBrew, update.InstallNPM:
		if kind == update.InstallNPM && d.currentGOOS == "windows" {
			_ = removeCacheDir(cacheDir)
			return uninstallFailure(cli, stdout, stderr, 4,
				"domsync: запущенный пакет нельзя удалить в Windows; выполните: "+strings.Join(command, " "))
		}
		packageOutput := stdout
		if cli.JSON {
			packageOutput = stderr
		}
		if err := d.runExternal(ctx, packageOutput, stderr, command[0], command[1:]...); err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				_ = removeCacheDir(cacheDir)
				return uninstallFailure(cli, stdout, stderr, 4,
					"domsync: не найден "+command[0]+"; удалите вручную: "+strings.Join(command, " "))
			}
			return uninstallFailure(cli, stdout, stderr, 1, "domsync: "+err.Error())
		}
	default:
		if err := os.Remove(execPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return uninstallFailure(cli, stdout, stderr, 1, "domsync: "+execPath+": "+err.Error())
		}
	}

	if err := removeCacheDir(cacheDir); err != nil {
		return uninstallFailure(cli, stdout, stderr, 1, "domsync: кэш не удалён: "+err.Error())
	}
	return uninstallSuccess(cli, stdout, stderr, removed, false)
}

func uninstallPackageCommand(kind update.InstallKind) []string {
	switch kind {
	case update.InstallBrew:
		return []string{"brew", "uninstall", "--cask", "--zap", "domsync"}
	case update.InstallNPM:
		return []string{"npm", "uninstall", "-g", "@domsync/domsync"}
	default:
		return nil
	}
}

func removeCacheDir(cacheDir string) error {
	if cacheDir == "" {
		return nil
	}
	return os.RemoveAll(cacheDir)
}

func confirmedByUser(r io.Reader) bool {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "д", "да":
		return true
	default:
		return false
	}
}

func uninstallSuccess(cli CLI, stdout, stderr io.Writer, removed []string, dryRun bool) int {
	if cli.JSON {
		rep := &report.Report{
			OK:       true,
			DryRun:   dryRun,
			Servers:  []report.ServerResult{},
			Warnings: []string{},
			Removed:  removed,
		}
		if err := report.JSON(stdout, rep); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if dryRun {
		fmt.Fprintln(stdout, "Будут удалены:")
	} else {
		fmt.Fprintln(stdout, "Удалено:")
	}
	for _, path := range removed {
		fmt.Fprintf(stdout, "  %s\n", path)
	}
	return 0
}

func uninstallFailure(cli CLI, stdout, stderr io.Writer, code int, message string) int {
	fmt.Fprintln(stderr, message)
	if cli.JSON {
		if err := report.JSON(stdout, report.Failure(code, errors.New(message))); err != nil {
			fmt.Fprintln(stderr, err)
		}
	}
	return code
}

func (d commands) verifyOwner(ctx context.Context, kind update.InstallKind, executable string) error {
	var out bytes.Buffer
	query := []string{"npm", "root", "-g"}
	if kind == update.InstallBrew {
		query = []string{"brew", "--caskroom", "domsync"}
	}
	if err := d.runExternal(ctx, &out, io.Discard, query[0], query[1:]...); err != nil {
		return fmt.Errorf("cannot verify %s installation: %w", query[0], err)
	}
	root := strings.TrimSpace(out.String())
	if !filepath.IsAbs(root) {
		return fmt.Errorf("invalid %s installation root %q", query[0], root)
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, executable)
	if err != nil {
		return err
	}
	pattern := "@domsync/domsync/node_modules/@domsync/*/domsync"
	if d.currentGOOS == "windows" {
		pattern += ".exe"
	}
	if kind == update.InstallBrew {
		pattern = "*/domsync"
	}
	if ok, _ := filepath.Match(filepath.FromSlash(pattern), rel); !ok || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s does not own %s under %s, refusing automatic removal", query[0], executable, root)
	}
	return nil
}
