package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neiromaster/domsync/internal/localfile"
)

type homeResolution uint8

const (
	allowMissingHome homeResolution = iota
	requireHome
)

func (c *Config) resolvePaths(scope validationScope) error {
	base := filepath.Dir(c.path)
	syncing := scope.mode == syncValidation
	for i := range c.Servers {
		server := &c.Servers[i]
		label := serverLabel(i, *server)
		sshHome := allowMissingHome
		if server.IsEnabled() && (syncing || (scope.mode == retryValidation && scope.server == server.Name)) {
			sshHome = requireHome
		}
		for _, field := range []struct {
			name  string
			value *string
		}{
			{"ssh_key", &server.SSHKey},
			{"known_hosts", &server.KnownHosts},
		} {
			resolved, err := expandPath(base, *field.value, sshHome)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", label, field.name, err)
			}
			*field.value = resolved
		}
		sourceHome := allowMissingHome
		if syncing && server.IsEnabled() {
			sourceHome = requireHome
		}
		for j := range server.Files {
			resolved, err := expandPath(base, server.Files[j].Source, sourceHome)
			if err != nil {
				return fmt.Errorf("%s.files[%d].source: %w", label, j, err)
			}
			server.Files[j].Source = resolved
		}
	}
	logHome := allowMissingHome
	if syncing {
		logHome = requireHome
	}
	resolved, err := expandPath(base, c.Logging.File, logHome)
	if err != nil {
		return fmt.Errorf("logging.file: %w", err)
	}
	c.Logging.File = resolved
	return nil
}

func expandPath(base, value string, homeMode homeResolution) (string, error) {
	if value == "" {
		return "", nil
	}
	if value == "~" || strings.HasPrefix(value, "~/") {
		home, err := os.UserHomeDir()
		if err != nil && homeMode == allowMissingHome {
			// Preserve the spelling for schema checks, never use it relative to cwd.
			return value, nil
		}
		if err != nil {
			return "", fmt.Errorf("resolve %q: %w", value, err)
		}
		if value == "~" {
			return home, nil
		}
		return filepath.Join(home, value[2:]), nil
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value), nil
	}
	return filepath.Join(base, value), nil
}

func (server Server) validateSSH(label string) error {
	if server.SSHKey != "" {
		if err := requireRegularFile(label+".ssh_key", server.SSHKey); err != nil {
			return err
		}
	} else if os.Getenv("SSH_AUTH_SOCK") == "" {
		return fmt.Errorf("%s.ssh_key is empty and SSH_AUTH_SOCK is not set", label)
	}
	return requireRegularFile(label+".known_hosts", server.KnownHosts)
}

func (c *Config) validateFilesystem() error {
	for i := range c.Servers {
		server := &c.Servers[i]
		if !server.IsEnabled() {
			continue
		}
		label := serverLabel(i, *server)
		if err := server.validateSSH(label); err != nil {
			return err
		}
		for j := range server.Files {
			pair := &server.Files[j]
			id, err := localfile.Inspect(pair.Source)
			if err != nil {
				return fmt.Errorf("%s.files[%d].source %q: %w", label, j, pair.Source, err)
			}
			pair.SourceIdentity = id
		}
	}
	return nil
}

func requireRegularFile(key, name string) error {
	info, err := os.Stat(name)
	if err != nil {
		return fmt.Errorf("%s %q: %w", key, name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s %q is not a regular file", key, name)
	}
	return nil
}
