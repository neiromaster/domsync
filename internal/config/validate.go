package config

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxOtherSectionRunes = 64
	maxServerNameLen     = 32
)

func (c *Config) validateShape() error {
	if len(c.Servers) == 0 {
		return errors.New("servers must not be empty")
	}
	names := make(map[string]string, len(c.Servers))
	sources := make(map[string]string)
	remotePaths := make(map[endpoint]map[string]string)
	for i := range c.Servers {
		server := &c.Servers[i]
		label := serverLabel(i, *server)
		if server.Name == "" {
			return fmt.Errorf("%s.name must not be empty", label)
		}
		if len(server.Name) > maxServerNameLen {
			return fmt.Errorf("%s.name must be at most %d characters, got %d", label, maxServerNameLen, len(server.Name))
		}
		if !validServerName(server.Name) {
			return fmt.Errorf("%s.name must match [a-z0-9][a-z0-9_-]*, got %q", label, server.Name)
		}
		if previous, ok := names[server.Name]; ok {
			return fmt.Errorf("%s.name %q is already used by %s", label, server.Name, previous)
		}
		names[server.Name] = label
		if server.Host == "" {
			return fmt.Errorf("%s.host must not be empty", label)
		}
		if server.User == "" {
			return fmt.Errorf("%s.user must not be empty", label)
		}
		if server.Port < 1 || server.Port > 65535 {
			return fmt.Errorf("%s.port must be between 1 and 65535, got %d", label, server.Port)
		}
		switch server.PostWrite.Run {
		case "on_change", "always", "never":
		default:
			return fmt.Errorf("%s.post_write.run must be one of on_change, always, never; got %q", label, server.PostWrite.Run)
		}
		if server.PostWrite.Timeout <= 0 {
			return fmt.Errorf("%s.post_write.timeout must be positive, got %s", label, time.Duration(server.PostWrite.Timeout))
		}
		if len(server.Files) == 0 {
			return fmt.Errorf("%s.files must not be empty", label)
		}
		// Parked servers still need internal consistency but reserve no active paths.
		key := server.endpoint()
		targets := remotePaths[key]
		if !server.IsEnabled() || targets == nil {
			targets = make(map[string]string, len(server.Files))
			if server.IsEnabled() {
				remotePaths[key] = targets
			}
		}
		for j := range server.Files {
			pairLabel := fmt.Sprintf("%s.files[%d]", label, j)
			if err := validatePair(pairLabel, server.Files[j]); err != nil {
				return err
			}
			pair := server.Files[j]
			if previous, ok := sources[pair.Source]; ok {
				return fmt.Errorf("%s.source %q is already used by %s", pairLabel, pair.Source, previous)
			}
			sources[pair.Source] = pairLabel + ".source"
			if previous, ok := targets[pair.Target]; ok {
				return fmt.Errorf("%s.target %q is already used by %s", pairLabel, pair.Target, previous)
			}
			targets[pair.Target] = pairLabel + ".target"
			if pair.BackupEnabled() {
				backup := pair.Target + pair.BackupSuffix
				if prev, ok := targets[backup]; ok {
					return fmt.Errorf("%s.backup %q is already used by %s", pairLabel, backup, prev)
				}
				targets[backup] = pairLabel + ".backup"
			}
		}
	}
	return nil
}

func validatePair(label string, pair Pair) error {
	if pair.Source == "" {
		return fmt.Errorf("%s.source must not be empty", label)
	}
	if !path.IsAbs(pair.Target) {
		return fmt.Errorf("%s.target must be absolute, got %q", label, pair.Target)
	}
	if strings.HasSuffix(pair.Target, "/") {
		return fmt.Errorf("%s.target must not end with '/', got %q", label, pair.Target)
	}
	if path.Clean(pair.Target) != pair.Target || strings.ContainsAny(pair.Target, "\x00\r\n") {
		return fmt.Errorf("%s.target must be a clean path without line breaks or NUL", label)
	}
	if pair.BackupEnabled() && strings.ContainsAny(pair.BackupSuffix, "/\x00\r\n") {
		return fmt.Errorf("%s.backup_suffix must be a filename suffix", label)
	}
	if strings.TrimSpace(pair.OtherSection) != pair.OtherSection {
		return fmt.Errorf("%s.other_section must not have surrounding whitespace", label)
	}
	if pair.OtherSection == "" {
		return fmt.Errorf("%s.other_section must not be empty", label)
	}
	if strings.ContainsAny(pair.OtherSection, "[]") {
		return fmt.Errorf("%s.other_section must not contain '[' or ']', got %q", label, pair.OtherSection)
	}
	if utf8.RuneCountInString(pair.OtherSection) > maxOtherSectionRunes {
		return fmt.Errorf("%s.other_section must be at most %d runes, got %d", label, maxOtherSectionRunes, utf8.RuneCountInString(pair.OtherSection))
	}
	for _, r := range pair.OtherSection {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s.other_section must not contain control characters, got %q", label, pair.OtherSection)
		}
	}
	mode, err := strconv.ParseUint(pair.Mode, 8, 32)
	if err != nil || mode == 0 || mode > 0o777 {
		return fmt.Errorf("%s.mode must be octal between 0001 and 0777, got %q", label, pair.Mode)
	}
	return nil
}

func serverLabel(index int, server Server) string {
	if server.Name == "" {
		return fmt.Sprintf("servers[%d]", index)
	}
	return fmt.Sprintf("servers[%d] (%s)", index, server.Name)
}

func validServerName(name string) bool {
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case (r == '-' || r == '_') && i > 0:
		default:
			return false
		}
	}
	return name != ""
}
