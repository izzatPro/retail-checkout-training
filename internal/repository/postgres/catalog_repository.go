package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"example.com/retail-checkout-service/internal/domain"
)

// --- stores ---

type StoreRepository struct{ db *DB }

func NewStoreRepository(db *DB) *StoreRepository { return &StoreRepository{db: db} }

const storeColumns = `id, code, name, city, address, is_active, created_at`

func scanStore(row pgx.Row) (domain.Store, error) {
	var s domain.Store
	err := row.Scan(&s.ID, &s.Code, &s.Name, &s.City, &s.Address, &s.IsActive, &s.CreatedAt)
	return s, err
}

func (r *StoreRepository) List(ctx context.Context) ([]domain.Store, error) {
	rows, err := r.db.q(ctx).Query(ctx, `SELECT `+storeColumns+` FROM stores ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("query stores: %w", err)
	}
	defer rows.Close()

	stores := make([]domain.Store, 0)
	for rows.Next() {
		s, err := scanStore(rows)
		if err != nil {
			return nil, fmt.Errorf("scan store: %w", err)
		}
		stores = append(stores, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stores: %w", err)
	}
	return stores, nil
}

func (r *StoreRepository) GetByID(ctx context.Context, id int64) (domain.Store, error) {
	s, err := scanStore(r.db.q(ctx).QueryRow(ctx, `SELECT `+storeColumns+` FROM stores WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Store{}, domain.ErrStoreNotFound
	}
	if err != nil {
		return domain.Store{}, fmt.Errorf("get store %d: %w", id, err)
	}
	return s, nil
}

// --- products ---

type ProductRepository struct{ db *DB }

func NewProductRepository(db *DB) *ProductRepository { return &ProductRepository{db: db} }

const productColumns = `p.id, p.sku, COALESCE(p.barcode, ''), p.name, p.unit, p.price_uzs, p.is_active, p.created_at, p.updated_at`

func scanProduct(row pgx.Row, extra ...any) (domain.Product, error) {
	var p domain.Product
	dest := append([]any{
		&p.ID, &p.SKU, &p.Barcode, &p.Name, &p.Unit, &p.PriceUZS, &p.IsActive, &p.CreatedAt, &p.UpdatedAt,
	}, extra...)
	err := row.Scan(dest...)
	return p, err
}

func (r *ProductRepository) List(ctx context.Context, limit, offset int) ([]domain.Product, error) {
	rows, err := r.db.q(ctx).Query(ctx,
		`SELECT `+productColumns+` FROM products p ORDER BY p.id LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("query products: %w", err)
	}
	defer rows.Close()

	products := make([]domain.Product, 0, limit)
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, fmt.Errorf("scan product: %w", err)
		}
		products = append(products, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read products: %w", err)
	}
	return products, nil
}

func (r *ProductRepository) GetByID(ctx context.Context, id int64) (domain.Product, error) {
	p, err := scanProduct(r.db.q(ctx).QueryRow(ctx,
		`SELECT `+productColumns+` FROM products p WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Product{}, domain.ErrProductNotFound
	}
	if err != nil {
		return domain.Product{}, fmt.Errorf("get product %d: %w", id, err)
	}
	return p, nil
}

func (r *ProductRepository) GetByIDs(ctx context.Context, ids []int64) (map[int64]domain.Product, error) {
	rows, err := r.db.q(ctx).Query(ctx,
		`SELECT `+productColumns+` FROM products p WHERE p.id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("query products by ids: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]domain.Product, len(ids))
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, fmt.Errorf("scan product: %w", err)
		}
		out[p.ID] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read products by ids: %w", err)
	}
	return out, nil
}

// --- stock ---

type StockRepository struct{ db *DB }

func NewStockRepository(db *DB) *StockRepository { return &StockRepository{db: db} }

func (r *StockRepository) ListByStore(ctx context.Context, storeID int64) ([]domain.StockItem, error) {
	rows, err := r.db.q(ctx).Query(ctx, `
		SELECT `+productColumns+`, s.quantity, s.updated_at
		FROM stock s
		JOIN products p ON p.id = s.product_id
		WHERE s.store_id = $1
		ORDER BY p.name`, storeID)
	if err != nil {
		return nil, fmt.Errorf("query stock: %w", err)
	}
	defer rows.Close()

	items := make([]domain.StockItem, 0)
	for rows.Next() {
		item := domain.StockItem{StoreID: storeID}
		item.Product, err = scanProduct(rows, &item.Quantity, &item.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("scan stock item: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stock: %w", err)
	}
	return items, nil
}

func (r *StockRepository) GetQuantities(ctx context.Context, storeID int64, productIDs []int64) (map[int64]int, error) {
	rows, err := r.db.q(ctx).Query(ctx,
		`SELECT product_id, quantity FROM stock WHERE store_id = $1 AND product_id = ANY($2)`,
		storeID, productIDs)
	if err != nil {
		return nil, fmt.Errorf("query stock quantities: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]int, len(productIDs))
	for rows.Next() {
		var (
			productID int64
			qty       int
		)
		if err := rows.Scan(&productID, &qty); err != nil {
			return nil, fmt.Errorf("scan stock quantity: %w", err)
		}
		out[productID] = qty
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stock quantities: %w", err)
	}
	return out, nil
}

// Decrease списывает остаток одним условным UPDATE: проверка и изменение
// атомарны, поэтому остаток не уйдёт в минус даже при конкурентных продажах.
func (r *StockRepository) Decrease(ctx context.Context, storeID, productID int64, quantity int) error {
	q := r.db.q(ctx)
	tag, err := q.Exec(ctx, `
		UPDATE stock
		SET quantity = quantity - $3, updated_at = now()
		WHERE store_id = $1 AND product_id = $2 AND quantity >= $3`,
		storeID, productID, quantity)
	if err != nil {
		return fmt.Errorf("decrease stock: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}

	var available int
	err = q.QueryRow(ctx,
		`SELECT quantity FROM stock WHERE store_id = $1 AND product_id = $2`,
		storeID, productID).Scan(&available)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read stock: %w", err)
	}
	return &domain.InsufficientStockError{ProductID: productID, Requested: quantity, Available: available}
}
