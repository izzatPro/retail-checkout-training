package domain_test

import (
	"bytes"
	"errors"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
)

func TestSale_EnsurePending(t *testing.T) {
	tests := []struct {
		status domain.SaleStatus
		want   error
	}{
		{domain.SaleStatusPending, nil},
		{domain.SaleStatusPaid, domain.ErrSaleAlreadyPaid},
		{domain.SaleStatusCancelled, domain.ErrSaleCancelled},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			sale := domain.Sale{Status: tt.status}
			for name, check := range map[string]func() error{
				"EnsurePending":  sale.EnsurePending,
				"CanBePaid":      sale.CanBePaid,
				"CanBeCancelled": sale.CanBeCancelled,
			} {
				if err := check(); !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
					t.Errorf("%s() = %v, want %v", name, err, tt.want)
				}
			}
		})
	}
}

// Неизвестный статус — нарушение инварианта, а не ошибка клиента:
// это не ValidationError (не 400) и не бизнес-ошибка из errorMapping.
func TestSale_UnknownStatusIsInternalError(t *testing.T) {
	err := domain.Sale{ID: "s-1", Status: "refunded"}.EnsurePending()
	if err == nil {
		t.Fatal("unknown status must be an error")
	}
	if _, ok := errors.AsType[*domain.ValidationError](err); ok {
		t.Errorf("unknown status must not be a validation error: %v", err)
	}
	for _, sentinel := range []error{domain.ErrSaleAlreadyPaid, domain.ErrSaleCancelled} {
		if errors.Is(err, sentinel) {
			t.Errorf("unknown status must not match %v", sentinel)
		}
	}
}

func TestValidateSaleRef(t *testing.T) {
	tests := []struct {
		name      string
		storeID   int64
		saleID    string
		wantField string
	}{
		{"valid", 1, "6f1c", ""},
		{"zero store", 0, "6f1c", "store_id"},
		{"negative store", -1, "6f1c", "store_id"},
		{"empty sale", 1, "", "sale_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := domain.ValidateSaleRef(tt.storeID, tt.saleID)
			if tt.wantField == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			ve, ok := errors.AsType[*domain.ValidationError](err)
			if !ok || ve.Field != tt.wantField {
				t.Fatalf("err = %v, want validation error on %q", err, tt.wantField)
			}
		})
	}
}

func TestPaymentRequestHash(t *testing.T) {
	cashCard := []domain.Payment{{Method: domain.PaymentMethodCash, AmountUZS: 500_000}, {Method: domain.PaymentMethodCard, AmountUZS: 350_000}}
	sameAgain := []domain.Payment{{Method: domain.PaymentMethodCash, AmountUZS: 500_000}, {Method: domain.PaymentMethodCard, AmountUZS: 350_000}}
	cardCash := []domain.Payment{{Method: domain.PaymentMethodCard, AmountUZS: 350_000}, {Method: domain.PaymentMethodCash, AmountUZS: 500_000}}
	otherSum := []domain.Payment{{Method: domain.PaymentMethodCash, AmountUZS: 500_001}, {Method: domain.PaymentMethodCard, AmountUZS: 349_999}}

	h := domain.PaymentRequestHash(cashCard)
	if len(h) != 32 {
		t.Fatalf("want sha256 (32 bytes), got %d", len(h))
	}
	if !bytes.Equal(h, domain.PaymentRequestHash(sameAgain)) {
		t.Error("same parts must give the same hash")
	}
	if bytes.Equal(h, domain.PaymentRequestHash(cardCash)) {
		t.Error("order of parts must change the hash")
	}
	if bytes.Equal(h, domain.PaymentRequestHash(otherSum)) {
		t.Error("amounts must change the hash")
	}
}
