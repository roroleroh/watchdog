package config

import (
	"os"
	"testing"
	"time"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("unexpected listen: %s", cfg.Listen)
	}
	if cfg.Defaults.FailThreshold != 2 {
		t.Errorf("unexpected fail_threshold: %d", cfg.Defaults.FailThreshold)
	}
}

func TestLoad(t *testing.T) {
	content := `
listen: "0.0.0.0:9090"
db_path: "/tmp/test.db"
workers: 16
ntfy:
  url: "https://ntfy.example.com"
  topic: "test"
  token: "tk_test"
  reminder_every: "30m"
defaults:
  interval: "30s"
  timeout: "5s"
  fail_threshold: 3
  recover_threshold: 2
`
	f, err := os.CreateTemp("", "config-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	f.WriteString(content)
	f.Close()

	cfg, err := Load(f.Name())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Listen != "0.0.0.0:9090" {
		t.Errorf("listen: got %q, want 0.0.0.0:9090", cfg.Listen)
	}
	if cfg.Workers != 16 {
		t.Errorf("workers: got %d, want 16", cfg.Workers)
	}
	if cfg.Ntfy.ReminderEvery.Duration != 30*time.Minute {
		t.Errorf("reminder_every: got %v", cfg.Ntfy.ReminderEvery)
	}
	if cfg.Defaults.Interval.Duration != 30*time.Second {
		t.Errorf("interval: got %v", cfg.Defaults.Interval)
	}
}

func TestEnvOverride(t *testing.T) {
	content := `listen: "127.0.0.1:8080"
db_path: "/tmp/x.db"`
	f, err := os.CreateTemp("", "config-*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(f.Name())
	f.WriteString(content)
	f.Close()

	t.Setenv("WATCHDOG_NTFY_TOKEN", "overridden_token")
	cfg, err := Load(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ntfy.Token != "overridden_token" {
		t.Errorf("env override: got %q", cfg.Ntfy.Token)
	}
}
