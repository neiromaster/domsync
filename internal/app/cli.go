package app

type CLI struct {
	Config        string `help:"Path to config file."`
	Verbose       bool   `short:"v" help:"Verbose output."`
	Quiet         bool   `short:"q" help:"Only errors."`
	JSON          bool   `help:"Machine-readable output."`
	Strict        bool   `help:"Treat local warnings as errors."`
	DryRun        bool   `name:"dry-run" help:"Compute and report without writing."`
	NoUpdateCheck bool   `name:"no-update-check" help:"Skip the update check."`
	Version       bool   `name:"version" help:"Print version and exit."`
	Help          bool   `short:"h" help:"Show help and exit."`

	Update         *UpdateCmd         `cmd:"" help:"Update domsync to the latest release."`
	Validate       *ValidateCmd       `cmd:"" help:"Validate the configuration and the local list without connecting to the router."`
	RetryPostWrite *RetryPostWriteCmd `cmd:"" name:"retry-post-write" help:"Run post-write commands on one server without syncing files."`
	Uninstall      *UninstallCmd      `cmd:"" help:"Remove domsync and the files it created."`
}

type RetryPostWriteCmd struct {
	Server string `arg:"" help:"Configured server name."`
	From   int    `default:"1" help:"First command to run (1-based)."`
}

type UpdateCmd struct {
	Check            bool `help:"Only check for a newer version."`
	RequireSignature bool `help:"Require cosign to verify the release signature before installing."`
}

type ValidateCmd struct{}

type UninstallCmd struct {
	Yes bool `help:"Do not ask for confirmation."`
}

func (c *CLI) Run() error {
	return nil
}
