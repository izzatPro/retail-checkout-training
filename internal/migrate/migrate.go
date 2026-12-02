// Package migrate — минимальный forward-only мигратор.
//
// Каждый файл NNNN_description.sql применяется ровно один раз в отдельной
// транзакции; факт применения и контрольная сумма файла фиксируются в таблице
// schema_migrations. Параллельный запуск нескольких экземпляров сервиса
// защищён advisory lock.
//
// Защитные проверки:
//   - применённую миграцию нельзя менять: при несовпадении контрольной суммы
//     Up возвращает ошибку (см. CLAUDE.md, раздел «Миграции»);
//   - неприменённая миграция с номером меньше уже применённой — ошибка
//     (обычно это неудачный merge двух веток с одинаковой нумерацией);
//   - DDL ждёт блокировку таблицы не дольше ddlLockTimeout: иначе ALTER TABLE,
//     вставший в очередь за долгой транзакцией, блокировал бы весь трафик к таблице.
package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// advisoryLockID — произвольная константа для pg_advisory_lock.
const advisoryLockID int64 = 7_301_202_611

const (
	// lockWaitTimeout — сколько ждать, пока миграции применяет другой экземпляр.
	lockWaitTimeout = 2 * time.Minute
	// ddlLockTimeout — сколько одна миграция может ждать блокировку таблицы.
	// Если не хватило — миграция откатывается, её можно запустить повторно.
	ddlLockTimeout = "5s"
)

var fileNameRe = regexp.MustCompile(`^\d{4}_[a-z0-9_]+\.sql$`)

type migration struct {
	version  string
	name     string
	body     []byte
	checksum string
}

// Up применяет все ещё не применённые миграции из fsys в лексикографическом порядке.
func Up(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	files, err := load(fsys)
	if err != nil {
		return err
	}

	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	// Соединение забираем из пула и закрываем в конце: ниже меняются настройки
	// сессии, и такое соединение не должно достаться обычным запросам.
	// Закрытие соединения заодно освобождает advisory lock.
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	// Таймауты пула (statement_timeout и т.п.) рассчитаны на запросы API,
	// а не на DDL и перенос данных. Ожидание блокировок ограничиваем явно.
	if _, err := conn.Exec(ctx, `SET statement_timeout = 0; SET lock_timeout = 0`); err != nil {
		return fmt.Errorf("configure migration session: %w", err)
	}

	lockCtx, cancel := context.WithTimeout(ctx, lockWaitTimeout)
	_, err = conn.Exec(lockCtx, `SELECT pg_advisory_lock($1)`, advisoryLockID)
	cancel()
	if err != nil {
		return fmt.Errorf("acquire migration lock (waited up to %s): %w", lockWaitTimeout, err)
	}

	applied, err := prepareSchemaTable(ctx, conn)
	if err != nil {
		return err
	}
	if err := verifyApplied(ctx, conn, files, applied, logger); err != nil {
		return err
	}

	lastApplied := ""
	for version := range applied {
		lastApplied = max(lastApplied, version)
	}
	for _, m := range files {
		if _, ok := applied[m.version]; ok {
			continue
		}
		if m.version < lastApplied {
			return fmt.Errorf("migration %s is not applied, but a later migration %s is: "+
				"renumber it to the next free number", m.name, lastApplied)
		}
		if err := apply(ctx, conn, m); err != nil {
			return err
		}
		logger.InfoContext(ctx, "migration applied", slog.String("version", m.version))
	}
	return nil
}

func load(fsys fs.FS) ([]migration, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("list migrations: %w", err)
	}
	slices.Sort(names)

	files := make([]migration, 0, len(names))
	for _, name := range names {
		if !fileNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid migration file name %q: expected NNNN_description.sql", name)
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		files = append(files, migration{
			version:  strings.TrimSuffix(name, ".sql"),
			name:     name,
			body:     body,
			checksum: hex.EncodeToString(sum[:]),
		})
	}
	return files, nil
}

// prepareSchemaTable создаёт schema_migrations (или добавляет колонку checksum
// в таблицу от старой версии мигратора) и возвращает применённые версии
// с их контрольными суммами (пустая строка — сумма ещё не записана).
func prepareSchemaTable(ctx context.Context, conn *pgx.Conn) (map[string]string, error) {
	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		ALTER TABLE schema_migrations ADD COLUMN IF NOT EXISTS checksum TEXT`); err != nil {
		return nil, fmt.Errorf("prepare schema_migrations: %w", err)
	}

	rows, err := conn.Query(ctx, `SELECT version, COALESCE(checksum, '') FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	applied := make(map[string]string)
	for rows.Next() {
		var version, checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		applied[version] = checksum
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	return applied, nil
}

// verifyApplied сверяет контрольные суммы применённых миграций с файлами.
// Миграциям, применённым до появления контрольных сумм, сумма записывается
// по текущему содержимому файла.
//
// Применённая версия без файла — нормальная ситуация при rolling deploy:
// новая версия сервиса уже применила свою миграцию, а старая ещё работает.
func verifyApplied(ctx context.Context, conn *pgx.Conn, files []migration, applied map[string]string, logger *slog.Logger) error {
	var modified []string
	for _, m := range files {
		checksum, ok := applied[m.version]
		switch {
		case !ok:
			continue
		case checksum == "":
			if _, err := conn.Exec(ctx,
				`UPDATE schema_migrations SET checksum = $2 WHERE version = $1 AND checksum IS NULL`,
				m.version, m.checksum); err != nil {
				return fmt.Errorf("record checksum of %s: %w", m.name, err)
			}
			logger.InfoContext(ctx, "migration checksum recorded", slog.String("version", m.version))
		case checksum != m.checksum:
			modified = append(modified, m.name)
		}
	}
	if len(modified) > 0 {
		return fmt.Errorf("applied migrations were modified: %s; "+
			"applied migrations must never change, add a new migration instead",
			strings.Join(modified, ", "))
	}
	return nil
}

func apply(ctx context.Context, conn *pgx.Conn, m migration) (err error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx for %s: %w", m.name, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()

	// SET LOCAL действует до конца транзакции этой миграции.
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout = '`+ddlLockTimeout+`'`); err != nil {
		return fmt.Errorf("configure tx for %s: %w", m.name, err)
	}
	// Exec без аргументов идёт через simple protocol и допускает несколько выражений.
	if _, err = tx.Exec(ctx, string(m.body)); err != nil {
		return fmt.Errorf("apply %s: %w", m.name, err)
	}
	if _, err = tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`,
		m.version, m.checksum); err != nil {
		return fmt.Errorf("record %s: %w", m.name, err)
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s: %w", m.name, err)
	}
	return nil
}
