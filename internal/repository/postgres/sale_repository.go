package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"example.com/retail-checkout-service/internal/domain"
)

// --- sales ---

type SaleRepository struct{ db *DB }

func NewSaleRepository(db *DB) *SaleRepository { return &SaleRepository{db: db} }

// Create вставляет продажу и её строки. Должен вызываться внутри транзакции,
// иначе при ошибке на строках останется «осиротевшая» продажа.
func (r *SaleRepository) Create(ctx context.Context, sale *domain.Sale) error {
	q := r.db.q(ctx)
	err := q.QueryRow(ctx, `
		INSERT INTO sales (store_id, cashier_id, status, subtotal_uzs, discount_uzs, total_uzs, vat_uzs, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id::text`,
		sale.StoreID, sale.CashierID, string(sale.Status),
		sale.SubtotalUZS, sale.DiscountUZS, sale.TotalUZS, sale.VATUZS, sale.CreatedAt,
	).Scan(&sale.ID)
	if err != nil {
		return fmt.Errorf("insert sale: %w", err)
	}

	for i := range sale.Items {
		it := &sale.Items[i]
		err := q.QueryRow(ctx, `
			INSERT INTO sale_items (sale_id, product_id, sku, name, unit_price_uzs, quantity, line_total_uzs)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id`,
			sale.ID, it.ProductID, it.SKU, it.Name, it.UnitPriceUZS, it.Quantity, it.LineTotalUZS,
		).Scan(&it.ID)
		if err != nil {
			return fmt.Errorf("insert sale item (product %d): %w", it.ProductID, err)
		}
	}
	return nil
}

func (r *SaleRepository) GetByID(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	return r.get(ctx, storeID, saleID, false)
}

func (r *SaleRepository) GetForUpdate(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if _, ok := ctx.Value(txKey{}).(pgx.Tx); !ok {
		return domain.Sale{}, errors.New("GetForUpdate must be called within a transaction")
	}
	return r.get(ctx, storeID, saleID, true)
}

func (r *SaleRepository) get(ctx context.Context, storeID int64, saleID string, forUpdate bool) (domain.Sale, error) {
	query := `
		SELECT id::text, store_id, cashier_id, status, subtotal_uzs, discount_uzs, total_uzs, vat_uzs,
		       created_at, paid_at, cancelled_at
		FROM sales
		WHERE id = $1 AND store_id = $2`
	if forUpdate {
		query += ` FOR UPDATE`
	}

	var (
		s      domain.Sale
		status string
	)
	err := r.db.q(ctx).QueryRow(ctx, query, saleID, storeID).Scan(
		&s.ID, &s.StoreID, &s.CashierID, &status, &s.SubtotalUZS, &s.DiscountUZS, &s.TotalUZS, &s.VATUZS,
		&s.CreatedAt, &s.PaidAt, &s.CancelledAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Sale{}, domain.ErrSaleNotFound
	}
	if err != nil {
		return domain.Sale{}, fmt.Errorf("get sale %s: %w", saleID, err)
	}
	s.Status = domain.SaleStatus(status)

	s.Items, err = r.listItems(ctx, s.ID)
	if err != nil {
		return domain.Sale{}, err
	}
	return s, nil
}

func (r *SaleRepository) listItems(ctx context.Context, saleID string) ([]domain.SaleItem, error) {
	rows, err := r.db.q(ctx).Query(ctx, `
		SELECT id, product_id, sku, name, unit_price_uzs, quantity, line_total_uzs
		FROM sale_items
		WHERE sale_id = $1
		ORDER BY id`, saleID)
	if err != nil {
		return nil, fmt.Errorf("query sale items: %w", err)
	}
	defer rows.Close()

	items := make([]domain.SaleItem, 0)
	for rows.Next() {
		var it domain.SaleItem
		if err := rows.Scan(&it.ID, &it.ProductID, &it.SKU, &it.Name, &it.UnitPriceUZS, &it.Quantity, &it.LineTotalUZS); err != nil {
			return nil, fmt.Errorf("scan sale item: %w", err)
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (r *SaleRepository) MarkPaid(ctx context.Context, saleID string, paidAt time.Time) error {
	return r.transition(ctx, saleID, domain.SaleStatusPaid, "paid_at", paidAt)
}

func (r *SaleRepository) MarkCancelled(ctx context.Context, saleID string, cancelledAt time.Time) error {
	return r.transition(ctx, saleID, domain.SaleStatusCancelled, "cancelled_at", cancelledAt)
}

// transition переводит продажу из pending в целевой статус.
// column — только константы из этого файла, не пользовательский ввод.
func (r *SaleRepository) transition(ctx context.Context, saleID string, to domain.SaleStatus, column string, at time.Time) error {
	tag, err := r.db.q(ctx).Exec(ctx,
		`UPDATE sales SET status = $2, `+column+` = $3 WHERE id = $1 AND status = 'pending'`,
		saleID, string(to), at)
	if err != nil {
		return fmt.Errorf("update sale status: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("sale %s is not pending, cannot move to %s", saleID, to)
	}
	return nil
}

// --- payments ---

type PaymentRepository struct{ db *DB }

func NewPaymentRepository(db *DB) *PaymentRepository { return &PaymentRepository{db: db} }

// constraint из migrations/0002_create_sales.sql
const paymentsSaleIDUniq = "payments_sale_id_uniq"

func (r *PaymentRepository) Create(ctx context.Context, p *domain.Payment) error {
	err := r.db.q(ctx).QueryRow(ctx, `
		INSERT INTO payments (sale_id, method, amount_uzs, created_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text`,
		p.SaleID, string(p.Method), p.AmountUZS, p.CreatedAt,
	).Scan(&p.ID)
	if isUniqueViolation(err, paymentsSaleIDUniq) {
		return domain.ErrSaleAlreadyPaid
	}
	if err != nil {
		return fmt.Errorf("insert payment: %w", err)
	}
	return nil
}

func (r *PaymentRepository) GetBySaleID(ctx context.Context, saleID string) (*domain.Payment, error) {
	var (
		p      domain.Payment
		method string
	)
	err := r.db.q(ctx).QueryRow(ctx, `
		SELECT id::text, sale_id::text, method, amount_uzs, created_at
		FROM payments
		WHERE sale_id = $1`, saleID,
	).Scan(&p.ID, &p.SaleID, &method, &p.AmountUZS, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get payment for sale %s: %w", saleID, err)
	}
	p.Method = domain.PaymentMethod(method)
	return &p, nil
}
