// Package postgres — реализация репозиториев на PostgreSQL (pgx/v5).
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Значения по умолчанию для пула и защитных таймаутов сессии.
// Любое из них можно переопределить параметром в DATABASE_URL, например
// ?pool_max_conns=20&statement_timeout=10s&lock_timeout=5s.
const (
	defaultMaxConns        = 10
	defaultMaxConnIdleTime = 5 * time.Minute
)

// defaultRuntimeParams ограничивают время, которое запрос может провести в БД.
// Без них запрос, ждущий блокировку продажи или остатка, висит бесконечно
// и держит соединение пула; несколько таких запросов исчерпывают пул.
//   - statement_timeout — максимум на один SQL-запрос;
//   - lock_timeout — максимум на ожидание блокировки строки (FOR UPDATE, UPDATE stock);
//   - idle_in_transaction_session_timeout — сервер закроет сессию, если транзакция
//     открыта, но простаивает (например, код завис между запросами).
var defaultRuntimeParams = map[string]string{
	"statement_timeout":                   "5s",
	"lock_timeout":                        "3s",
	"idle_in_transaction_session_timeout": "30s",
}

// NewPool создаёт пул соединений и проверяет доступность БД.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := newPoolConfig(databaseURL)
	if err != nil {
		return nil, err
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// newPoolConfig разбирает DATABASE_URL и дополняет его значениями по умолчанию.
// Параметры, явно заданные в DATABASE_URL, не перезаписываются.
func newPoolConfig(databaseURL string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if !strings.Contains(databaseURL, "pool_max_conns") {
		cfg.MaxConns = defaultMaxConns
	}
	if !strings.Contains(databaseURL, "pool_max_conn_idle_time") {
		cfg.MaxConnIdleTime = defaultMaxConnIdleTime
	}
	for name, value := range defaultRuntimeParams {
		if _, set := cfg.ConnConfig.RuntimeParams[name]; !set {
			cfg.ConnConfig.RuntimeParams[name] = value
		}
	}
	return cfg, nil
}

// querier — общее подмножество методов *pgxpool.Pool и pgx.Tx.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type txKey struct{}

// DB — обёртка над пулом, которая умеет прокидывать транзакцию через context.
// Все репозитории получают соединение только через DB.q(ctx).
type DB struct {
	pool *pgxpool.Pool
}

func NewDB(pool *pgxpool.Pool) *DB {
	return &DB{pool: pool}
}

// q возвращает текущую транзакцию из ctx, если она есть, иначе пул.
func (db *DB) q(ctx context.Context) querier {
	if tx, ok := txFrom(ctx); ok {
		return tx
	}
	return db.pool
}

func txFrom(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}

// WithinTx реализует service.Transactor.
// Вложенный вызов переиспользует внешнюю транзакцию.
//
// Транзакция откатывается, если fn вернула ошибку, Commit не удался или fn
// запаниковала. В последнем случае паника пробрасывается дальше после отката:
// иначе соединение вернулось бы в пул с открытой транзакцией и держало бы
// блокировки продажи и остатков (recoverPanic в HTTP-слое не даёт процессу упасть).
func (db *DB) WithinTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if _, ok := txFrom(ctx); ok {
		return fn(ctx)
	}

	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		// Ошибку Rollback не возвращаем: важнее исходная ошибка fn/Commit или паника.
		// WithoutCancel — откат должен пройти, даже если запрос клиента уже отменён.
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	if err = fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	committed = true
	return nil
}

// Ошибки PostgreSQL, которые репозитории превращают в доменные.
//
// Остальные нарушения ограничений (CHECK — 23514, FK — 23503, переполнение — 22003)
// в доменные ошибки намеренно НЕ маппятся: входные данные проверяет service,
// и такие ограничения — последняя линия защиты. Их срабатывание означает
// ошибку в коде, поэтому клиент получает 500, а детали попадают в лог.
const pgUniqueViolation = "23505"

// isUniqueViolation сообщает, нарушено ли конкретное ограничение уникальности.
func isUniqueViolation(err error, constraint string) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == constraint
}
