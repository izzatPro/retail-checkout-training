package domain

import (
	"fmt"
	"math"
	"math/bits"
	"time"
)

// PaymentMethod — способ оплаты, принятый кассиром.
type PaymentMethod string

const (
	PaymentMethodCash PaymentMethod = "cash"
	PaymentMethodCard PaymentMethod = "card"
)

// MaxPaymentParts — максимальное число частей в одной оплате продажи
// (например, наличные + карта).
const MaxPaymentParts = 2

// Valid сообщает, поддерживается ли способ оплаты.
func (m PaymentMethod) Valid() bool {
	switch m {
	case PaymentMethodCash, PaymentMethodCard:
		return true
	default:
		return false
	}
}

// Payment — запись о принятой кассиром части оплаты продажи.
// Сервис не проводит реальных банковских операций: для карты это факт
// успешной оплаты на POS-терминале, зафиксированный кассиром.
//
// Продажа оплачивается целиком одной операцией, состоящей из одной или
// нескольких частей (не более MaxPaymentParts). Сумма частей равна итогу продажи.
type Payment struct {
	ID        string // UUID
	SaleID    string
	PartNo    int // порядковый номер части в запросе оплаты, начиная с 0
	Method    PaymentMethod
	AmountUZS int64
	CreatedAt time.Time
}

// CheckPaidAmount проверяет, что сумма частей оплаты точно равна итогу продажи.
//
// Сумма считается в uint64 с контролем переноса: две положительные int64
// всегда помещаются в uint64, поэтому переполнения нет при любых входных
// значениях. Части с неположительной суммой должны быть отклонены раньше
// (валидацией входа); здесь они считаются ошибкой валидации.
func CheckPaidAmount(totalUZS int64, parts []Payment) error {
	var (
		sum      uint64
		overflow bool
	)
	for _, p := range parts {
		if p.AmountUZS <= 0 {
			return NewValidationError("amount_uzs", "must be positive")
		}
		var carry uint64
		sum, carry = bits.Add64(sum, uint64(p.AmountUZS), 0)
		if carry != 0 {
			overflow = true
			break
		}
	}

	if overflow {
		return fmt.Errorf("%w: expected %d UZS, got more than %d UZS",
			ErrPaymentAmountMismatch, totalUZS, uint64(math.MaxUint64))
	}
	if totalUZS < 0 || sum != uint64(totalUZS) {
		return fmt.Errorf("%w: expected %d UZS, got %d UZS", ErrPaymentAmountMismatch, totalUZS, sum)
	}
	return nil
}
