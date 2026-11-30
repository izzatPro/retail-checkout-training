package domain

import "time"

// PaymentMethod — способ оплаты, принятый кассиром.
type PaymentMethod string

const (
	PaymentMethodCash PaymentMethod = "cash"
	PaymentMethodCard PaymentMethod = "card"
)

// Valid сообщает, поддерживается ли способ оплаты.
func (m PaymentMethod) Valid() bool {
	switch m {
	case PaymentMethodCash, PaymentMethodCard:
		return true
	default:
		return false
	}
}

// Payment — запись о принятой кассиром оплате продажи.
// Сервис не проводит реальных банковских операций: для карты это факт
// успешной оплаты на POS-терминале, зафиксированный кассиром.
//
// Текущее ограничение: одна продажа — одна оплата на полную сумму.
type Payment struct {
	ID        string // UUID
	SaleID    string
	Method    PaymentMethod
	AmountUZS int64
	CreatedAt time.Time
}
