//go:build integration

// Интеграционные тесты против реального PostgreSQL.
// Запуск: make test-integration (нужен docker compose up -d postgres).
package postgres_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/migrate"
	"example.com/retail-checkout-service/internal/repository/postgres"
	"example.com/retail-checkout-service/internal/service"
	"example.com/retail-checkout-service/migrations"
)

type env struct {
	pool  *pgxpool.Pool
	sales *service.SaleService
}

func setup(t *testing.T) env {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()

	pool, err := postgres.NewPool(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := migrate.Up(ctx, pool, migrations.FS, nil); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, err = pool.Exec(ctx, `
		TRUNCATE payment_idempotency_keys, payments, sale_items, sales, stock, products, stores RESTART IDENTITY CASCADE;
		INSERT INTO stores (id, code, name, city, is_active) VALUES
			(1, 'TAS-CHL-01', 'Чиланзар', 'Ташкент', TRUE),
			(2, 'TAS-YUN-01', 'Юнусабад', 'Ташкент', TRUE);
		INSERT INTO products (id, sku, name, price_uzs) VALUES
			(1, 'SNK-RUN-42', 'Кроссовки беговые, р. 42', 650000),
			(2, 'TSH-BAS-M',  'Футболка хлопковая базовая, M', 115000),
			(3, 'CAP-BSB-01', 'Бейсболка', 85000);
		INSERT INTO stock (store_id, product_id, quantity) VALUES
			(1, 1, 5), (1, 2, 5), (1, 3, 5);`)
	if err != nil {
		t.Fatalf("prepare fixtures: %v", err)
	}

	e := env{pool: pool}
	e.sales = e.newSaleService(nil)
	return e
}

// newSaleService собирает SaleService на реальных postgres-репозиториях;
// wrap (если задан) может подменить зависимости, например декораторами с ошибками.
func (e env) newSaleService(wrap func(*service.SaleDeps)) *service.SaleService {
	db := postgres.NewDB(e.pool)
	deps := service.SaleDeps{
		Tx:          db,
		Stores:      postgres.NewStoreRepository(db),
		Products:    postgres.NewProductRepository(db),
		Stock:       postgres.NewStockRepository(db),
		Sales:       postgres.NewSaleRepository(db),
		Payments:    postgres.NewPaymentRepository(db),
		Idempotency: postgres.NewIdempotencyRepository(db),
	}
	if wrap != nil {
		wrap(&deps)
	}
	return service.NewSaleService(deps)
}

func (e env) stock(t *testing.T, storeID, productID int64) int {
	t.Helper()
	var qty int
	err := e.pool.QueryRow(context.Background(),
		`SELECT quantity FROM stock WHERE store_id = $1 AND product_id = $2`, storeID, productID).Scan(&qty)
	if err != nil {
		t.Fatalf("read stock: %v", err)
	}
	return qty
}

func (e env) countPayments(t *testing.T, saleID string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM payments WHERE sale_id = $1`, saleID).Scan(&n); err != nil {
		t.Fatalf("count payments: %v", err)
	}
	return n
}

var basket = service.CreateSaleInput{
	StoreID:   1,
	CashierID: "cashier-07",
	Items: []service.CreateSaleItemInput{
		{ProductID: 1, Quantity: 1},
		{ProductID: 2, Quantity: 1},
		{ProductID: 3, Quantity: 1},
	},
}

func TestSaleFlow(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	sale, err := e.sales.Create(ctx, basket)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if sale.TotalUZS != 850_000 || sale.VATUZS != 91_071 || len(sale.Items) != 3 {
		t.Fatalf("unexpected sale: %+v", sale)
	}

	paid, err := e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000})
	if err != nil {
		t.Fatalf("pay: %v", err)
	}
	if paid.Status != domain.SaleStatusPaid || paid.PaidAt == nil || paid.Payment == nil || paid.Payment.Method != domain.PaymentMethodCard {
		t.Fatalf("unexpected paid sale: %+v (payment %+v)", paid, paid.Payment)
	}
	if got := e.stock(t, 1, 1); got != 4 {
		t.Errorf("stock = %d, want 4", got)
	}

	_, err = e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000})
	if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
		t.Fatalf("second pay: err = %v, want ErrSaleAlreadyPaid", err)
	}

	if _, err := e.sales.Get(ctx, 2, sale.ID); !errors.Is(err, domain.ErrSaleNotFound) {
		t.Fatalf("get from another store: err = %v, want ErrSaleNotFound", err)
	}
}

func TestPay_ConcurrentRequestsChargeOnce(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	sale, err := e.sales.Create(ctx, basket)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	const workers = 10
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		conflicts int
	)
	for range workers {
		wg.Go(func() {
			_, err := e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, domain.ErrSaleAlreadyPaid):
				conflicts++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()

	if succeeded != 1 || conflicts != workers-1 {
		t.Fatalf("succeeded = %d, conflicts = %d; want 1 and %d", succeeded, conflicts, workers-1)
	}
	if got := e.countPayments(t, sale.ID); got != 1 {
		t.Errorf("payments = %d, want 1", got)
	}
	if got := e.stock(t, 1, 1); got != 4 {
		t.Errorf("stock = %d, want 4 (decreased once)", got)
	}
}

func TestPay_RollbackOnInsufficientStock(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	sale, err := e.sales.Create(ctx, basket)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE stock SET quantity = 0 WHERE store_id = 1 AND product_id = 3`); err != nil {
		t.Fatal(err)
	}

	_, err = e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000})
	if !errors.Is(err, domain.ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}

	if got := e.stock(t, 1, 1); got != 5 {
		t.Errorf("product 1 stock = %d, want 5 (rolled back)", got)
	}
	if got := e.countPayments(t, sale.ID); got != 0 {
		t.Errorf("payments = %d, want 0", got)
	}
	got, err := e.sales.Get(ctx, 1, sale.ID)
	if err != nil || got.Status != domain.SaleStatusPending {
		t.Fatalf("sale must stay pending: %+v, err %v", got, err)
	}
}

func TestPaymentsUniqueConstraintMapsToAlreadyPaid(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	sale, err := e.sales.Create(ctx, basket)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	repo := postgres.NewPaymentRepository(postgres.NewDB(e.pool))
	first := domain.Payment{SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000, CreatedAt: sale.CreatedAt}
	if err := repo.Create(ctx, &first); err != nil {
		t.Fatalf("first payment: %v", err)
	}
	second := first
	if err := repo.Create(ctx, &second); !errors.Is(err, domain.ErrSaleAlreadyPaid) {
		t.Fatalf("second payment: err = %v, want ErrSaleAlreadyPaid", err)
	}
}
