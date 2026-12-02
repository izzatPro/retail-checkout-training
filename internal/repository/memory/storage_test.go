package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/repository/memory"
)

var now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func newStorageWithSale(t *testing.T) (*memory.Storage, domain.Sale) {
	t.Helper()
	st := memory.NewStorage()
	st.AddStore(domain.Store{ID: 1, IsActive: true})
	st.AddProduct(domain.Product{ID: 1, Name: "Кроссовки", PriceUZS: 650_000, IsActive: true})
	st.SetStock(1, 1, 5)

	sale := domain.Sale{StoreID: 1, CashierID: "c1", Status: domain.SaleStatusPending, TotalUZS: 650_000,
		Items: []domain.SaleItem{{ProductID: 1, Quantity: 1, UnitPriceUZS: 650_000, LineTotalUZS: 650_000}}}
	if err := memory.NewSaleRepository(st).Create(context.Background(), &sale); err != nil {
		t.Fatal(err)
	}
	return st, sale
}

func TestWithinTx_PanicRestoresStateAndRepanics(t *testing.T) {
	st, _ := newStorageWithSale(t)
	stock := memory.NewStockRepository(st)

	func() {
		defer func() {
			if v := recover(); v != "boom" {
				t.Fatalf("panic must be propagated, got %v", v)
			}
		}()
		_ = st.WithinTx(context.Background(), func(ctx context.Context) error {
			if err := stock.Decrease(ctx, 1, 1, 2); err != nil {
				t.Fatal(err)
			}
			panic("boom")
		})
	}()

	if got := st.StockOf(1, 1); got != 5 {
		t.Fatalf("stock after panic = %d, want 5 (rolled back)", got)
	}
}

func TestWithinTx_NestedCallSharesOuterTransaction(t *testing.T) {
	st, _ := newStorageWithSale(t)
	stock := memory.NewStockRepository(st)
	errOuter := errors.New("outer failed")

	err := st.WithinTx(context.Background(), func(ctx context.Context) error {
		if err := st.WithinTx(ctx, func(ctx context.Context) error {
			return stock.Decrease(ctx, 1, 1, 1)
		}); err != nil {
			return err
		}
		return errOuter
	})
	if !errors.Is(err, errOuter) {
		t.Fatalf("err = %v, want %v", err, errOuter)
	}
	if got := st.StockOf(1, 1); got != 5 {
		t.Fatalf("outer rollback must undo nested changes: stock = %d, want 5", got)
	}
}

func TestGetForUpdate_RequiresTransaction(t *testing.T) {
	st, sale := newStorageWithSale(t)
	sales := memory.NewSaleRepository(st)

	if _, err := sales.GetForUpdate(context.Background(), 1, sale.ID); err == nil {
		t.Fatal("GetForUpdate outside of WithinTx must fail, like the PostgreSQL implementation")
	}
	err := st.WithinTx(context.Background(), func(ctx context.Context) error {
		_, err := sales.GetForUpdate(ctx, 1, sale.ID)
		return err
	})
	if err != nil {
		t.Fatalf("GetForUpdate inside WithinTx: %v", err)
	}
}

func TestMarkStatus_DomainErrors(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*memory.SaleRepository, string)
		storeID int64
		mark    func(r *memory.SaleRepository, storeID int64, saleID string) error
		want    error
	}{
		{"pay pending", nil, 1, markPaid, nil},
		{"cancel pending", nil, 1, markCancelled, nil},
		{"sale of another store", nil, 2, markPaid, domain.ErrSaleNotFound},
		{"pay paid sale", func(r *memory.SaleRepository, id string) { _ = markPaid(r, 1, id) }, 1, markPaid, domain.ErrSaleAlreadyPaid},
		{"cancel cancelled sale", func(r *memory.SaleRepository, id string) { _ = markCancelled(r, 1, id) }, 1, markCancelled, domain.ErrSaleCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, sale := newStorageWithSale(t)
			sales := memory.NewSaleRepository(st)
			if tt.prepare != nil {
				tt.prepare(sales, sale.ID)
			}
			err := tt.mark(sales, tt.storeID, sale.ID)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func markPaid(r *memory.SaleRepository, storeID int64, saleID string) error {
	return r.MarkPaid(context.Background(), storeID, saleID, now)
}

func markCancelled(r *memory.SaleRepository, storeID int64, saleID string) error {
	return r.MarkCancelled(context.Background(), storeID, saleID, now)
}

func TestPaymentsListBySaleID_FiltersByStore(t *testing.T) {
	st, sale := newStorageWithSale(t)
	payments := memory.NewPaymentRepository(st)
	if err := payments.Create(context.Background(), &domain.Payment{SaleID: sale.ID, Method: domain.PaymentMethodCard, AmountUZS: 650_000}); err != nil {
		t.Fatal(err)
	}

	own, err := payments.ListBySaleID(context.Background(), 1, sale.ID)
	if err != nil || len(own) != 1 {
		t.Fatalf("own store: %d payments, err %v; want 1", len(own), err)
	}
	foreign, err := payments.ListBySaleID(context.Background(), 2, sale.ID)
	if err != nil || foreign == nil || len(foreign) != 0 {
		t.Fatalf("another store must get an empty non-nil slice, got %#v, err %v", foreign, err)
	}
}

func TestStockListByStore_MatchesSQL(t *testing.T) {
	st := memory.NewStorage()
	st.AddProduct(domain.Product{ID: 1, Name: "Бейсболка"})
	st.SetStock(1, 1, 3)
	st.SetStock(1, 99, 7) // товара 99 нет в каталоге: JOIN products его не вернёт
	stock := memory.NewStockRepository(st)

	items, err := stock.ListByStore(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Product.ID != 1 || items[0].Quantity != 3 {
		t.Fatalf("got %+v, want only product 1 with quantity 3", items)
	}
	if items[0].UpdatedAt.IsZero() {
		t.Error("UpdatedAt must be filled, like stock.updated_at")
	}

	empty, err := stock.ListByStore(context.Background(), 42)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("store without stock must get an empty non-nil slice, got %#v, err %v", empty, err)
	}
}
