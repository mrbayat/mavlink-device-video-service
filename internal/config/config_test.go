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

func TestTokenTTLBounds(t *testing.T) {
	c := defaults()
	if err := c.finalize(); err != nil {
		t.Fatal(err)
	}
	c.Token.TTL = 5 * time.Second
	if err := c.Validate(); err == nil {
		t.Fatal("expected ttl error")
	}
}

func TestSecuredRequiresMaterial(t *testing.T) {
	c := defaults()
	c.Kafka.Brokers = []string{"kafka:9092"}
	if err := c.finalize(); err != nil {
		t.Fatal(err)
	}
	if !c.Secured {
		t.Fatal("expected secured")
	}
	if err := c.Validate(); err == nil {
		t.Fatal("expected missing tls")
	}
}

func TestSecuredOK(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"ca.pem", "server.pem", "server.key"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := defaults()
	c.Kafka.Brokers = []string{"127.0.0.1:9092"}
	c.TLS.CAFile = filepath.Join(dir, "ca.pem")
	c.TLS.CertFile = filepath.Join(dir, "server.pem")
	c.TLS.KeyFile = filepath.Join(dir, "server.key")
	c.Policy.CacheFile = filepath.Join(dir, "policy.json")
	if err := c.finalize(); err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestKafkaEnvRouterNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"ca.pem", "server.pem", "server.key"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "cfg.yaml")
	content := []byte("listen: \":8088\"\nmediamtx_api_url: \"http://127.0.0.1:9997\"\n" +
		"tls:\n  ca_file: " + filepath.Join(dir, "ca.pem") + "\n" +
		"  cert_file: " + filepath.Join(dir, "server.pem") + "\n" +
		"  key_file: " + filepath.Join(dir, "server.key") + "\n" +
		"policy:\n  cache_file: " + filepath.Join(dir, "policy.json") + "\n")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VIDEO_CONTROL_KAFKA_BROKERS", "")
	t.Setenv("VIDEO_CONTROL_KAFKA_USERNAME", "")
	t.Setenv("VIDEO_CONTROL_KAFKA_PASSWORD", "")
	t.Setenv("KAFKA_BROKERS", "kafka:9092")
	t.Setenv("KAFKA_USERNAME", "mavlink")
	t.Setenv("KAFKA_PASSWORD", "secret")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Kafka.Brokers) != 1 || cfg.Kafka.Brokers[0] != "kafka:9092" {
		t.Fatalf("brokers=%v", cfg.Kafka.Brokers)
	}
	if cfg.Kafka.Username != "mavlink" || cfg.Kafka.Password != "secret" {
		t.Fatalf("creds=%q/%q", cfg.Kafka.Username, cfg.Kafka.Password)
	}
	t.Setenv("VIDEO_CONTROL_KAFKA_USERNAME", "override")
	cfg2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Kafka.Username != "override" {
		t.Fatalf("VIDEO_CONTROL_* must win, got %q", cfg2.Kafka.Username)
	}
}
