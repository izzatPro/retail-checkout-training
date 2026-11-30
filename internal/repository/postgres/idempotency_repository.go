package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"example.com/retail-checkout-service/internal/domain"
)

// IdempotencyRepository хранит ключи идемпотентности оплат.
type IdempotencyRepository struct{ db *DB }

func NewIdempotencyRepository(db *DB) *IdempotencyRepository { return &IdempotencyRepository{db: db} }

// constraint из migrations/0004_create_payment_idempotency_keys.sql
const paymentIdempotencyKeysPkey = "payment_idempotency_keys_pkey"

func (r *IdempotencyRepository) Get(ctx context.Context, key string) (*domain.IdempotencyRecord, error) {
	var rec domain.IdempotencyRecord
	err := r.db.q(ctx).QueryRow(ctx, `
		SELECT key, store_id, sale_id::text, request_hash, created_at
		FROM payment_idempotency_keys
		WHERE key = $1`, key,
	).Scan(&rec.Key, &rec.StoreID, &rec.SaleID, &rec.RequestHash, &rec.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get idempotency key: %w", err)
	}
	return &rec, nil
}

// Create вставляет ключ. Если такой ключ вставлен конкурентной незавершённой
// транзакцией, INSERT ждёт её завершения: после её коммита вернётся
// domain.ErrIdempotencyKeyConflict, после отката вставка пройдёт.
func (r *IdempotencyRepository) Create(ctx context.Context, rec *domain.IdempotencyRecord) error {
	_, err := r.db.q(ctx).Exec(ctx, `
		INSERT INTO payment_idempotency_keys (key, store_id, sale_id, request_hash, created_at)
		VALUES ($1, $2, $3, $4, $5)`,
		rec.Key, rec.StoreID, rec.SaleID, rec.RequestHash, rec.CreatedAt)
	if isUniqueViolation(err, paymentIdempotencyKeysPkey) {
		return domain.ErrIdempotencyKeyConflict
	}
	if err != nil {
		return fmt.Errorf("insert idempotency key: %w", err)
	}
	return nil
}
