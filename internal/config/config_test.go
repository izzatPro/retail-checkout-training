package config

import (
	"log/slog"
	"testing"
	"time"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(envFrom(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.LogLevel != slog.LevelInfo || !cfg.MigrateOnStart || cfg.ShutdownTimeout != 10*time.Second {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := map[string]map[string]string{
		"missing database url":   {},
		"bad log level":          {"DATABASE_URL": "postgres://x", "LOG_LEVEL": "loud"},
		"bad migrate flag":       {"DATABASE_URL": "postgres://x", "MIGRATE_ON_START": "maybe"},
		"bad shutdown timeout":   {"DATABASE_URL": "postgres://x", "SHUTDOWN_TIMEOUT": "soon"},
		"negative shutdown time": {"DATABASE_URL": "postgres://x", "SHUTDOWN_TIMEOUT": "-1s"},
	}
	for name, env := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := load(envFrom(env)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
