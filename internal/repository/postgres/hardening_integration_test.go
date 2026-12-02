//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/repository/postgres"
	"example.com/retail-checkout-service/internal/service"
)

const pgLockNotAvailable = "55P03"

// poolWithParams открывает отдельный пул к тестовой БД с дополнительными
// параметрами в URL (например, коротким lock_timeout).
func poolWithParams(t *testing.T, params string) *pgxpool.Pool {
	t.Helper()
	pool, err := postgres.NewPool(context.Background(), os.Getenv("TEST_DATABASE_URL")+"&"+params)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// pool.Close ждёт возврата всех соединений. Если транзакция «утекла»
	// (например, не откатилась после паники), тест падает, а не зависает.
	t.Cleanup(func() {
		closed := make(chan struct{})
		go func() { pool.Close(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Error("pool did not close: a connection with an open transaction was not returned")
		}
	})
	return pool
}

func isLockTimeout(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == pgLockNotAvailable
}

// Паника внутри WithinTx откатывает транзакцию и освобождает блокировку
// продажи. Раньше транзакция оставалась открытой, а строка — заблокированной.
func TestWithinTx_PanicReleasesLocks(t *testing.T) {
	e := setup(t)
	sale := e.mustCreate(t)

	pool := poolWithParams(t, "lock_timeout=500ms")
	db := postgres.NewDB(pool)
	sales := postgres.NewSaleRepository(db)
	stock := postgres.NewStockRepository(db)

	func() {
		defer func() {
			if v := recover(); v != "boom" {
				t.Fatalf("panic must be propagated, got %v", v)
			}
		}()
		_ = db.WithinTx(context.Background(), func(ctx context.Context) error {
			if _, err := sales.GetForUpdate(ctx, 1, sale.ID); err != nil {
				t.Fatal(err)
			}
			if err := stock.Decrease(ctx, 1, 1, 1); err != nil {
				t.Fatal(err)
			}
			panic("boom")
		})
	}()

	err := db.WithinTx(context.Background(), func(ctx context.Context) error {
		_, err := sales.GetForUpdate(ctx, 1, sale.ID)
		return err
	})
	if err != nil {
		t.Fatalf("sale must not stay locked after a panic: %v", err)
	}
	if got := e.stock(t, 1, 1); got != 5 {
		t.Errorf("stock = %d, want 5 (decrease rolled back)", got)
	}
}

// Оплата продажи, заблокированной зависшей транзакцией, завершается ошибкой
// через lock_timeout, а не ждёт бесконечно, занимая соединение пула.
func TestPay_LockTimeoutInsteadOfHanging(t *testing.T) {
	e := setup(t)
	sale := e.mustCreate(t)
	ctx := context.Background()

	holder, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT 1 FROM sales WHERE id = $1 FOR UPDATE`, sale.ID); err != nil {
		t.Fatal(err)
	}

	svc := service.NewSaleService(saleDeps(postgres.NewDB(poolWithParams(t, "lock_timeout=300ms"))))
	start := time.Now()
	_, err = svc.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000})
	if !isLockTimeout(err) {
		t.Fatalf("err = %v, want lock_timeout (55P03)", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("pay waited %s, lock_timeout must stop it much earlier", elapsed)
	}
}

func saleDeps(db *postgres.DB) service.SaleDeps {
	return service.SaleDeps{
		Tx:          db,
		Stores:      postgres.NewStoreRepository(db),
		Products:    postgres.NewProductRepository(db),
		Stock:       postgres.NewStockRepository(db),
		Sales:       postgres.NewSaleRepository(db),
		Payments:    postgres.NewPaymentRepository(db),
		Idempotency: postgres.NewIdempotencyRepository(db),
	}
}

// Смена статуса фильтруется по store_id и возвращает доменные ошибки.
func TestMarkStatus_StoreFilterAndDomainErrors(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	db := postgres.NewDB(e.pool)
	sales := postgres.NewSaleRepository(db)
	at := time.Now().UTC()

	paid := e.mustCreate(t)
	cancelled := e.mustCreate(t)
	pending := e.mustCreate(t)
	if err := sales.MarkPaid(ctx, 1, paid.ID, at); err != nil {
		t.Fatalf("mark paid: %v", err)
	}
	if err := sales.MarkCancelled(ctx, 1, cancelled.ID, at); err != nil {
		t.Fatalf("mark cancelled: %v", err)
	}

	tests := []struct {
		name    string
		storeID int64
		saleID  string
		want    error
	}{
		{"another store", 2, pending.ID, domain.ErrSaleNotFound},
		{"unknown sale", 1, "00000000-0000-4000-8000-000000000000", domain.ErrSaleNotFound},
		{"already paid", 1, paid.ID, domain.ErrSaleAlreadyPaid},
		{"cancelled", 1, cancelled.ID, domain.ErrSaleCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := sales.MarkPaid(ctx, tt.storeID, tt.saleID, at); !errors.Is(err, tt.want) {
				t.Errorf("MarkPaid: err = %v, want %v", err, tt.want)
			}
			if err := sales.MarkCancelled(ctx, tt.storeID, tt.saleID, at); !errors.Is(err, tt.want) {
				t.Errorf("MarkCancelled: err = %v, want %v", err, tt.want)
			}
		})
	}

	// Продажа другого магазина не изменилась.
	got, err := e.sales.Get(ctx, 1, pending.ID)
	if err != nil || got.Status != domain.SaleStatusPending {
		t.Fatalf("sale must stay pending, got %s, err %v", got.Status, err)
	}
}

func TestPaymentsListBySaleID_FiltersByStore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)
	if _, err := e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000}); err != nil {
		t.Fatal(err)
	}
	payments := postgres.NewPaymentRepository(postgres.NewDB(e.pool))

	own, err := payments.ListBySaleID(ctx, 1, sale.ID)
	if err != nil || len(own) != 1 {
		t.Fatalf("own store: %d payments, err %v; want 1", len(own), err)
	}
	foreign, err := payments.ListBySaleID(ctx, 2, sale.ID)
	if err != nil || foreign == nil || len(foreign) != 0 {
		t.Fatalf("another store must get an empty non-nil slice, got %#v, err %v", foreign, err)
	}
}

// Последнюю единицу товара одновременно оплачивают две разные продажи:
// остаток списывается ровно один раз и не уходит в минус.
func TestPay_LastUnitSoldOnce(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE stock SET quantity = 1 WHERE store_id = 1 AND product_id = 1`); err != nil {
		t.Fatal(err)
	}
	oneSneaker := service.CreateSaleInput{StoreID: 1, CashierID: "c1", Items: []service.CreateSaleItemInput{{ProductID: 1, Quantity: 1}}}

	sales := make([]domain.Sale, workers)
	for i := range sales {
		sale, err := e.sales.Create(ctx, oneSneaker)
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		sales[i] = sale
	}

	var (
		wg           sync.WaitGroup
		mu           sync.Mutex
		succeeded    int
		insufficient int
	)
	for _, sale := range sales {
		wg.Go(func() {
			_, err := e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 650_000})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, domain.ErrInsufficientStock):
				insufficient++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()

	if succeeded != 1 || insufficient != workers-1 {
		t.Fatalf("succeeded = %d, insufficient = %d; want 1 and %d", succeeded, insufficient, workers-1)
	}
	if got := e.stock(t, 1, 1); got != 0 {
		t.Errorf("stock = %d, want 0", got)
	}
}

