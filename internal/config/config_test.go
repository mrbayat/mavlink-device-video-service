package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateOK(t *testing.T) {
	c := defaults()
	if err := c.finalize(); err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsBadURL(t *testing.T) {
	c := defaults()
	_ = c.finalize()
	c.MediaMTXAPIURL = "mediamtx:9997"
	if err := c.Validate(); err == nil {
		t.Fatal("expected error")
	}
}

func TestValidateRejectsBadLogLevel(t *testing.T) {
	c := defaults()
	_ = c.finalize()
	c.LogLevel = "verbose"
	if err := c.Validate(); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadYAMLAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	content := []byte("listen: \":9090\"\nmediamtx_api_url: \"http://mediamtx:9997\"\nlog_level: \"debug\"\nmediamtx_timeout: \"3s\"\nshutdown_timeout: \"5s\"\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VIDEO_CONTROL_LISTEN", ":7070")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":7070" {
		t.Fatalf("listen=%q", cfg.Listen)
	}
	if cfg.MediaMTXAPIURL != "http://mediamtx:9997" {
		t.Fatalf("url=%q", cfg.MediaMTXAPIURL)
	}
	if cfg.MediaMTXTimeout != 3*time.Second {
		t.Fatalf("timeout=%v", cfg.MediaMTXTimeout)
	}
	if cfg.ShutdownTimeout != 5*time.Second {
		t.Fatalf("shutdown=%v", cfg.ShutdownTimeout)
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("expected error")
	}
}
