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
	"syscall"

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

	manualNPM := kind == update.InstallNPM && d.currentGOOS == "windows"
	removed := []string{}
	if command != nil {
		if err := d.verifyOwner(ctx, kind, execPath); err != nil {
			return uninstallFailure(cli, stdout, stderr, 4, "domsync: "+err.Error())
		}
	}
	if cli.DryRun {
		if !manualNPM {
			if _, err := os.Lstat(execPath); err == nil {
				removed = append(removed, execPath)
			}
		}
		return finishUninstall(cli, stdout, stderr, removed, cacheDir)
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
		if manualNPM {
			_, _ = uninstallCache(cacheDir, false)
			return uninstallFailure(cli, stdout, stderr, 4,
				"domsync: запущенный пакет нельзя удалить в Windows; выполните: "+strings.Join(command, " "))
		}
		packageOutput := stdout
		if cli.JSON {
			packageOutput = stderr
		}
		if err := d.runExternal(ctx, packageOutput, stderr, command[0], command[1:]...); err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				_, _ = uninstallCache(cacheDir, false)
				return uninstallFailure(cli, stdout, stderr, 4,
					"domsync: не найден "+command[0]+"; удалите вручную: "+strings.Join(command, " "))
			}
			return uninstallFailure(cli, stdout, stderr, 1, "domsync: "+err.Error())
		}
		if _, err := os.Lstat(execPath); errors.Is(err, fs.ErrNotExist) {
			removed = append(removed, execPath)
		}
	default:
		if err := os.Remove(execPath); err == nil {
			removed = append(removed, execPath)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return uninstallFailure(cli, stdout, stderr, 1, "domsync: "+execPath+": "+err.Error())
		}
	}
	return finishUninstall(cli, stdout, stderr, removed, cacheDir)
}

func finishUninstall(cli CLI, stdout, stderr io.Writer, removed []string, cacheDir string) int {
	cached, err := uninstallCache(cacheDir, cli.DryRun)
	if err != nil {
		return uninstallFailure(cli, stdout, stderr, 1, "domsync: кэш не удалён: "+err.Error())
	}
	return uninstallSuccess(cli, stdout, stderr, append(removed, cached...), cli.DryRun)
}

func uninstallPackageCommand(kind update.InstallKind) []string {
	switch kind {
	case update.InstallBrew:
		return []string{"brew", "uninstall", "--cask", "domsync"}
	case update.InstallNPM:
		return []string{"npm", "uninstall", "-g", "@domsync/domsync"}
	default:
		return nil
	}
}

func uninstallCache(cacheDir string, dryRun bool) ([]string, error) {
	if cacheDir == "" {
		return nil, nil
	}
	cacheDir = filepath.Clean(cacheDir)
	parent, err := os.OpenRoot(filepath.Dir(cacheDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()

	name := filepath.Base(cacheDir)
	info, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cache, err := parent.OpenRoot(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = cache.Close() }()
	opened, err := cache.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return nil, err
	}
	entries, err := fs.ReadDir(cache.FS(), ".")
	if err != nil {
		return nil, err
	}
	var removed []string
	empty := true
	for _, entry := range entries {
		if entry.Name() != "update.json" || !entry.Type().IsRegular() {
			empty = false
			continue
		}
		if !dryRun {
			if err := cache.Remove(entry.Name()); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, err
			}
		}
		removed = append(removed, filepath.Join(cacheDir, entry.Name()))
	}
	if !empty {
		return removed, nil
	}
	if !dryRun {
		current, err := parent.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !os.SameFile(opened, current)) {
			return removed, nil
		}
		if err != nil {
			return nil, err
		}
		if err := removeUninstallCacheDirectory(parent, name); errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTDIR) {
			return removed, nil
		} else if err != nil {
			return nil, err
		}
	}
	return append(removed, cacheDir), nil
}

func removeUninstallCacheDirectory(parent *os.Root, name string) error {
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := unlinkCacheDirectory(dir.Fd(), name); err != nil {
		return &fs.PathError{Op: "rmdir", Path: filepath.Join(parent.Name(), name), Err: err}
	}
	return nil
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
