package config

import (
	"os"
	"path/filepath"
	"strings"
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

func recordingConfig(t *testing.T, yamlBody string, env map[string]string) *Config {
	t.Helper()
	for _, k := range []string{"MINIO_ENDPOINT", "MINIO_PORT", "MINIO_USE_SSL", "MINIO_ACCESS_KEY", "MINIO_SECRET_KEY",
		"VIDEO_CONTROL_RECORDING_ENABLED", "VIDEO_CONTROL_RECORDING_BUCKET", "VIDEO_CONTROL_RECORDING_RETENTION_DAYS",
		"VIDEO_CONTROL_RECORDING_DIR"} {
		t.Setenv(k, env[k])
	}
	dir := t.TempDir()
	t.Chdir(dir) // no stray .env
	path := filepath.Join(dir, "c.yaml")
	if err := os.WriteFile(path, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

var minioEnv = map[string]string{
	"MINIO_ENDPOINT":   "app-minio",
	"MINIO_PORT":       "9000",
	"MINIO_USE_SSL":    "false",
	"MINIO_ACCESS_KEY": "access",
	"MINIO_SECRET_KEY": "secret",
}

func TestRecordingOffByDefault(t *testing.T) {
	cfg := recordingConfig(t, "listen: \":8088\"\n", minioEnv)
	if cfg.Recording.Enabled || cfg.Recording.DisabledReason != "" {
		t.Fatalf("recording %+v", cfg.Recording)
	}
}

func TestRecordingFromEnvironment(t *testing.T) {
	cfg := recordingConfig(t, "recording:\n  enabled: true\n", minioEnv)
	r := cfg.Recording
	if !r.Enabled || r.DisabledReason != "" {
		t.Fatalf("not enabled: %q", r.DisabledReason)
	}
	if r.MinIO.Endpoint != "app-minio" || r.MinIO.Port != 9000 || r.MinIO.UseSSL || r.MinIO.AccessKey != "access" || r.MinIO.SecretKey != "secret" {
		t.Fatalf("minio settings wrong (endpoint %q port %d ssl %v)", r.MinIO.Endpoint, r.MinIO.Port, r.MinIO.UseSSL)
	}
	if r.Bucket != "mavlink-video-recordings" || r.RetentionDays != 7 || r.Dir != "/recordings" || r.ScanInterval != 15*time.Second || r.Settle != 30*time.Second {
		t.Fatalf("defaults %+v", r)
	}
}

func TestRecordingRetentionAndBucketCanBeChanged(t *testing.T) {
	cfg := recordingConfig(t, "recording:\n  enabled: true\n  retention_days: 30\n  bucket: flights\n", minioEnv)
	if cfg.Recording.RetentionDays != 30 || cfg.Recording.Bucket != "flights" {
		t.Fatalf("yaml: %+v", cfg.Recording)
	}
	env := map[string]string{"VIDEO_CONTROL_RECORDING_RETENTION_DAYS": "3", "MINIO_USE_SSL": "true"}
	for k, v := range minioEnv {
		if env[k] == "" {
			env[k] = v
		}
	}
	cfg = recordingConfig(t, "recording:\n  enabled: true\n  retention_days: 30\n", env)
	if cfg.Recording.RetentionDays != 3 || !cfg.Recording.MinIO.UseSSL {
		t.Fatalf("env: %+v", cfg.Recording)
	}
}

// The keys never come from the YAML file, whatever is written there.
func TestRecordingKeysOnlyFromEnvironment(t *testing.T) {
	env := map[string]string{"MINIO_ENDPOINT": "app-minio"}
	cfg := recordingConfig(t, "recording:\n  enabled: true\n  minio:\n    access_key: from-yaml\n    secret_key: from-yaml\n", env)
	if cfg.Recording.MinIO.AccessKey != "" || cfg.Recording.MinIO.SecretKey != "" {
		t.Fatal("keys were read from YAML")
	}
	if cfg.Recording.Enabled || !strings.Contains(cfg.Recording.DisabledReason, "MINIO_ACCESS_KEY") {
		t.Fatalf("enabled=%v reason=%q", cfg.Recording.Enabled, cfg.Recording.DisabledReason)
	}
}

// Unusable recording settings switch recording off; they do not stop the service.
func TestRecordingMistakesDoNotFailTheService(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml string
		env  map[string]string
		want string
	}{
		"no endpoint":      {"recording:\n  enabled: true\n", map[string]string{"MINIO_ACCESS_KEY": "a", "MINIO_SECRET_KEY": "b"}, "MINIO_ENDPOINT"},
		"endpoint has url": {"recording:\n  enabled: true\n", map[string]string{"MINIO_ENDPOINT": "http://app-minio:9000", "MINIO_ACCESS_KEY": "a", "MINIO_SECRET_KEY": "b"}, "MINIO_ENDPOINT"},
		"bad port":         {"recording:\n  enabled: true\n", map[string]string{"MINIO_ENDPOINT": "m", "MINIO_PORT": "70000", "MINIO_ACCESS_KEY": "a", "MINIO_SECRET_KEY": "b"}, "MINIO_PORT"},
		"bad bucket":       {"recording:\n  enabled: true\n  bucket: My_Bucket\n", minioEnv, "recording.bucket"},
		"zero retention":   {"recording:\n  enabled: true\n  retention_days: 0\n", minioEnv, "retention_days"},
		"relative dir":     {"recording:\n  enabled: true\n  dir: recordings\n", minioEnv, "recording.dir"},
	} {
		cfg := recordingConfig(t, tc.yaml, tc.env)
		if cfg.Recording.Enabled || !strings.Contains(cfg.Recording.DisabledReason, tc.want) {
			t.Fatalf("%s: enabled=%v reason=%q", name, cfg.Recording.Enabled, cfg.Recording.DisabledReason)
		}
	}
}

func TestRecordingEnvThatIsNotANumberIsAnError(t *testing.T) {
	t.Setenv("MINIO_PORT", "nine thousand")
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "MINIO_PORT") {
		t.Fatalf("err=%v", err)
	}
}
