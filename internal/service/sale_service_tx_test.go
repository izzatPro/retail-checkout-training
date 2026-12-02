package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/repository/memory"
	"example.com/retail-checkout-service/internal/service"
)

var errReadFailed = errors.New("read failed")

// flakyPayments считает чтения оплат и может падать на них или паниковать на записи.
type flakyPayments struct {
	service.PaymentRepository
	lists        *int
	failList     bool
	panicOnWrite bool
}

func (r flakyPayments) ListBySaleID(ctx context.Context, storeID int64, saleID string) ([]domain.Payment, error) {
	*r.lists++
	if r.failList {
		return nil, errReadFailed
	}
	return r.PaymentRepository.ListBySaleID(ctx, storeID, saleID)
}

func (r flakyPayments) Create(ctx context.Context, p *domain.Payment) error {
	if r.panicOnWrite {
		panic("payment terminal driver crashed")
	}
	return r.PaymentRepository.Create(ctx, p)
}

// flakySales падает на чтении продажи после смены статуса.
type flakySales struct {
	service.SaleRepository
	changed *bool
}

func (r flakySales) MarkCancelled(ctx context.Context, storeID int64, saleID string, at time.Time) error {
	*r.changed = true
	return r.SaleRepository.MarkCancelled(ctx, storeID, saleID, at)
}

func (r flakySales) GetByID(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if *r.changed {
		return domain.Sale{}, errReadFailed
	}
	return r.SaleRepository.GetByID(ctx, storeID, saleID)
}

func serviceWith(f fixture, payments service.PaymentRepository, sales service.SaleRepository) *service.SaleService {
	return service.NewSaleService(service.SaleDeps{
		Tx:          f.st,
		Stores:      memory.NewStoreRepository(f.st),
		Products:    memory.NewProductRepository(f.st),
		Stock:       memory.NewStockRepository(f.st),
		Sales:       sales,
		Payments:    payments,
		Idempotency: memory.NewIdempotencyRepository(f.st),
		Clock:       func() time.Time { return fixedNow },
	})
}

// Ответ на оплату собирается внутри транзакции: если итоговое состояние
// прочитать не удалось, оплата откатывается, и клиент, получивший ошибку,
// может безопасно повторить запрос. Раньше оплата успевала закоммититься,
// а клиент получал 500 и на повтор — sale_already_paid.
func TestPaymentResponseIsReadInsideTransaction(t *testing.T) {
	tests := []struct {
		name string
		call func(svc *service.SaleService, saleID string) error
	}{
		{"pay", func(svc *service.SaleService, saleID string) error {
			_, err := svc.Pay(context.Background(), service.PayInput{
				StoreID: storeChilanzar, SaleID: saleID, Method: domain.PaymentMethodCard, AmountUZS: 850_000})
			return err
		}},
		{"pay parts", func(svc *service.SaleService, saleID string) error {
			_, err := svc.PayParts(context.Background(), payPartsInput(saleID, cashAndCard(500_000, 350_000)))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			sale := mustCreate(t, f, basketInput())
			lists := 0
			svc := serviceWith(f,
				flakyPayments{PaymentRepository: memory.NewPaymentRepository(f.st), lists: &lists, failList: true},
				memory.NewSaleRepository(f.st))

			if err := tt.call(svc, sale.ID); !errors.Is(err, errReadFailed) {
				t.Fatalf("err = %v, want %v", err, errReadFailed)
			}
			assertPendingWithoutPayments(t, f, sale.ID)
			assertBasketStock(t, f, 5, 10, 3)
			if f.st.HasIdempotencyKey(testKey) {
				t.Error("idempotency key must be rolled back together with the payment")
			}

			// Повтор того же запроса после сбоя проходит как новый.
			retry := serviceWith(f, memory.NewPaymentRepository(f.st), memory.NewSaleRepository(f.st))
			if err := tt.call(retry, sale.ID); err != nil {
				t.Fatalf("retry after failure: %v", err)
			}
		})
	}
}

func TestCancelResponseIsReadInsideTransaction(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	changed := false
	svc := serviceWith(f, memory.NewPaymentRepository(f.st),
		flakySales{SaleRepository: memory.NewSaleRepository(f.st), changed: &changed})

	if _, err := svc.Cancel(context.Background(), storeChilanzar, sale.ID); !errors.Is(err, errReadFailed) {
		t.Fatalf("err = %v, want %v", err, errReadFailed)
	}
	got, err := f.svc.Get(context.Background(), storeChilanzar, sale.ID)
	if err != nil || got.Status != domain.SaleStatusPending {
		t.Fatalf("sale must stay pending after failed cancel, got %v, err %v", got.Status, err)
	}
}

// Паника внутри транзакции откатывает всё, что успело измениться (остатки),
// и пробрасывается дальше — до recoverPanic в HTTP-слое.
func TestPay_PanicInsideTransactionRollsBack(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	lists := 0
	svc := serviceWith(f,
		flakyPayments{PaymentRepository: memory.NewPaymentRepository(f.st), lists: &lists, panicOnWrite: true},
		memory.NewSaleRepository(f.st))

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic must be propagated")
			}
		}()
		_, _ = svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000})
	}()

	assertPendingWithoutPayments(t, f, sale.ID)
	assertBasketStock(t, f, 5, 10, 3)
}

// Оплаты читаются только для оплаченной продажи: у pending/cancelled их нет
// по инварианту, а лишнее чтение могло бы вернуть «pending с оплатами»,
// если оплата закоммитилась между двумя запросами.
func TestGet_ReadsPaymentsOnlyForPaidSale(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	lists := 0
	svc := serviceWith(f,
		flakyPayments{PaymentRepository: memory.NewPaymentRepository(f.st), lists: &lists},
		memory.NewSaleRepository(f.st))

	pending, err := svc.Get(context.Background(), storeChilanzar, sale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if lists != 0 || pending.Payments == nil || len(pending.Payments) != 0 || pending.Payment != nil {
		t.Fatalf("pending sale: %d payment reads, payments %#v; want 0 reads and empty non-nil slice", lists, pending.Payments)
	}

	paid, err := svc.Pay(context.Background(), service.PayInput{
		StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000})
	if err != nil {
		t.Fatal(err)
	}
	if lists != 1 || len(paid.Payments) != 1 || paid.Payment == nil {
		t.Fatalf("paid sale: %d payment reads, payments %#v; want 1 read and one payment", lists, paid.Payments)
	}
}

// Длина cashier_id считается в символах, а не в байтах: кириллический
// идентификатор из 64 букв (128 байт в UTF-8) допустим.
func TestCreateSale_CashierIDLengthInCharacters(t *testing.T) {
	tests := []struct {
		name    string
		cashier string
		wantErr bool
	}{
		{"64 cyrillic letters", strings.Repeat("ж", 64), false},
		{"65 cyrillic letters", strings.Repeat("ж", 65), true},
		{"64 latin letters", strings.Repeat("a", 64), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			in := basketInput()
			in.CashierID = tt.cashier
			_, err := f.svc.Create(context.Background(), in)
			ve, isValidation := errors.AsType[*domain.ValidationError](err)
			if tt.wantErr != (err != nil) || (tt.wantErr && (!isValidation || ve.Field != "cashier_id")) {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
