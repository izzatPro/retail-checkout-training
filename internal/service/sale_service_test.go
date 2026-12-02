package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/repository/memory"
	"example.com/retail-checkout-service/internal/service"
)

// Фикстура: два активных магазина, один закрытый, товары для сценария
// «кроссовки + футболка + бейсболка = 850 000 сум».
const (
	storeChilanzar int64 = 1
	storeYunusabad int64 = 2
	storeClosed    int64 = 3

	productSneakers int64 = 1 // 650 000
	productTShirt   int64 = 2 // 115 000
	productCap      int64 = 3 //  85 000
	productArchived int64 = 4 // снят с продажи
)

var fixedNow = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

type fixture struct {
	svc *service.SaleService
	st  *memory.Storage
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	st := memory.NewStorage()
	st.AddStore(domain.Store{ID: storeChilanzar, Code: "TAS-CHL-01", Name: "Чиланзар", City: "Ташкент", IsActive: true})
	st.AddStore(domain.Store{ID: storeYunusabad, Code: "TAS-YUN-01", Name: "Юнусабад", City: "Ташкент", IsActive: true})
	st.AddStore(domain.Store{ID: storeClosed, Code: "TAS-SRG-01", Name: "Сергели", City: "Ташкент", IsActive: false})

	st.AddProduct(domain.Product{ID: productSneakers, SKU: "SNK-RUN-42", Name: "Кроссовки беговые, р. 42", Unit: "pcs", PriceUZS: 650_000, IsActive: true})
	st.AddProduct(domain.Product{ID: productTShirt, SKU: "TSH-BAS-M", Name: "Футболка хлопковая базовая, M", Unit: "pcs", PriceUZS: 115_000, IsActive: true})
	st.AddProduct(domain.Product{ID: productCap, SKU: "CAP-BSB-01", Name: "Бейсболка", Unit: "pcs", PriceUZS: 85_000, IsActive: true})
	st.AddProduct(domain.Product{ID: productArchived, SKU: "BAG-WST-OLD", Name: "Сумка поясная", Unit: "pcs", PriceUZS: 150_000, IsActive: false})

	st.SetStock(storeChilanzar, productSneakers, 5)
	st.SetStock(storeChilanzar, productTShirt, 10)
	st.SetStock(storeChilanzar, productCap, 3)
	st.SetStock(storeChilanzar, productArchived, 2)
	st.SetStock(storeYunusabad, productSneakers, 1)

	svc := service.NewSaleService(service.SaleDeps{
		Tx:          st,
		Stores:      memory.NewStoreRepository(st),
		Products:    memory.NewProductRepository(st),
		Stock:       memory.NewStockRepository(st),
		Sales:       memory.NewSaleRepository(st),
		Payments:    memory.NewPaymentRepository(st),
		Idempotency: memory.NewIdempotencyRepository(st),
		Clock:       func() time.Time { return fixedNow },
	})
	return fixture{svc: svc, st: st}
}

func basketInput() service.CreateSaleInput {
	return service.CreateSaleInput{
		StoreID:   storeChilanzar,
		CashierID: "cashier-07",
		Items: []service.CreateSaleItemInput{
			{ProductID: productSneakers, Quantity: 1},
			{ProductID: productTShirt, Quantity: 1},
			{ProductID: productCap, Quantity: 1},
		},
	}
}

func mustCreate(t *testing.T, f fixture, in service.CreateSaleInput) domain.Sale {
	t.Helper()
	sale, err := f.svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create sale: %v", err)
	}
	return sale
}

func TestCreateSale_CalculatesTotalsAndDoesNotTouchStock(t *testing.T) {
	f := newFixture(t)

	sale := mustCreate(t, f, basketInput())

	if sale.ID == "" {
		t.Fatal("expected sale ID to be assigned")
	}
	if sale.Status != domain.SaleStatusPending {
		t.Errorf("status = %s, want pending", sale.Status)
	}
	if sale.SubtotalUZS != 850_000 || sale.TotalUZS != 850_000 || sale.DiscountUZS != 0 {
		t.Errorf("totals = %d/%d/%d, want 850000/0/850000", sale.SubtotalUZS, sale.DiscountUZS, sale.TotalUZS)
	}
	if sale.VATUZS != 91_071 {
		t.Errorf("vat = %d, want 91071", sale.VATUZS)
	}
	if len(sale.Items) != 3 || sale.Items[0].Name != "Кроссовки беговые, р. 42" || sale.Items[0].UnitPriceUZS != 650_000 {
		t.Errorf("unexpected items snapshot: %+v", sale.Items)
	}
	if !sale.CreatedAt.Equal(fixedNow) {
		t.Errorf("created_at = %v, want %v", sale.CreatedAt, fixedNow)
	}
	if got := f.st.StockOf(storeChilanzar, productSneakers); got != 5 {
		t.Errorf("stock must not change on create, got %d", got)
	}
}

