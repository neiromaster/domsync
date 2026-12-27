package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"
)

const (
	configVersion = 2
	maxConfigSize = 1 << 20
)

var errConfigNotFound = errors.New("config not found: pass --config, set DOMSYNC_CONFIG, or create domsync.yaml")

func Discover(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	if fromEnv := os.Getenv("DOMSYNC_CONFIG"); fromEnv != "" {
		return filepath.Abs(fromEnv)
	}
	const localName = "domsync.yaml"
	if _, err := os.Lstat(localName); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errConfigNotFound
		}
		return "", err
	}
	return filepath.Abs(localName)
}

type validationMode uint8

const (
	syncValidation validationMode = iota
	retryValidation
	retryPreviewValidation
)

type validationScope struct {
	mode   validationMode
	server string
}

func Load(explicit string) (*Config, error) {
	cfg, err := loadShape(explicit, validationScope{mode: syncValidation})
	if err != nil {
		return nil, err
	}
	if err := cfg.validateFilesystem(); err != nil {
		return nil, fmt.Errorf("config %s: %w", cfg.path, err)
	}
	if err := cfg.validatePaths(syncValidation); err != nil {
		return nil, fmt.Errorf("config %s: %w", cfg.path, err)
	}
	return cfg, nil
}

// LoadForRetry validates the complete YAML but needs credentials only for the
// requested SSH connection. A preview never connects or takes the run lock.
func LoadForRetry(explicit, name string, preview bool) (*Config, error) {
	mode := retryValidation
	if preview {
		mode = retryPreviewValidation
	}
	cfg, err := loadShape(explicit, validationScope{mode: mode, server: name})
	if err != nil || mode == retryPreviewValidation {
		return cfg, err
	}
	for i, srv := range cfg.Servers {
		if srv.Name != name || !srv.IsEnabled() {
			continue
		}
		if err := srv.validateSSH(serverLabel(i, srv)); err != nil {
			return nil, fmt.Errorf("config %s: %w", cfg.path, err)
		}
		if err := cfg.validatePaths(mode); err != nil {
			return nil, fmt.Errorf("config %s: %w", cfg.path, err)
		}
	}
	return cfg, nil
}

func loadShape(explicit string, scope validationScope) (*Config, error) {
	configPath, err := Discover(explicit)
	if err != nil {
		return nil, err
	}
	data, err := readConfig(configPath)
	if err != nil {
		return nil, err
	}
	if err := checkVersion(configPath, data); err != nil {
		return nil, err
	}
	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("config %s: file is empty", configPath)
		}
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("config %s: %w", configPath, err)
		}
		return nil, fmt.Errorf("config %s: multiple YAML documents are not supported", configPath)
	}
	cfg.path = configPath
	cfg.applyDefaults()
	if err := cfg.resolvePaths(scope); err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	if err := cfg.validateShape(); err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	return &cfg, nil
}

func readConfig(configPath string) ([]byte, error) {
	file, err := os.Open(configPath) //nolint:gosec // configPath is the user-supplied CLI argument
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", configPath, err)
	}
	if len(data) > maxConfigSize {
		return nil, fmt.Errorf("config %s: larger than %d bytes", configPath, maxConfigSize)
	}
	return data, nil
}

func checkVersion(configPath string, data []byte) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var header struct {
		Version *int `yaml:"version"`
	}
	if err := decoder.Decode(&header); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("config %s: file is empty", configPath)
		}
		return fmt.Errorf("config %s: %w", configPath, err)
	}
	if header.Version == nil {
		return fmt.Errorf("config %s: version is missing; see domsync.example.yaml for the version %d format", configPath, configVersion)
	}
	if *header.Version != configVersion {
		return fmt.Errorf("config %s: version must be %d, got %d; see domsync.example.yaml for the version %d format", configPath, configVersion, *header.Version, configVersion)
	}
	return nil
}
