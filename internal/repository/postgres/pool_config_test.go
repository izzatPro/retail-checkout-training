package postgres

import (
	"testing"
	"time"
)

func TestNewPoolConfig_Defaults(t *testing.T) {
	cfg, err := newPoolConfig("postgres://u:p@localhost:5432/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != defaultMaxConns || cfg.MaxConnIdleTime != defaultMaxConnIdleTime {
		t.Errorf("MaxConns = %d, MaxConnIdleTime = %s; want %d, %s",
			cfg.MaxConns, cfg.MaxConnIdleTime, defaultMaxConns, defaultMaxConnIdleTime)
	}
	for name, want := range defaultRuntimeParams {
		if got := cfg.ConnConfig.RuntimeParams[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// Значения из DATABASE_URL важнее значений по умолчанию: раньше
// MaxConns = 10 молча перезаписывал pool_max_conns из URL.
func TestNewPoolConfig_URLOverridesDefaults(t *testing.T) {
	cfg, err := newPoolConfig("postgres://u:p@localhost:5432/db?sslmode=disable" +
		"&pool_max_conns=25&pool_max_conn_idle_time=1m&statement_timeout=30s&lock_timeout=0")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConns != 25 || cfg.MaxConnIdleTime != time.Minute {
		t.Errorf("MaxConns = %d, MaxConnIdleTime = %s; want 25, 1m", cfg.MaxConns, cfg.MaxConnIdleTime)
	}
	want := map[string]string{
		"statement_timeout":                   "30s",
		"lock_timeout":                        "0",
		"idle_in_transaction_session_timeout": defaultRuntimeParams["idle_in_transaction_session_timeout"],
	}
	for name, w := range want {
		if got := cfg.ConnConfig.RuntimeParams[name]; got != w {
			t.Errorf("%s = %q, want %q", name, got, w)
		}
	}
}

func TestNewPoolConfig_InvalidURL(t *testing.T) {
	if _, err := newPoolConfig("postgres://u:p@localhost:5432/db?pool_max_conns=many"); err == nil {
		t.Fatal("want error for invalid pool_max_conns")
	}
}