func TestCreateSale_WithDiscount(t *testing.T) {
	f := newFixture(t)
	in := basketInput()
	in.DiscountUZS = 50_000

	sale := mustCreate(t, f, in)

	if sale.TotalUZS != 800_000 || sale.DiscountUZS != 50_000 {
		t.Fatalf("total = %d discount = %d, want 800000/50000", sale.TotalUZS, sale.DiscountUZS)
	}
}

func TestCreateSale_Validation(t *testing.T) {
	tests := []struct {
		name  string
		edit  func(in *service.CreateSaleInput)
		field string
	}{
		{"missing cashier", func(in *service.CreateSaleInput) { in.CashierID = "  " }, "cashier_id"},
		{"no items", func(in *service.CreateSaleInput) { in.Items = nil }, "items"},
		{"zero quantity", func(in *service.CreateSaleInput) { in.Items[0].Quantity = 0 }, "items[0].quantity"},
		{"negative product id", func(in *service.CreateSaleInput) { in.Items[1].ProductID = -1 }, "items[1].product_id"},
		{"duplicate product", func(in *service.CreateSaleInput) { in.Items[2].ProductID = productSneakers }, "items[2].product_id"},
		{"negative discount", func(in *service.CreateSaleInput) { in.DiscountUZS = -100 }, "discount_uzs"},
		{"discount equals subtotal", func(in *service.CreateSaleInput) { in.DiscountUZS = 850_000 }, "discount_uzs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			in := basketInput()
			tt.edit(&in)

			_, err := f.svc.Create(context.Background(), in)

			ve, ok := errors.AsType[*domain.ValidationError](err)
			if !ok {
				t.Fatalf("expected ValidationError, got %v", err)
			}
			if ve.Field != tt.field {
				t.Fatalf("field = %q, want %q", ve.Field, tt.field)
			}
		})
	}
}

func TestCreateSale_BusinessErrors(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(in *service.CreateSaleInput)
		wantErr error
	}{
		{"unknown store", func(in *service.CreateSaleInput) { in.StoreID = 999 }, domain.ErrStoreNotFound},
		{"inactive store", func(in *service.CreateSaleInput) { in.StoreID = storeClosed }, domain.ErrStoreInactive},
		{"unknown product", func(in *service.CreateSaleInput) { in.Items[0].ProductID = 999 }, domain.ErrProductNotFound},
		{"inactive product", func(in *service.CreateSaleInput) { in.Items[0].ProductID = productArchived }, domain.ErrProductInactive},
		{"not enough stock", func(in *service.CreateSaleInput) { in.Items[2].Quantity = 4 }, domain.ErrInsufficientStock},
		{"no stock record in store", func(in *service.CreateSaleInput) { in.StoreID = storeYunusabad }, domain.ErrInsufficientStock},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			in := basketInput()
			tt.edit(&in)

			_, err := f.svc.Create(context.Background(), in)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestPay_FullPaymentCompletesSale(t *testing.T) {
	for _, method := range []domain.PaymentMethod{domain.PaymentMethodCash, domain.PaymentMethodCard} {
		t.Run(string(method), func(t *testing.T) {
			f := newFixture(t)
			sale := mustCreate(t, f, basketInput())

			paid, err := f.svc.Pay(context.Background(), service.PayInput{
				StoreID: storeChilanzar, SaleID: sale.ID, Method: method, AmountUZS: 850_000,
			})
			if err != nil {
				t.Fatalf("pay: %v", err)
			}

			if paid.Status != domain.SaleStatusPaid || paid.PaidAt == nil {
				t.Errorf("sale must be paid, got status=%s paid_at=%v", paid.Status, paid.PaidAt)
			}
			if paid.Payment == nil || paid.Payment.Method != method || paid.Payment.AmountUZS != 850_000 {
				t.Errorf("unexpected payment: %+v", paid.Payment)
			}
			wantStock := map[int64]int{productSneakers: 4, productTShirt: 9, productCap: 2}
			for productID, want := range wantStock {
				if got := f.st.StockOf(storeChilanzar, productID); got != want {
					t.Errorf("stock of product %d = %d, want %d", productID, got, want)
				}
			}
		})
	}
}

func TestPay_SecondPaymentIsRejected(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	in := service.PayInput{StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000}

	if _, err := f.svc.Pay(context.Background(), in); err != nil {
		t.Fatalf("first pay: %v", err)
	}
	_, err := f.svc.Pay(context.Background(), in)

	if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
		t.Fatalf("err = %v, want ErrSaleAlreadyPaid", err)
	}
	if got := f.st.StockOf(storeChilanzar, productSneakers); got != 4 {
		t.Errorf("stock must be decreased only once, got %d", got)
	}
	if n := len(f.st.PaymentsOf(sale.ID)); n != 1 {
		t.Errorf("payments count = %d, want 1", n)
	}
}

