package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

// Config is the runtime configuration for video-control.
type Config struct {
	Listen             string        `yaml:"listen"`
	MediaMTXAPIURL     string        `yaml:"mediamtx_api_url"`
	LogLevel           string        `yaml:"log_level"`
	MediaMTXTimeout    time.Duration `yaml:"-"`
	ShutdownTimeout    time.Duration `yaml:"-"`
	ReconcileInterval  time.Duration `yaml:"-"`
	Secured            bool          `yaml:"-"`
	MediaMTXTimeoutRaw string        `yaml:"mediamtx_timeout"`
	ShutdownTimeoutRaw string        `yaml:"shutdown_timeout"`
	ReconcileRaw       string        `yaml:"reconcile_interval"`

	MediaMTX MediaMTXConfig `yaml:"mediamtx"`
	TLS      TLSConfig      `yaml:"tls"`
	Token    TokenConfig    `yaml:"token"`
	Kafka    KafkaConfig    `yaml:"kafka"`
	Policy   PolicyConfig   `yaml:"policy"`
}

// MediaMTXConfig is the Control API base URL.
type MediaMTXConfig struct {
	APIURL string `yaml:"api_url"`
}

// TLSConfig is the material for the token listener. Paths are the Router CA and server cert.
type TLSConfig struct {
	CAFile   string `yaml:"ca_file"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// TokenConfig is the mTLS token listener.
type TokenConfig struct {
	Listen    string        `yaml:"listen"`
	TTLRaw    string        `yaml:"ttl"`
	TTL       time.Duration `yaml:"-"`
	MaxActive int           `yaml:"max_active"`
}

// KafkaConfig mirrors the Router broker settings used for policy events.
type KafkaConfig struct {
	Brokers    []string      `yaml:"brokers"`
	Topic      string        `yaml:"topic"`
	GroupID    string        `yaml:"group_id"`
	Username   string        `yaml:"username"`
	Password   string        `yaml:"password"`
	TimeoutRaw string        `yaml:"timeout"`
	Timeout    time.Duration `yaml:"-"`
}

// PolicyConfig is the on-disk snapshot cache.
type PolicyConfig struct {
	CacheFile string `yaml:"cache_file"`
}

// Load reads YAML from path, applies defaults, then env overrides, then validates.
// A .env file is loaded the same way as the Router (cwd .env, then ../.env).
func Load(path string) (*Config, error) {
	_ = loadDotEnv()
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
	if cfg.MediaMTX.APIURL != "" {
		cfg.MediaMTXAPIURL = cfg.MediaMTX.APIURL
	}
	if err := applyEnv(cfg); err != nil {
		return nil, err
	}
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
		ReconcileRaw:       "10s",
		Token: TokenConfig{
			Listen:    ":8443",
			TTLRaw:    "60s",
			MaxActive: 10000,
		},
		Kafka: KafkaConfig{
			Topic:      "mavlink.router.policy.events",
			GroupID:    "mavlink-device-video-control",
			TimeoutRaw: "5s",
		},
	}
}

// loadDotEnv mirrors the Router's router/load.go: first existing .env or ../.env.
func loadDotEnv() error {
	for _, p := range []string{".env", filepath.Join("..", ".env")} {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		return godotenv.Load(p)
	}
	return nil
}

func envFirst(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func applyEnv(cfg *Config) error {
	set := func(key string, dest *string) {
		if v := os.Getenv(key); v != "" {
			*dest = v
		}
	}
	set("VIDEO_CONTROL_LISTEN", &cfg.Listen)
	set("VIDEO_CONTROL_MEDIAMTX_API_URL", &cfg.MediaMTXAPIURL)
	set("VIDEO_CONTROL_LOG_LEVEL", &cfg.LogLevel)
	set("VIDEO_CONTROL_MEDIAMTX_TIMEOUT", &cfg.MediaMTXTimeoutRaw)
	set("VIDEO_CONTROL_SHUTDOWN_TIMEOUT", &cfg.ShutdownTimeoutRaw)
	set("VIDEO_CONTROL_RECONCILE_INTERVAL", &cfg.ReconcileRaw)
	set("VIDEO_CONTROL_TLS_CA_FILE", &cfg.TLS.CAFile)
	set("VIDEO_CONTROL_TLS_CERT_FILE", &cfg.TLS.CertFile)
	set("VIDEO_CONTROL_TLS_KEY_FILE", &cfg.TLS.KeyFile)
	set("VIDEO_CONTROL_TOKEN_LISTEN", &cfg.Token.Listen)
	set("VIDEO_CONTROL_TOKEN_TTL", &cfg.Token.TTLRaw)
	set("VIDEO_CONTROL_KAFKA_TOPIC", &cfg.Kafka.Topic)
	set("VIDEO_CONTROL_KAFKA_GROUP_ID", &cfg.Kafka.GroupID)
	set("VIDEO_CONTROL_KAFKA_TIMEOUT", &cfg.Kafka.TimeoutRaw)
	set("VIDEO_CONTROL_POLICY_CACHE_FILE", &cfg.Policy.CacheFile)
	// Router-compatible names (staging). VIDEO_CONTROL_* wins when both are set.
	if u := envFirst("VIDEO_CONTROL_KAFKA_USERNAME", "KAFKA_USERNAME"); u != "" {
		cfg.Kafka.Username = u
	}
	if p := envFirst("VIDEO_CONTROL_KAFKA_PASSWORD", "KAFKA_PASSWORD"); p != "" {
		cfg.Kafka.Password = p
	}
	if v := os.Getenv("VIDEO_CONTROL_TOKEN_MAX_ACTIVE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("VIDEO_CONTROL_TOKEN_MAX_ACTIVE: %w", err)
		}
		cfg.Token.MaxActive = n
	}
	if raw := envFirst("VIDEO_CONTROL_KAFKA_BROKERS", "KAFKA_BROKERS"); raw != "" {
		brokers, err := splitBrokers(raw)
		if err != nil {
			return err
		}
		cfg.Kafka.Brokers = brokers
	}
	return nil
}

func splitBrokers(s string) ([]string, error) {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("kafka brokers: empty entry")
		}
		out = append(out, p)
	}
	return out, nil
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
	if strings.TrimSpace(c.ReconcileRaw) == "" {
		c.ReconcileRaw = "10s"
	}
	c.ReconcileInterval, err = time.ParseDuration(c.ReconcileRaw)
	if err != nil {
		return fmt.Errorf("reconcile_interval: %w", err)
	}
	if strings.TrimSpace(c.Token.TTLRaw) == "" {
		c.Token.TTLRaw = "60s"
	}
	c.Token.TTL, err = time.ParseDuration(c.Token.TTLRaw)
	if err != nil {
		return fmt.Errorf("token.ttl: %w", err)
	}
	if strings.TrimSpace(c.Kafka.TimeoutRaw) == "" {
		c.Kafka.TimeoutRaw = "5s"
	}
	c.Kafka.Timeout, err = time.ParseDuration(c.Kafka.TimeoutRaw)
	if err != nil {
		return fmt.Errorf("kafka.timeout: %w", err)
	}
	c.Listen = strings.TrimSpace(c.Listen)
	c.MediaMTXAPIURL = strings.TrimSpace(c.MediaMTXAPIURL)
	c.LogLevel = strings.TrimSpace(c.LogLevel)
	c.Token.Listen = strings.TrimSpace(c.Token.Listen)
	c.Kafka.Topic = strings.TrimSpace(c.Kafka.Topic)
	c.Kafka.GroupID = strings.TrimSpace(c.Kafka.GroupID)
	c.Policy.CacheFile = strings.TrimSpace(c.Policy.CacheFile)
	c.TLS.CAFile = strings.TrimSpace(c.TLS.CAFile)
	c.TLS.CertFile = strings.TrimSpace(c.TLS.CertFile)
	c.TLS.KeyFile = strings.TrimSpace(c.TLS.KeyFile)
	c.Secured = c.wantsSecurity()
	return nil
}

func (c *Config) wantsSecurity() bool {
	return len(c.Kafka.Brokers) > 0 || c.TLS.CAFile != "" || c.TLS.CertFile != "" || c.TLS.KeyFile != "" || c.Policy.CacheFile != ""
}

// Validate fails fast when required fields are missing or invalid.
func (c *Config) Validate() error {
	if c.Listen == "" {
		return fmt.Errorf("listen must not be empty")
	}
	if c.MediaMTXAPIURL == "" {
		return fmt.Errorf("mediamtx_api_url must not be empty")
	}
	if !strings.HasPrefix(c.MediaMTXAPIURL, "http://") && !strings.HasPrefix(c.MediaMTXAPIURL, "https://") {
		return fmt.Errorf("mediamtx_api_url must start with http:// or https://")
	}
	switch strings.ToLower(c.LogLevel) {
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
	if c.ReconcileInterval <= 0 || c.ReconcileInterval > 5*time.Minute {
		return fmt.Errorf("reconcile_interval must be between 1ns and 5m")
	}
	if c.Token.TTL < 10*time.Second || c.Token.TTL > 10*time.Minute {
		return fmt.Errorf("token.ttl must be between 10s and 10m")
	}
	if c.Token.MaxActive < 1 {
		return fmt.Errorf("token.max_active must be >= 1")
	}
	if c.Kafka.Timeout <= 0 {
		return fmt.Errorf("kafka.timeout must be > 0")
	}
	if !c.Secured {
		return nil
	}
	if len(c.Kafka.Brokers) == 0 {
		return fmt.Errorf("kafka.brokers is required when tls or policy cache is set")
	}
	if c.Kafka.Topic == "" {
		return fmt.Errorf("kafka.topic is required")
	}
	if c.Kafka.GroupID == "" {
		return fmt.Errorf("kafka.group_id is required")
	}
	if (c.Kafka.Username == "") != (c.Kafka.Password == "") {
		return fmt.Errorf("kafka username and password must both be set or both be empty")
	}
	if c.Token.Listen == "" {
		return fmt.Errorf("token.listen is required")
	}
	if c.Policy.CacheFile == "" {
		return fmt.Errorf("policy.cache_file is required")
	}
	if err := mustFile(c.TLS.CAFile, "tls.ca_file"); err != nil {
		return err
	}
	if err := mustFile(c.TLS.CertFile, "tls.cert_file"); err != nil {
		return err
	}
	if err := mustFile(c.TLS.KeyFile, "tls.key_file"); err != nil {
		return err
	}
	return nil
}

func mustFile(path, label string) error {
	if path == "" {
		return fmt.Errorf("%s is required", label)
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	if st.IsDir() {
		return fmt.Errorf("%s: is a directory", label)
	}
	return nil
}
