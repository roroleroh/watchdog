// Package config loads and validates the static YAML configuration file.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// Retention holds raw/rollup retention durations.
type Retention struct {
	Raw      Duration `yaml:"raw"`
	Rollup5m Duration `yaml:"rollup_5m"`
	Rollup1h Duration `yaml:"rollup_1h"`
}

// NtfyConfig holds ntfy notification settings.
type NtfyConfig struct {
	URL           string   `yaml:"url"`
	Topic         string   `yaml:"topic"`
	Token         string   `yaml:"token"`
	ReminderEvery Duration `yaml:"reminder_every"`
}

// Defaults holds default check parameters.
type Defaults struct {
	Interval         Duration `yaml:"interval"`
	Timeout          Duration `yaml:"timeout"`
	FailThreshold    int      `yaml:"fail_threshold"`
	RecoverThreshold int      `yaml:"recover_threshold"`
}

// Config is the top-level static configuration.
type Config struct {
	Listen             string     `yaml:"listen"`
	DBPath             string     `yaml:"db_path"`
	PublicDashboardURL string     `yaml:"public_dashboard_url"`
	Workers            int        `yaml:"workers"`
	CORSOrigins        []string   `yaml:"cors_origins"`
	Retention          Retention  `yaml:"retention"`
	Ntfy               NtfyConfig `yaml:"ntfy"`
	Defaults           Defaults   `yaml:"defaults"`
	GoMemLimit         string     `yaml:"go_mem_limit"`
}

// Duration wraps time.Duration for YAML unmarshaling.
type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	dur, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.Duration = dur
	return nil
}

func (d Duration) MarshalYAML() (interface{}, error) {
	return d.Duration.String(), nil
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Listen:  "127.0.0.1:8080",
		DBPath:  "/var/lib/watchdog/watchdog.db",
		Workers: 32,
		Retention: Retention{
			Raw:      Duration{168 * time.Hour},
			Rollup5m: Duration{2160 * time.Hour},
			Rollup1h: Duration{17520 * time.Hour},
		},
		Ntfy: NtfyConfig{
			ReminderEvery: Duration{time.Hour},
		},
		Defaults: Defaults{
			Interval:         Duration{60 * time.Second},
			Timeout:          Duration{10 * time.Second},
			FailThreshold:    2,
			RecoverThreshold: 1,
		},
		GoMemLimit: "150MiB",
	}
}

// Load reads and parses the config file, then applies env overrides.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config %q: %w", path, err)
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(false) // permissive
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	applyEnvOverrides(cfg)

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("config validation: %w", err)
	}

	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("WATCHDOG_NTFY_TOKEN"); v != "" {
		cfg.Ntfy.Token = v
	}
	if v := os.Getenv("WATCHDOG_NTFY_URL"); v != "" {
		cfg.Ntfy.URL = v
	}
	if v := os.Getenv("WATCHDOG_NTFY_TOPIC"); v != "" {
		cfg.Ntfy.Topic = v
	}
	if v := os.Getenv("WATCHDOG_LISTEN"); v != "" {
		cfg.Listen = v
	}
	if v := os.Getenv("WATCHDOG_DB_PATH"); v != "" {
		cfg.DBPath = v
	}
}

func (c *Config) validate() error {
	if c.Listen == "" {
		return fmt.Errorf("listen address is required")
	}
	if c.DBPath == "" {
		return fmt.Errorf("db_path is required")
	}
	return nil
}
