package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type AppConfig struct {
	Listen  string `json:"listen"`
	Workers int    `json:"workers"`
}

func DefaultAppConfig() AppConfig {
	return AppConfig{Listen: DefaultListen, Workers: DefaultWorkers}
}

func ConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "config.json")
}

func LoadAppConfig(dataDir string) (AppConfig, error) {
	cfg := DefaultAppConfig()
	b, err := os.ReadFile(ConfigPath(dataDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config: %w", err)
	}
	if strings.TrimSpace(string(b)) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return DefaultAppConfig(), fmt.Errorf("parse config.json: %w", err)
	}
	// normalize defaults
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = DefaultListen
	}
	if cfg.Workers == 0 {
		cfg.Workers = DefaultWorkers
	}
	if err := ValidateAppConfig(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func SaveAppConfig(dataDir string, cfg AppConfig) error {
	if err := EnsureDataDir(dataDir); err != nil {
		return err
	}
	if err := ValidateAppConfig(cfg); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	b = append(b, '\n')
	path := ConfigPath(dataDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

func ValidateAppConfig(cfg AppConfig) error {
	if strings.TrimSpace(cfg.Listen) == "" {
		return errors.New("listen address is required")
	}
	if err := ValidateWorkers(cfg.Workers); err != nil {
		return err
	}
	return nil
}

func SetAppConfigValue(cfg AppConfig, key, value string) (AppConfig, error) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "listen":
		cfg.Listen = strings.TrimSpace(value)
	case "port":
		p := strings.TrimSpace(value)
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n < 1 || n > 65535 {
			return cfg, fmt.Errorf("invalid port %q", value)
		}
		host := "127.0.0.1"
		if parts := strings.Split(cfg.Listen, ":"); len(parts) > 1 {
			host = strings.Join(parts[:len(parts)-1], ":")
			if host == "" {
				host = "127.0.0.1"
			}
		}
		cfg.Listen = fmt.Sprintf("%s:%d", host, n)
	case "workers":
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(value), "%d", &n); err != nil {
			return cfg, fmt.Errorf("invalid workers value %q", value)
		}
		cfg.Workers = n
	default:
		return cfg, fmt.Errorf("unknown config key %q (supported: listen, port, workers)", key)
	}
	if err := ValidateAppConfig(cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}
