package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/service"
)

const testKey = "7f3c9a2e-5b1d-4c8e-9f0a-1b2c3d4e5f60"

func cashAndCard(cash, card int64) []service.PaymentPartInput {
	return []service.PaymentPartInput{
		{Method: domain.PaymentMethodCash, AmountUZS: cash},
		{Method: domain.PaymentMethodCard, AmountUZS: card},
	}
}

func payPartsInput(saleID string, parts []service.PaymentPartInput) service.PayPartsInput {
	return service.PayPartsInput{StoreID: storeChilanzar, SaleID: saleID, IdempotencyKey: testKey, Parts: parts}
}

func assertBasketStock(t *testing.T, f fixture, sneakers, tshirt, caps int) {
	t.Helper()
	want := map[int64]int{productSneakers: sneakers, productTShirt: tshirt, productCap: caps}
	for productID, w := range want {
		if got := f.st.StockOf(storeChilanzar, productID); got != w {
			t.Errorf("stock of product %d = %d, want %d", productID, got, w)
		}
	}
}

func assertPendingWithoutPayments(t *testing.T, f fixture, saleID string) {
	t.Helper()
	got, err := f.svc.Get(context.Background(), storeChilanzar, saleID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != domain.SaleStatusPending || got.Payment != nil || len(got.Payments) != 0 {
		t.Fatalf("sale must stay pending without payments, got %s / %+v / %+v", got.Status, got.Payment, got.Payments)
	}
	if n := len(f.st.PaymentsOf(saleID)); n != 0 {
		t.Fatalf("stored payments = %d, want 0", n)
	}
}

// Сценарий из задачи CHK-142: чек на 850 000, 500 000 наличными + 350 000 картой.
func TestPayParts_CashAndCard(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	paid, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))
	if err != nil {
		t.Fatalf("pay parts: %v", err)
	}

	if paid.Status != domain.SaleStatusPaid || paid.PaidAt == nil {
		t.Errorf("sale must be paid, got status=%s paid_at=%v", paid.Status, paid.PaidAt)
	}
	if paid.Payment != nil {
		t.Errorf("deprecated payment must be nil for a mixed payment, got %+v", paid.Payment)
	}
	if len(paid.Payments) != 2 {
		t.Fatalf("payments = %+v, want 2 parts", paid.Payments)
	}
	wantParts := []struct {
		method domain.PaymentMethod
		amount int64
	}{{domain.PaymentMethodCash, 500_000}, {domain.PaymentMethodCard, 350_000}}
	for i, w := range wantParts {
		p := paid.Payments[i]
		if p.ID == "" || p.SaleID != sale.ID || p.PartNo != i || p.Method != w.method || p.AmountUZS != w.amount || !p.CreatedAt.Equal(fixedNow) {
			t.Errorf("part %d = %+v, want %s %d", i, p, w.method, w.amount)
		}
	}
	assertBasketStock(t, f, 4, 9, 2)
	if !f.st.HasIdempotencyKey(testKey) {
		t.Error("idempotency key must be stored after a successful payment")
	}
}

func TestPayParts_SingleMethod(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	paid, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, []service.PaymentPartInput{
		{Method: domain.PaymentMethodCard, AmountUZS: 850_000},
	}))
	if err != nil {
		t.Fatalf("pay parts: %v", err)
	}

	if paid.Status != domain.SaleStatusPaid || len(paid.Payments) != 1 {
		t.Fatalf("unexpected sale: status=%s payments=%+v", paid.Status, paid.Payments)
	}
	if paid.Payment == nil || paid.Payment.ID != paid.Payments[0].ID || paid.Payment.Method != domain.PaymentMethodCard {
		t.Errorf("deprecated payment must mirror the single part, got %+v", paid.Payment)
	}
	assertBasketStock(t, f, 4, 9, 2)
}

func TestPayParts_AmountMustMatchTotal(t *testing.T) {
	tests := []struct {
		name     string
		parts    []service.PaymentPartInput
		wantText string
	}{
		{"less than total", cashAndCard(500_000, 300_000), "expected 850000 UZS, got 800000 UZS"},
		{"greater than total", cashAndCard(500_000, 400_000), "expected 850000 UZS, got 900000 UZS"},
		{"int64 overflow", cashAndCard(1<<63-1, 1<<63-1), "expected 850000 UZS, got 18446744073709551614 UZS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			sale := mustCreate(t, f, basketInput())

			_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, tt.parts))

			if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
				t.Fatalf("err = %v, want ErrPaymentAmountMismatch", err)
			}
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("message %q does not contain %q", err.Error(), tt.wantText)
			}
			assertPendingWithoutPayments(t, f, sale.ID)
			assertBasketStock(t, f, 5, 10, 3)
			if f.st.HasIdempotencyKey(testKey) {
				t.Error("idempotency key must not be stored for a failed attempt")
			}
		})
	}
}