func TestPay_AmountMustMatchTotal(t *testing.T) {
	for _, amount := range []int64{500_000, 850_001} {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())

		_, err := f.svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: amount,
		})

		if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
			t.Fatalf("amount %d: err = %v, want ErrPaymentAmountMismatch", amount, err)
		}
		got, _ := f.svc.Get(context.Background(), storeChilanzar, sale.ID)
		if got.Status != domain.SaleStatusPending || got.Payment != nil {
			t.Fatalf("amount %d: sale must stay pending without payment", amount)
		}
	}
}

func TestPay_Validation(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	tests := []struct {
		name  string
		in    service.PayInput
		field string
	}{
		{"unknown method", service.PayInput{StoreID: storeChilanzar, SaleID: sale.ID, Method: "crypto", AmountUZS: 850_000}, "method"},
		{"empty method", service.PayInput{StoreID: storeChilanzar, SaleID: sale.ID, AmountUZS: 850_000}, "method"},
		{"zero amount", service.PayInput{StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash}, "amount_uzs"},
		{"negative amount", service.PayInput{StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: -1}, "amount_uzs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.Pay(context.Background(), tt.in)
			ve, ok := errors.AsType[*domain.ValidationError](err)
			if !ok || ve.Field != tt.field {
				t.Fatalf("err = %v, want ValidationError on %q", err, tt.field)
			}
		})
	}
}

func TestPay_SaleOfAnotherStoreIsNotFound(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())

	_, err := f.svc.Pay(context.Background(), service.PayInput{
		StoreID: storeYunusabad, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000,
	})

	if !errors.Is(err, domain.ErrSaleNotFound) {
		t.Fatalf("err = %v, want ErrSaleNotFound", err)
	}
}

func TestPay_InsufficientStockRollsBackEverything(t *testing.T) {
	f := newFixture(t)
	sale := mustCreate(t, f, basketInput())
	// Пока покупатель стоял в очереди, последнюю бейсболку продали на другой кассе.
	f.st.SetStock(storeChilanzar, productCap, 0)

	_, err := f.svc.Pay(context.Background(), service.PayInput{
		StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000,
	})

	if !errors.Is(err, domain.ErrInsufficientStock) {
		t.Fatalf("err = %v, want ErrInsufficientStock", err)
	}
	// Кроссовки и футболка списываются раньше бейсболки (сортировка по product_id),
	// поэтому проверяем, что их списание откатилось.
	if got := f.st.StockOf(storeChilanzar, productSneakers); got != 5 {
		t.Errorf("sneakers stock = %d, want 5 (rolled back)", got)
	}
	if got := f.st.StockOf(storeChilanzar, productTShirt); got != 10 {
		t.Errorf("t-shirt stock = %d, want 10 (rolled back)", got)
	}
	got, _ := f.svc.Get(context.Background(), storeChilanzar, sale.ID)
	if got.Status != domain.SaleStatusPending || got.Payment != nil {
		t.Errorf("sale must stay pending without payment, got %s / %+v", got.Status, got.Payment)
	}
}

func TestCancel(t *testing.T) {
	t.Run("pending sale is cancelled", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())

		cancelled, err := f.svc.Cancel(context.Background(), storeChilanzar, sale.ID)
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if cancelled.Status != domain.SaleStatusCancelled || cancelled.CancelledAt == nil {
			t.Fatalf("unexpected sale: %+v", cancelled)
		}

		_, err = f.svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCash, AmountUZS: 850_000,
		})
		if !errors.Is(err, domain.ErrSaleCancelled) {
			t.Fatalf("pay cancelled sale: err = %v, want ErrSaleCancelled", err)
		}
	})

	t.Run("paid sale cannot be cancelled", func(t *testing.T) {
		f := newFixture(t)
		sale := mustCreate(t, f, basketInput())
		if _, err := f.svc.Pay(context.Background(), service.PayInput{
			StoreID: storeChilanzar, SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 850_000,
		}); err != nil {
			t.Fatalf("pay: %v", err)
		}

		_, err := f.svc.Cancel(context.Background(), storeChilanzar, sale.ID)

		if !errors.Is(err, domain.ErrSaleAlreadyPaid) {
			t.Fatalf("err = %v, want ErrSaleAlreadyPaid", err)
		}
	})
}
