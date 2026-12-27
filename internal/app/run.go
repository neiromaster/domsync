package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/alecthomas/kong"
	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
	"github.com/neiromaster/domsync/internal/sshclient"
	"github.com/neiromaster/domsync/internal/update"
	"github.com/neiromaster/domsync/internal/version"
	"golang.org/x/term"
)

func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return defaultCommands().run(args, stdin, stdout, stderr)
}

func (d commands) run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cli CLI
	parser, err := kong.New(&cli,
		kong.Name("domsync"),
		kong.Description("Sync local domain lists to rule-provider files on your servers."),
		kong.Writers(stdout, stderr),
		kong.NoDefaultHelp(),
	)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, err := parser.Parse(args)
	if err != nil {
		// Kong validates required positional arguments before we print help.
		var parseErr *kong.ParseError
		if !cli.Help || !errors.As(err, &parseErr) || parseErr.Context == nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		ctx = parseErr.Context
	}
	if cli.Help {
		if err := ctx.PrintUsage(false); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if cli.Version {
		fmt.Fprintf(stdout, "domsync %s\n", version.String())
		return 0
	}
	switch ctx.Command() {
	case "update":
		return d.runUpdate(context.Background(), cli, stdout, stderr)
	case "validate":
		return runValidate(cli, stdout, stderr)
	case "uninstall":
		return d.runUninstall(context.Background(), cli, stdin, stdout, stderr)
	case "retry-post-write <server>":
		rep, err := retryPostWrite(context.Background(), cli, dialConfig)
		return writeRunResult(cli, stdout, stderr, rep, err)
	case "":
		return d.runSync(context.Background(), cli, stdout, stderr)
	default:
		fmt.Fprintln(stderr, "unknown command:", ctx.Command())
		return 1
	}
}

func (d commands) runSync(ctx context.Context, cli CLI, stdout, stderr io.Writer) int {
	var checker *update.Checker
	if !cli.NoUpdateCheck {
		checker = d.newChecker()
	}
	rep, err := Sync(ctx, SyncOptions{
		ConfigPath:  cli.Config,
		Strict:      cli.Strict,
		DryRun:      cli.DryRun,
		CheckUpdate: !cli.NoUpdateCheck,
		Verbose:     cli.Verbose,
		Checker:     checker,
	}, dialConfig)
	return writeRunResult(cli, stdout, stderr, rep, err)
}

func writeRunResult(cli CLI, stdout, stderr io.Writer, rep *report.Report, err error) int {
	if err != nil {
		code := ExitCode(err)
		if rep == nil {
			rep = report.Failure(code, err)
		} else {
			rep.OK = false
			if isRunLevel(err) {
				rep.Error = &report.ErrorInfo{Code: code, Message: err.Error()}
			}
		}
		if cli.JSON {
			writeJSONResult(stdout, stderr, rep)
		} else if !cli.Quiet {
			report.Human(stderr, rep)
		}
		fmt.Fprintln(stderr, "domsync:", err)
		return code
	}
	if cli.JSON {
		return writeJSONResult(stdout, stderr, rep)
	}
	if !cli.Quiet {
		report.Human(stdout, rep)
		if rep.Update != nil && rep.Update.Available {
			fmt.Fprintf(stderr, "domsync: доступна %s (у вас %s). Обновление: domsync update\n",
				rep.Update.Latest, rep.Update.Current)
		}
	}
	return 0
}

func writeJSONResult(stdout, stderr io.Writer, result any) int {
	var err error
	if rep, ok := result.(*report.Report); ok {
		err = report.JSON(stdout, rep)
	} else {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		err = encoder.Encode(result)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func writeCommandFailure(cli CLI, stdout, stderr io.Writer, code int, message string) int {
	var payload any
	if cli.JSON {
		payload = report.Failure(code, errors.New(message))
	}
	return emitCommandFailure(stdout, stderr, code, message, payload, false)
}

func emitCommandFailure(stdout, stderr io.Writer, code int, message string, payload any, jsonFirst bool) int {
	if payload != nil && jsonFirst {
		writeJSONResult(stdout, stderr, payload)
	}
	fmt.Fprintln(stderr, message)
	if payload != nil && !jsonFirst {
		writeJSONResult(stdout, stderr, payload)
	}
	return code
}

func dialConfig(ctx context.Context, srv config.Server) (Runner, error) {
	return sshclient.Dial(ctx, sshclient.Options{
		Host:       srv.Host,
		Port:       srv.Port,
		User:       srv.User,
		KeyPath:    srv.SSHKey,
		KnownHosts: srv.KnownHosts,
		Passphrase: passphraseFromTerminal(),
		Timeout:    10 * time.Second,
	})
}

func passphraseFromTerminal() func() (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return func() (string, error) {
		fmt.Fprint(os.Stderr, "Ключевая фраза: ")
		defer fmt.Fprintln(os.Stderr)
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		return string(password), err
	}
}
