//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/service"
)

const workers = 10

func mixedInput(saleID, key string) service.PayPartsInput {
	return service.PayPartsInput{
		StoreID:        1,
		SaleID:         saleID,
		IdempotencyKey: key,
		Parts: []service.PaymentPartInput{
			{Method: domain.PaymentMethodCash, AmountUZS: 500_000},
			{Method: domain.PaymentMethodCard, AmountUZS: 350_000},
		},
	}
}

func (e env) countIdempotencyKeys(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM payment_idempotency_keys`).Scan(&n); err != nil {
		t.Fatalf("count idempotency keys: %v", err)
	}
	return n
}

func (e env) assertBasketStock(t *testing.T, want int) {
	t.Helper()
	for productID := int64(1); productID <= 3; productID++ {
		if got := e.stock(t, 1, productID); got != want {
			t.Errorf("stock of product %d = %d, want %d", productID, got, want)
		}
	}
}

func (e env) mustCreate(t *testing.T) domain.Sale {
	t.Helper()
	sale, err := e.sales.Create(context.Background(), basket)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return sale
}

func TestPayParts_MixedPaymentFlow(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)

	paid, err := e.sales.PayParts(ctx, mixedInput(sale.ID, "flow-key-0001"))
	if err != nil {
		t.Fatalf("pay parts: %v", err)
	}
	if paid.Status != domain.SaleStatusPaid || paid.Payment != nil || len(paid.Payments) != 2 ||
		paid.Payments[0].Method != domain.PaymentMethodCash || paid.Payments[0].AmountUZS != 500_000 || paid.Payments[0].PartNo != 0 ||
		paid.Payments[1].Method != domain.PaymentMethodCard || paid.Payments[1].AmountUZS != 350_000 || paid.Payments[1].PartNo != 1 {
		t.Fatalf("unexpected paid sale: %+v (payments %+v)", paid, paid.Payments)
	}
	e.assertBasketStock(t, 4)

	// Отчётность по способам оплаты берёт суммы из сохранённых частей.
	var cash, card int64
	err = e.pool.QueryRow(ctx, `
		SELECT coalesce(sum(amount_uzs) FILTER (WHERE method = 'cash'), 0),
		       coalesce(sum(amount_uzs) FILTER (WHERE method = 'card'), 0)
		FROM payments WHERE sale_id = $1`, sale.ID).Scan(&cash, &card)
	if err != nil || cash != 500_000 || card != 350_000 {
		t.Fatalf("stored parts: cash=%d card=%d err=%v", cash, card, err)
	}

	replay, err := e.sales.PayParts(ctx, mixedInput(sale.ID, "flow-key-0001"))
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replay.Payments[0].ID != paid.Payments[0].ID || replay.Payments[1].ID != paid.Payments[1].ID {
		t.Fatalf("replay must return the same parts: %+v vs %+v", replay.Payments, paid.Payments)
	}
	if got := e.countPayments(t, sale.ID); got != 2 {
		t.Errorf("payments = %d, want 2", got)
	}
	e.assertBasketStock(t, 4)
}

func TestPayParts_ConcurrentDifferentKeysChargeOnce(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)

	var (
		wg                   sync.WaitGroup
		mu                   sync.Mutex
		succeeded, conflicts int
	)
	for i := range workers {
		wg.Go(func() {
			_, err := e.sales.PayParts(ctx, mixedInput(sale.ID, fmt.Sprintf("concurrent-key-%02d", i)))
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
	if got := e.countPayments(t, sale.ID); got != 2 {
		t.Errorf("payments = %d, want 2", got)
	}
	if got := e.countIdempotencyKeys(t); got != 1 {
		t.Errorf("idempotency keys = %d, want 1", got)
	}
	e.assertBasketStock(t, 4)
}

func TestPayParts_ConcurrentSameKeyChargesOnce(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []domain.Sale
	)
	for range workers {
		wg.Go(func() {
			got, err := e.sales.PayParts(ctx, mixedInput(sale.ID, "same-key-0001"))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				results = append(results, got)
			case errors.Is(err, domain.ErrSaleAlreadyPaid), errors.Is(err, domain.ErrIdempotencyKeyConflict):
				// допустимо по требованиям: «тот же результат либо 409»
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()

	if len(results) == 0 {
		t.Fatal("at least one request must succeed")
	}
	for _, r := range results {
		if len(r.Payments) != 2 || r.Payments[0].ID != results[0].Payments[0].ID || r.Payments[1].ID != results[0].Payments[1].ID {
			t.Fatalf("all successful responses must carry the same parts: %+v vs %+v", r.Payments, results[0].Payments)
		}
	}
	if got := e.countPayments(t, sale.ID); got != 2 {
		t.Errorf("payments = %d, want 2", got)
	}
	if got := e.countIdempotencyKeys(t); got != 1 {
		t.Errorf("idempotency keys = %d, want 1", got)
	}
	e.assertBasketStock(t, 4)
}

func TestPayParts_ConcurrentSameKeyDifferentSales(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	saleA, saleB := e.mustCreate(t), e.mustCreate(t)

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, id := range []string{saleA.ID, saleB.ID} {
		wg.Go(func() {
			_, errs[i] = e.sales.PayParts(ctx, mixedInput(id, "shared-key-0001"))
		})
	}
	wg.Wait()

	var ok, conflict int
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, domain.ErrIdempotencyKeyConflict):
			conflict++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok = %d, conflict = %d; want 1 and 1 (errs %v)", ok, conflict, errs)
	}
	if total := e.countPayments(t, saleA.ID) + e.countPayments(t, saleB.ID); total != 2 {
		t.Errorf("payments across both sales = %d, want 2", total)
	}
	e.assertBasketStock(t, 4)
}

func TestPay_OldAndNewEndpointsConcurrently(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)

	var (
		wg                   sync.WaitGroup
		mu                   sync.Mutex
		succeeded, conflicts int
	)
	for i := range workers {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				_, err = e.sales.Pay(ctx, service.PayInput{StoreID: 1, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000})
			} else {
				_, err = e.sales.PayParts(ctx, mixedInput(sale.ID, fmt.Sprintf("mixed-old-new-%02d", i)))
			}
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
	got, err := e.sales.Get(ctx, 1, sale.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var sum int64
	for _, p := range got.Payments {
		sum += p.AmountUZS
	}
	if got.Status != domain.SaleStatusPaid || sum != 850_000 || e.countPayments(t, sale.ID) != len(got.Payments) {
		t.Fatalf("exactly one payment must be stored: %+v", got.Payments)
	}
	e.assertBasketStock(t, 4)
}

// --- откат при ошибке на любом шаге ---

var errInjected = errors.New("injected failure")

// failingPayments падает при вставке части с номером failOnPart (предыдущие части уже вставлены).
type failingPayments struct {
	service.PaymentRepository
	failOnPart int
}

func (r failingPayments) Create(ctx context.Context, p *domain.Payment) error {
	if p.PartNo == r.failOnPart {
		return errInjected
	}
	return r.PaymentRepository.Create(ctx, p)
}

// failingSales падает на MarkPaid; если задан cancel — вместо этого отменяет контекст.
type failingSales struct {
	service.SaleRepository
	cancel context.CancelFunc
}

func (r failingSales) MarkPaid(ctx context.Context, storeID int64, saleID string, paidAt time.Time) error {
	if r.cancel != nil {
		r.cancel()
		return r.SaleRepository.MarkPaid(ctx, storeID, saleID, paidAt)
	}
	return errInjected
}

// failingIdempotency сохраняет ключ в БД, а затем сообщает об ошибке.
type failingIdempotency struct{ service.IdempotencyRepository }

func (r failingIdempotency) Create(ctx context.Context, rec *domain.IdempotencyRecord) error {
	if err := r.IdempotencyRepository.Create(ctx, rec); err != nil {
		return err
	}
	return errInjected
}

func TestPayParts_RollbackOnAnyStep(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, e env)
		wrap    func(d *service.SaleDeps, cancel context.CancelFunc)
		wantErr error
	}{
		{
			name: "insufficient stock",
			prepare: func(t *testing.T, e env) {
				if _, err := e.pool.Exec(context.Background(), `UPDATE stock SET quantity = 0 WHERE store_id = 1 AND product_id = 3`); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: domain.ErrInsufficientStock,
		},
		{
			name:    "idempotency key insert",
			wrap:    func(d *service.SaleDeps, _ context.CancelFunc) { d.Idempotency = failingIdempotency{d.Idempotency} },
			wantErr: errInjected,
		},
		{
			name:    "second payment part insert",
			wrap:    func(d *service.SaleDeps, _ context.CancelFunc) { d.Payments = failingPayments{d.Payments, 1} },
			wantErr: errInjected,
		},
		{
			name:    "mark sale paid",
			wrap:    func(d *service.SaleDeps, _ context.CancelFunc) { d.Sales = failingSales{SaleRepository: d.Sales} },
			wantErr: errInjected,
		},
		{
			name: "context cancelled",
			wrap: func(d *service.SaleDeps, cancel context.CancelFunc) {
				d.Sales = failingSales{SaleRepository: d.Sales, cancel: cancel}
			},
			wantErr: context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setup(t)
			sale := e.mustCreate(t)
			if tt.prepare != nil {
				tt.prepare(t, e)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			svc := e.sales
			if tt.wrap != nil {
				svc = e.newSaleService(func(d *service.SaleDeps) { tt.wrap(d, cancel) })
			}

			_, err := svc.PayParts(ctx, mixedInput(sale.ID, "rollback-key-0001"))

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if got := e.countPayments(t, sale.ID); got != 0 {
				t.Errorf("payments = %d, want 0", got)
			}
			if got := e.countIdempotencyKeys(t); got != 0 {
				t.Errorf("idempotency keys = %d, want 0", got)
			}
			if got := e.stock(t, 1, 1); got != 5 {
				t.Errorf("product 1 stock = %d, want 5 (rolled back)", got)
			}
			got, err := e.sales.Get(context.Background(), 1, sale.ID)
			if err != nil || got.Status != domain.SaleStatusPending || len(got.Payments) != 0 {
				t.Fatalf("sale must stay pending without payments: %+v, err %v", got, err)
			}
		})
	}
}

// Оплаты, сохранённые до миграции 0003 (или старой версией сервиса во время
// rolling deploy — без part_no), читаются в новом формате.
func TestPayments_LegacyRowsAreReadable(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	sale := e.mustCreate(t)

	if _, err := e.pool.Exec(ctx, `INSERT INTO payments (sale_id, method, amount_uzs) VALUES ($1, 'card', 850000)`, sale.ID); err != nil {
		t.Fatalf("insert legacy payment: %v", err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE sales SET status = 'paid', paid_at = now() WHERE id = $1`, sale.ID); err != nil {
		t.Fatalf("mark paid: %v", err)
	}

	got, err := e.sales.Get(ctx, 1, sale.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Payments) != 1 || got.Payments[0].PartNo != 0 || got.Payment == nil || got.Payment.ID != got.Payments[0].ID {
		t.Fatalf("legacy payment: payments %+v, payment %+v", got.Payments, got.Payment)
	}

	// Повторная оплата такой продажи новым эндпоинтом отклоняется.
	if _, err := e.sales.PayParts(ctx, mixedInput(sale.ID, "legacy-key-0001")); !errors.Is(err, domain.ErrSaleAlreadyPaid) {
		t.Fatalf("pay legacy-paid sale: err = %v, want ErrSaleAlreadyPaid", err)
	}
}
