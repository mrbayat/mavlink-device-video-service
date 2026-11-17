package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the runtime configuration for video-control (Phase 1 skeleton).
type Config struct {
	Listen          string        `yaml:"listen"`
	MediaMTXAPIURL  string        `yaml:"mediamtx_api_url"`
	LogLevel        string        `yaml:"log_level"`
	MediaMTXTimeout time.Duration `yaml:"-"`
	ShutdownTimeout time.Duration `yaml:"-"`

	MediaMTXTimeoutRaw string `yaml:"mediamtx_timeout"`
	ShutdownTimeoutRaw string `yaml:"shutdown_timeout"`
}

// Load reads YAML from path (optional), applies defaults, then env overrides, then validates.
func Load(path string) (*Config, error) {
	cfg := defaults()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	applyEnv(cfg)
	if err := cfg.finalize(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func defaults() *Config {
	return &Config{
		Listen:             ":8088",
		MediaMTXAPIURL:     "http://127.0.0.1:9997",
		LogLevel:           "info",
		MediaMTXTimeoutRaw: "2s",
		ShutdownTimeoutRaw: "10s",
	}
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("VIDEO_CONTROL_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := os.Getenv("VIDEO_CONTROL_MEDIAMTX_API_URL"); v != "" {
		cfg.MediaMTXAPIURL = v
	}
	if v := os.Getenv("VIDEO_CONTROL_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
	if v := os.Getenv("VIDEO_CONTROL_MEDIAMTX_TIMEOUT"); v != "" {
		cfg.MediaMTXTimeoutRaw = v
	}
	if v := os.Getenv("VIDEO_CONTROL_SHUTDOWN_TIMEOUT"); v != "" {
		cfg.ShutdownTimeoutRaw = v
	}
}

func (c *Config) finalize() error {
	var err error
	c.MediaMTXTimeout, err = time.ParseDuration(c.MediaMTXTimeoutRaw)
	if err != nil {
		return fmt.Errorf("mediamtx_timeout: %w", err)
	}
	c.ShutdownTimeout, err = time.ParseDuration(c.ShutdownTimeoutRaw)
	if err != nil {
		return fmt.Errorf("shutdown_timeout: %w", err)
	}
	return nil
}

// Validate fails fast with a clear error if required fields are missing or invalid.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return fmt.Errorf("listen must not be empty")
	}
	u := strings.TrimSpace(c.MediaMTXAPIURL)
	if u == "" {
		return fmt.Errorf("mediamtx_api_url must not be empty")
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("mediamtx_api_url must start with http:// or https://")
	}
	switch strings.ToLower(strings.TrimSpace(c.LogLevel)) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log_level must be one of debug, info, warn, error")
	}
	if c.MediaMTXTimeout <= 0 {
		return fmt.Errorf("mediamtx_timeout must be > 0")
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown_timeout must be > 0")
	}
	return nil
}
