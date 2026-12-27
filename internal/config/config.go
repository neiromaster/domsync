package config

import (
	"io/fs"
	"strconv"
	"strings"

	"github.com/neiromaster/domsync/internal/localfile"
)

type Config struct {
	Version int      `yaml:"version"`
	Logging Logging  `yaml:"logging"`
	Update  Update   `yaml:"update"`
	Servers []Server `yaml:"servers"`
	path    string
	paths   localPaths
}

type Server struct {
	Name       string    `yaml:"name"`
	Enabled    *bool     `yaml:"enabled"`
	Host       string    `yaml:"host"`
	Port       int       `yaml:"port"`
	User       string    `yaml:"user"`
	SSHKey     string    `yaml:"ssh_key"`
	KnownHosts string    `yaml:"known_hosts"`
	PostWrite  PostWrite `yaml:"post_write"`
	Files      []Pair    `yaml:"files"`
}

type Pair struct {
	Source         string             `yaml:"source"`
	Target         string             `yaml:"target"`
	OtherSection   string             `yaml:"other_section"`
	Mode           string             `yaml:"mode"`
	Backup         *bool              `yaml:"backup"`
	BackupSuffix   string             `yaml:"backup_suffix"`
	SourceIdentity localfile.Identity `yaml:"-"`
}

type PostWrite struct {
	Run      string   `yaml:"run"`
	Timeout  Duration `yaml:"timeout"`
	Commands []string `yaml:"commands"`
}

type Update struct {
	Check *bool `yaml:"check"`
}

type Logging struct {
	File string `yaml:"file"`
}

func (c *Config) Path() string { return c.path }

type endpoint struct {
	host, user string
	port       int
}

func (s Server) endpoint() endpoint {
	return endpoint{strings.ToLower(s.Host), s.User, s.Port}
}

// RemoteFiles includes all active pairs that can address the same remote files.
func (c *Config) RemoteFiles(s Server) []Pair {
	var pairs []Pair
	key := s.endpoint()
	for _, other := range c.Servers {
		if other.IsEnabled() && other.endpoint() == key {
			pairs = append(pairs, other.Files...)
		}
	}
	return pairs
}

func (s Server) IsEnabled() bool {
	if s.Enabled == nil {
		return true
	}
	return *s.Enabled
}

func (p Pair) BackupEnabled() bool {
	if p.Backup == nil {
		return true
	}
	return *p.Backup
}

func (p Pair) FileMode() fs.FileMode {
	parsed, err := strconv.ParseUint(p.Mode, 8, 32)
	if err != nil {
		return 0
	}
	return fs.FileMode(parsed)
}

func (u Update) CheckEnabled() bool {
	if u.Check == nil {
		return true
	}
	return *u.Check
}
