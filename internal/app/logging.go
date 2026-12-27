package app

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/neiromaster/domsync/internal/config"
	"github.com/neiromaster/domsync/internal/report"
)

func appendLog(cfg *config.Config, rep *report.Report) error {
	if cfg.Logging.File == "" {
		return nil
	}
	file, err := os.OpenFile(cfg.Logging.File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // log file stays group/world-readable by design
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	_, err = file.WriteString(logLine(rep))
	return err
}

func logLine(rep *report.Report) string {
	counts := sumDeltas(rep)
	fields := []string{
		time.Now().Format(time.RFC3339),
		"ok=" + strconv.FormatBool(rep.OK),
		"changed=" + strconv.FormatBool(rep.Changed),
		"total=" + strconv.Itoa(rep.Total),
		"sections=" + strconv.Itoa(rep.Sections),
		"servers=" + serverFlags(rep),
		"router_added=" + strconv.Itoa(counts.routerAdded),
		"router_removed=" + strconv.Itoa(counts.routerRemoved),
		"local_added=" + strconv.Itoa(counts.localAdded),
		"local_removed=" + strconv.Itoa(counts.localRemoved),
		"moved=" + strconv.Itoa(counts.moved),
		"commands=" + strconv.Itoa(counts.commands),
	}
	return strings.Join(fields, " ") + "\n"
}

type deltaCounts struct {
	routerAdded   int
	routerRemoved int
	localAdded    int
	localRemoved  int
	moved         int
	commands      int
}

func sumDeltas(rep *report.Report) deltaCounts {
	var counts deltaCounts
	for _, server := range rep.Servers {
		for _, command := range server.Commands {
			if !command.Skipped {
				counts.commands++
			}
		}
		for _, file := range server.Files {
			if file.Router != nil && file.Router.Written {
				counts.routerAdded += len(file.Router.Added)
				counts.routerRemoved += len(file.Router.Removed)
			}
			if file.Local != nil && file.Local.Written {
				counts.localAdded += len(file.Local.Added)
				counts.localRemoved += len(file.Local.Removed)
				counts.moved += len(file.Local.Moved)
			}
		}
	}
	return counts
}

func serverFlags(rep *report.Report) string {
	flags := make([]string, 0, len(rep.Servers))
	for _, server := range rep.Servers {
		state := "ok"
		switch {
		case server.Skipped:
			state = "skipped"
		case !server.OK:
			state = "fail"
		}
		flags = append(flags, server.Name+"="+state)
	}
	return strings.Join(flags, ",")
}