func TestPayParts_Validation(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	valid := func(mod func(*service.PayPartsInput)) service.PayPartsInput {
		in := payPartsInput(sale.ID, cashAndCard(500_000, 350_000))
		mod(&in)
		return in
	}
	tests := []struct {
		name  string
		in    service.PayPartsInput
		field string
	}{
		{"missing key", valid(func(in *service.PayPartsInput) { in.IdempotencyKey = "" }), "Idempotency-Key"},
		{"key too short", valid(func(in *service.PayPartsInput) { in.IdempotencyKey = "1234567" }), "Idempotency-Key"},
		{"key too long", valid(func(in *service.PayPartsInput) { in.IdempotencyKey = strings.Repeat("k", 65) }), "Idempotency-Key"},
		{"empty parts", valid(func(in *service.PayPartsInput) { in.Parts = nil }), "payments"},
		{"three parts", valid(func(in *service.PayPartsInput) {
			in.Parts = append(cashAndCard(300_000, 300_000), service.PaymentPartInput{Method: domain.PaymentMethodCash, AmountUZS: 250_000})
		}), "payments"},
		{"duplicate method", valid(func(in *service.PayPartsInput) {
			in.Parts = []service.PaymentPartInput{{Method: domain.PaymentMethodCash, AmountUZS: 500_000}, {Method: domain.PaymentMethodCash, AmountUZS: 350_000}}
		}), "payments[1].method"},
		{"unknown method", valid(func(in *service.PayPartsInput) { in.Parts[1].Method = "crypto" }), "payments[1].method"},
		{"empty method", valid(func(in *service.PayPartsInput) { in.Parts[0].Method = "" }), "payments[0].method"},
		{"zero amount", valid(func(in *service.PayPartsInput) { in.Parts[0].AmountUZS = 0 }), "payments[0].amount_uzs"},
		{"negative amount", valid(func(in *service.PayPartsInput) { in.Parts[1].AmountUZS = -350_000 }), "payments[1].amount_uzs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.PayParts(context.Background(), tt.in)
			ve, ok := errors.AsType[*domain.ValidationError](err)
			if !ok || ve.Field != tt.field {
				t.Fatalf("err = %v, want ValidationError on %q", err, tt.field)
			}
		})
	}

	// Ключ из 8 и 64 символов (включая не-ASCII) допустим.
	for _, key := range []string{"12345678", strings.Repeat("я", 64)} {
		in := valid(func(in *service.PayPartsInput) { in.IdempotencyKey = key; in.Parts = cashAndCard(1, 1) })
		if _, err := f.svc.PayParts(context.Background(), in); !errors.Is(err, domain.ErrPaymentAmountMismatch) {
			t.Errorf("key %q: err = %v, want only ErrPaymentAmountMismatch (key itself is valid)", key, err)
		}
	}
	assertPendingWithoutPayments(t, f, sale.ID)
}

func TestPayParts_SaleState(t *testing.T) {
	t.Run("already paid via old endpoint", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000,
		}); err != nil {
			t.Fatalf("pay: %v", err)
		}

		_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))

		if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
			t.Fatalf("err = %v, want ErrSaleAlreadyPaid", err)
		}
		assertBasketStock(t, f, 4, 9, 2)
		if n := len(f.st.PaymentsOf(sale.ID)); n != 1 {
			t.Errorf("payments = %d, want 1", n)
		}
	})

	t.Run("already paid with another key", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000))); err != nil {
			t.Fatalf("first pay: %v", err)
		}

		in := payPartsInput(sale.ID, cashAndCard(500_000, 350_000))
		in.IdempotencyKey = "another-key-0001"
		_, err := f.svc.PayParts(context.Background(), in)

		if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
			t.Fatalf("err = %v, want ErrSaleAlreadyPaid", err)
		}
		if f.st.HasIdempotencyKey("another-key-0001") {
			t.Error("key of a rejected attempt must not be stored")
		}
		assertBasketStock(t, f, 4, 9, 2)
	})

	t.Run("old endpoint after mixed payment", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000))); err != nil {
			t.Fatalf("pay parts: %v", err)
		}

		_, err := f.svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000,
		})

		if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
			t.Fatalf("err = %v, want ErrSaleAlreadyPaid", err)
		}
		if n := len(f.st.PaymentsOf(sale.ID)); n != 2 {
			t.Errorf("payments = %d, want 2", n)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.Cancel(context.Background(), storeChilanzar, sale.ID); err != nil {
			t.Fatalf("cancel: %v", err)
		}

		_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))

		if !errors.Is(err, domain.ErrSaleCancelled) {
			t.Fatalf("err = %v, want ErrSaleCancelled", err)
		}
		if n := len(f.st.PaymentsOf(sale.ID)); n != 0 {
			t.Errorf("payments = %d, want 0", n)
		}
	})

	t.Run("sale of another store", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())

		in := payPartsInput(sale.ID, cashAndCard(500_000, 350_000))
		in.StoreID = storeYunusabad
		_, err := f.svc.PayParts(context.Background(), in)

		if !errors.Is(err, domain.ErrSaleNotFound) {
			t.Fatalf("err = %v, want ErrSaleNotFound", err)
		}
		assertPendingWithoutPayments(t, f, sale.ID)
	})
}

