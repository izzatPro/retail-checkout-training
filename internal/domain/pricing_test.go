package domain_test

import (
	"errors"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
)

func TestLineTotal(t *testing.T) {
	tests := []struct {
		name    string
		price   int64
		qty     int
		want    int64
		wantErr bool
	}{
		{name: "single item", price: 650_000, qty: 1, want: 650_000},
		{name: "several items", price: 45_000, qty: 3, want: 135_000},
		{name: "zero quantity", price: 45_000, qty: 0, wantErr: true},
		{name: "negative price", price: -1, qty: 1, wantErr: true},
		{name: "exceeds sale limit", price: domain.MaxSaleTotalUZS, qty: 2, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := domain.LineTotal(tt.price, tt.qty)
			if tt.wantErr {
				if _, ok := errors.AsType[*domain.ValidationError](err); !ok {
					t.Fatalf("expected ValidationError, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCalculateTotals(t *testing.T) {
	items := []domain.SaleItem{
		{ProductID: 1, UnitPriceUZS: 650_000, Quantity: 1, LineTotalUZS: 650_000},
		{ProductID: 2, UnitPriceUZS: 115_000, Quantity: 1, LineTotalUZS: 115_000},
		{ProductID: 3, UnitPriceUZS: 85_000, Quantity: 1, LineTotalUZS: 85_000},
	}

	t.Run("without discount", func(t *testing.T) {
		got, err := domain.CalculateTotals(items, 0)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := domain.Totals{SubtotalUZS: 850_000, DiscountUZS: 0, TotalUZS: 850_000, VATUZS: 91_071}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("with discount", func(t *testing.T) {
		got, err := domain.CalculateTotals(items, 50_000)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := domain.Totals{SubtotalUZS: 850_000, DiscountUZS: 50_000, TotalUZS: 800_000, VATUZS: 85_714}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	errCases := []struct {
		name     string
		items    []domain.SaleItem
		discount int64
		field    string
	}{
		{name: "empty items", items: nil, discount: 0, field: "items"},
		{name: "negative discount", items: items, discount: -1, field: "discount_uzs"},
		{name: "discount equals subtotal", items: items, discount: 850_000, field: "discount_uzs"},
		{name: "discount above subtotal", items: items, discount: 900_000, field: "discount_uzs"},
		{
			name: "sale total above limit",
			items: []domain.SaleItem{
				{LineTotalUZS: domain.MaxSaleTotalUZS},
				{LineTotalUZS: 1},
			},
			field: "items",
		},
	}
	for _, tt := range errCases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := domain.CalculateTotals(tt.items, tt.discount)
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

func TestIncludedVAT(t *testing.T) {
	tests := []struct {
		total int64
		want  int64
	}{
		{total: 112_000, want: 12_000},
		{total: 850_000, want: 91_071}, // 91 071.43 -> 91 071
		{total: 5, want: 1},            // 0.536 -> 1 (half-up)
		{total: 4, want: 0},            // 0.43 -> 0
		{total: 0, want: 0},
	}
	for _, tt := range tests {
		if got := domain.IncludedVAT(tt.total); got != tt.want {
			t.Errorf("IncludedVAT(%d) = %d, want %d", tt.total, got, tt.want)
		}
	}
}

func TestSaleStatusTransitions(t *testing.T) {
	tests := []struct {
		status       domain.SaleStatus
		payErr       error
		cancelErr    error
		wantPayOK    bool
		wantCancelOK bool
	}{
		{status: domain.SaleStatusPending, wantPayOK: true, wantCancelOK: true},
		{status: domain.SaleStatusPaid, payErr: domain.ErrSaleAlreadyPaid, cancelErr: domain.ErrSaleAlreadyPaid},
		{status: domain.SaleStatusCancelled, payErr: domain.ErrSaleCancelled, cancelErr: domain.ErrSaleCancelled},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			s := domain.Sale{Status: tt.status}
			if err := s.CanBePaid(); tt.wantPayOK != (err == nil) || (tt.payErr != nil && !errors.Is(err, tt.payErr)) {
				t.Errorf("CanBePaid() = %v, want %v", err, tt.payErr)
			}
			if err := s.CanBeCancelled(); tt.wantCancelOK != (err == nil) || (tt.cancelErr != nil && !errors.Is(err, tt.cancelErr)) {
				t.Errorf("CanBeCancelled() = %v, want %v", err, tt.cancelErr)
			}
		})
	}
}

func TestInsufficientStockErrorIs(t *testing.T) {
	err := error(&domain.InsufficientStockError{ProductID: 7, Requested: 3, Available: 1})
	if !errors.Is(err, domain.ErrInsufficientStock) {
		t.Fatal("expected errors.Is(err, ErrInsufficientStock) to be true")
	}
}
