//go:build integration

package migrate_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"example.com/retail-checkout-service/internal/migrate"
	"example.com/retail-checkout-service/internal/repository/postgres"
)

// isolatedPool возвращает пул, в котором все таблицы создаются в отдельной
// временной схеме: тест мигратора не трогает таблицы тестовой БД.
func isolatedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	schema := "mt_" + strings.ToLower(strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	schema = schema[:min(len(schema), 63)] // лимит длины идентификатора PostgreSQL

	admin, err := postgres.NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)
	if _, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE; CREATE SCHEMA `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) })

	pool, err := postgres.NewPool(ctx, url+"&search_path="+schema)
	if err != nil {
		t.Fatalf("connect to schema: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func files(names ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, name := range names {
		fsys[name] = &fstest.MapFile{Data: []byte(`CREATE TABLE t_` + name[:4] + ` (id INT);`)}
	}
	return fsys
}

func appliedChecksums(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT version, COALESCE(checksum, '') FROM schema_migrations`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var v, c string
		if err := rows.Scan(&v, &c); err != nil {
			t.Fatal(err)
		}
		out[v] = c
	}
	return out
}

func TestUp_AppliesOnceAndRecordsChecksums(t *testing.T) {
	pool := isolatedPool(t)
	ctx := context.Background()
	fsys := files("0001_a.sql", "0002_b.sql")

	for range 2 { // повторный запуск ничего не делает
		if err := migrate.Up(ctx, pool, fsys, nil); err != nil {
			t.Fatalf("up: %v", err)
		}
	}
	applied := appliedChecksums(t, pool)
	if len(applied) != 2 || len(applied["0001_a"]) != 64 || len(applied["0002_b"]) != 64 {
		t.Fatalf("applied = %v, want two versions with sha256 checksums", applied)
	}
}

// Таблица от старой версии мигратора (без checksum) дополняется,
// а суммы уже применённых миграций записываются по текущим файлам.
func TestUp_BackfillsChecksumsOfLegacyTable(t *testing.T) {
	pool := isolatedPool(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
		CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());
		CREATE TABLE t_0001 (id INT);
		INSERT INTO schema_migrations (version) VALUES ('0001_a');`)
	if err != nil {
		t.Fatal(err)
	}

	if err := migrate.Up(ctx, pool, files("0001_a.sql", "0002_b.sql"), nil); err != nil {
		t.Fatalf("up: %v", err)
	}
	applied := appliedChecksums(t, pool)
	if len(applied) != 2 || applied["0001_a"] == "" || applied["0002_b"] == "" {
		t.Fatalf("applied = %v, want both versions with checksums", applied)
	}
}

func TestUp_Guards(t *testing.T) {
	tests := []struct {
		name    string
		first   fstest.MapFS
		second  fstest.MapFS
		wantErr string // пусто — ошибки быть не должно
	}{
		{
			name:  "applied migration was modified",
			first: files("0001_a.sql"),
			second: fstest.MapFS{"0001_a.sql": &fstest.MapFile{
				Data: []byte(`CREATE TABLE t_0001 (id INT); -- edited`)}},
			wantErr: "0001_a.sql",
		},
		{
			name:    "missing migration below the last applied one",
			first:   files("0001_a.sql", "0003_c.sql"),
			second:  files("0001_a.sql", "0002_b.sql", "0003_c.sql"),
			wantErr: "0002_b.sql",
		},
		{
			// Rolling deploy: новая версия уже применила 0002, старая о ней не знает.
			name:   "applied migration unknown to an older binary",
			first:  files("0001_a.sql", "0002_b.sql"),
			second: files("0001_a.sql"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := isolatedPool(t)
			ctx := context.Background()
			if err := migrate.Up(ctx, pool, tt.first, nil); err != nil {
				t.Fatalf("first up: %v", err)
			}
			err := migrate.Up(ctx, pool, tt.second, nil)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("second up: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want error mentioning %q", err, tt.wantErr)
			}
		})
	}
}

// DDL, которому не удаётся получить блокировку, откатывается по lock_timeout
// вместо того, чтобы стоять в очереди и блокировать запросы к таблице.
func TestUp_DDLDoesNotWaitForeverForTableLock(t *testing.T) {
	pool := isolatedPool(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, pool, files("0001_a.sql"), nil); err != nil {
		t.Fatal(err)
	}

	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `LOCK TABLE t_0001 IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}

	alter := fstest.MapFS{
		"0001_a.sql": files("0001_a.sql")["0001_a.sql"],
		"0002_b.sql": &fstest.MapFile{Data: []byte(`ALTER TABLE t_0001 ADD COLUMN name TEXT;`)},
	}
	err = migrate.Up(ctx, pool, alter, nil)
	if err == nil || !strings.Contains(err.Error(), "lock timeout") {
		t.Fatalf("err = %v, want lock timeout", err)
	}
	if applied := appliedChecksums(t, pool); len(applied) != 1 {
		t.Fatalf("failed migration must not be recorded, applied = %v", applied)
	}
}