func TestPayParts_InsufficientStockRollsBackAllParts(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	f.st.SetStock(storeChilanzar, productCap, 0)

	_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))

	if !errors.Is(err, domain.ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}
	assertPendingWithoutPayments(t, f, sale.ID)
	assertBasketStock(t, f, 5, 10, 0)
	if f.st.HasIdempotencyKey(testKey) {
		t.Fatal("idempotency key must be rolled back together with the payment")
	}

	// Остаток пополнили — повтор с тем же ключом обрабатывается как новый запрос.
	f.st.SetStock(storeChilanzar, productCap, 1)
	paid, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))
	if err != nil {
		t.Fatalf("retry after restock: %v", err)
	}
	if paid.Status != domain.SaleStatusPaid || len(paid.Payments) != 2 {
		t.Fatalf("unexpected sale after retry: %+v", paid)
	}
	assertBasketStock(t, f, 4, 9, 0)
}

func TestPayParts_Idempotency(t *testing.T) {
	t.Run("same key and body returns the same result", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		in := payPartsInput(sale.ID, cashAndCard(500_000, 350_000))

		first, err := f.svc.PayParts(context.Background(), in)
		if err != nil {
			t.Fatalf("first: %v", err)
		}
		second, err := f.svc.PayParts(context.Background(), in)
		if err != nil {
			t.Fatalf("replay: %v", err)
		}

		if len(second.Payments) != 2 || second.Payments[0].ID != first.Payments[0].ID || second.Payments[1].ID != first.Payments[1].ID {
			t.Fatalf("replay must return the same parts: first %+v, second %+v", first.Payments, second.Payments)
		}
		if second.Status != domain.SaleStatusPaid {
			t.Errorf("status = %s, want paid", second.Status)
		}
		if n := len(f.st.PaymentsOf(sale.ID)); n != 2 {
			t.Errorf("payments = %d, want 2", n)
		}
		assertBasketStock(t, f, 4, 9, 2)
	})

	t.Run("same key, different body", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000))); err != nil {
			t.Fatalf("first: %v", err)
		}

		for _, parts := range [][]service.PaymentPartInput{
			cashAndCard(600_000, 250_000),
			{{Method: domain.PaymentMethodCard, AmountUZS: 350_000}, {Method: domain.PaymentMethodCash, AmountUZS: 500_000}},
			{{Method: domain.PaymentMethodCash, AmountUZS: 850_000}},
		} {
			_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, parts))
			if !errors.Is(err, domain.ErrIdempotencyKeyConflict) {
				t.Errorf("parts %+v: err = %v, want ErrIdempotencyKeyConflict", parts, err)
			}
		}
		assertBasketStock(t, f, 4, 9, 2)
	})

	t.Run("same key, different sale", func(t *testing.T) {
		f := newFixture(t)
		first := mustCreate(t, f, basketInput())
		second := mustCreate(t, f, basketInput())
		if _, err := f.svc.PayParts(context.Background(), payPartsInput(first.ID, cashAndCard(500_000, 350_000))); err != nil {
			t.Fatalf("first: %v", err)
		}

		_, err := f.svc.PayParts(context.Background(), payPartsInput(second.ID, cashAndCard(500_000, 350_000)))

		if !errors.Is(err, domain.ErrIdempotencyKeyConflict) {
			t.Fatalf("err = %v, want ErrIdempotencyKeyConflict", err)
		}
		assertPendingWithoutPayments(t, f, second.ID)
		assertBasketStock(t, f, 4, 9, 2)
	})

	t.Run("failed attempt does not reserve the key", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())

		_, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 300_000)))
		if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
			t.Fatalf("first: err = %v, want ErrPaymentAmountMismatch", err)
		}

		paid, err := f.svc.PayParts(context.Background(), payPartsInput(sale.ID, cashAndCard(500_000, 350_000)))
		if err != nil {
			t.Fatalf("corrected retry with the same key: %v", err)
		}
		if paid.Status != domain.SaleStatusPaid || len(paid.Payments) != 2 {
			t.Fatalf("unexpected sale: %+v", paid)
		}
	})
}

func TestGet_PaymentsField(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	got, err := f.svc.Get(context.Background(), storeChilanzar, sale.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Payments == nil || len(got.Payments) != 0 || got.Payment != nil {
		t.Fatalf("pending sale: payments = %#v, payment = %+v; want empty non-nil slice and nil", got.Payments, got.Payment)
	}

	if _, err := f.svc.Pay(context.Background(), service.PayInput{
		StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000,
	}); err != nil {
		t.Fatalf("pay: %v", err)
	}
	got, err = f.svc.Get(context.Background(), storeChilanzar, sale.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Payments) != 1 || got.Payment == nil || got.Payment.ID != got.Payments[0].ID {
		t.Fatalf("paid via old endpoint: payments = %+v, payment = %+v", got.Payments, got.Payment)
	}
}