// Продажи с одинаковыми товарами в разном порядке оплачиваются конкурентно
// без взаимоблокировок: остатки блокируются в порядке product_id.
func TestPay_OppositeItemOrderDoesNotDeadlock(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE stock SET quantity = 1000 WHERE store_id = 1`); err != nil {
		t.Fatal(err)
	}
	forward := service.CreateSaleInput{StoreID: 1, CashierID: "c1", Items: []service.CreateSaleItemInput{
		{ProductID: 1, Quantity: 1}, {ProductID: 2, Quantity: 1}, {ProductID: 3, Quantity: 1}}}
	backward := service.CreateSaleInput{StoreID: 1, CashierID: "c1", Items: []service.CreateSaleItemInput{
		{ProductID: 3, Quantity: 1}, {ProductID: 2, Quantity: 1}, {ProductID: 1, Quantity: 1}}}

	const pairs = 20
	sales := make([]domain.Sale, 0, 2*pairs)
	for range pairs {
		for _, in := range []service.CreateSaleInput{forward, backward} {
			sale, err := e.sales.Create(ctx, in)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			sales = append(sales, sale)
		}
	}

	var wg sync.WaitGroup
	for _, sale := range sales {
		wg.Go(func() {
			if _, err := e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000}); err != nil {
				t.Errorf("pay %s: %v", sale.ID, err)
			}
		})
	}
	wg.Wait()

	for productID := int64(1); productID <= 3; productID++ {
		if got := e.stock(t, 1, productID); got != 1000-2*pairs {
			t.Errorf("stock of product %d = %d, want %d", productID, got, 1000-2*pairs)
		}
	}
}
