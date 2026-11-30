package domain_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
)

func parts(amounts ...int64) []domain.Payment {
	out := make([]domain.Payment, 0, len(amounts))
	for _, a := range amounts {
		out = append(out, domain.Payment{Method: domain.PaymentMethodCash, AmountUZS: a})
	}
	return out
}

func TestCheckPaidAmount(t *testing.T) {
	tests := []struct {
		name     string
		total    int64
		parts    []domain.Payment
		wantErr  bool
		wantText string // фрагмент сообщения: ожидаемая и полученная сумма
	}{
		{name: "single part equals total", total: 850_000, parts: parts(850_000)},
		{name: "cash and card equal total", total: 850_000, parts: parts(500_000, 350_000)},
		{name: "sum is less than total", total: 850_000, parts: parts(500_000, 300_000),
			wantErr: true, wantText: "expected 850000 UZS, got 800000 UZS"},
		{name: "sum is greater than total", total: 850_000, parts: parts(500_000, 400_000),
			wantErr: true, wantText: "expected 850000 UZS, got 900000 UZS"},
		{name: "sum overflows int64", total: 850_000, parts: parts(math.MaxInt64, math.MaxInt64),
			wantErr: true, wantText: "expected 850000 UZS, got 18446744073709551614 UZS"},
		{name: "single max int64 part", total: 850_000, parts: parts(math.MaxInt64),
			wantErr: true, wantText: "got 9223372036854775807 UZS"},
		{name: "no parts", total: 850_000, parts: nil,
			wantErr: true, wantText: "got 0 UZS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := domain.CheckPaidAmount(tt.total, tt.parts)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
				t.Fatalf("err = %v, want ErrPaymentAmountMismatch", err)
			}
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Fatalf("message %q does not contain %q", err.Error(), tt.wantText)
			}
		})
	}
}

func TestCheckPaidAmount_ManyPartsDoNotOverflow(t *testing.T) {
	// Сумма трёх MaxInt64 не помещается даже в uint64 — функция не должна паниковать
	// или «заворачиваться» в маленькое число, которое случайно совпадёт с итогом.
	err := domain.CheckPaidAmount(math.MaxInt64, parts(math.MaxInt64, math.MaxInt64, math.MaxInt64))
	if !errors.Is(err, domain.ErrPaymentAmountMismatch) {
		t.Fatalf("err = %v, want ErrPaymentAmountMismatch", err)
	}
}
