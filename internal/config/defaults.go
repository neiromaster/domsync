package config

import "time"

func (c *Config) applyDefaults() {
	for i := range c.Servers {
		server := &c.Servers[i]
		if server.Port == 0 {
			server.Port = 22
		}
		if server.KnownHosts == "" {
			server.KnownHosts = "~/.ssh/known_hosts"
		}
		if server.PostWrite.Run == "" {
			server.PostWrite.Run = "on_change"
		}
		if server.PostWrite.Timeout == 0 {
			server.PostWrite.Timeout = Duration(120 * time.Second)
		}
		for j := range server.Files {
			pair := &server.Files[j]
			if pair.OtherSection == "" {
				pair.OtherSection = "other"
			}
			if pair.Mode == "" {
				pair.Mode = "0644"
			}
			if pair.BackupSuffix == "" {
				pair.BackupSuffix = ".domsync.bak"
			}
		}
	}
}
