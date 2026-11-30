package domain

import "time"

// SaleStatus — состояние продажи.
//
//	pending ──pay──▶ paid
//	   │
//	   └──cancel──▶ cancelled
//
// paid и cancelled — терминальные состояния.
type SaleStatus string

const (
	SaleStatusPending   SaleStatus = "pending"
	SaleStatusPaid      SaleStatus = "paid"
	SaleStatusCancelled SaleStatus = "cancelled"
)

// Sale — чек (продажа) в магазине. Суммы хранятся в целых сумах.
type Sale struct {
	ID          string // UUID, генерируется хранилищем
	StoreID     int64
	CashierID   string
	Status      SaleStatus
	Items       []SaleItem
	SubtotalUZS int64 // сумма строк без скидки
	DiscountUZS int64 // скидка на чек
	TotalUZS    int64 // к оплате: SubtotalUZS - DiscountUZS
	VATUZS      int64 // НДС, включённый в TotalUZS (справочно, для чека)
	// Payments — все части оплаты в порядке PartNo; пусто, пока продажа не оплачена.
	Payments []Payment
	// Payment — Deprecated: оставлено для обратной совместимости API.
	// Заполнено, только если продажа оплачена ровно одной частью; иначе nil.
	Payment     *Payment
	CreatedAt   time.Time
	PaidAt      *time.Time
	CancelledAt *time.Time
}

// SaleItem — строка чека. Название, SKU и цена фиксируются на момент
// создания продажи, чтобы последующие изменения каталога не меняли чек.
type SaleItem struct {
	ID           int64
	ProductID    int64
	SKU          string
	Name         string
	UnitPriceUZS int64
	Quantity     int
	LineTotalUZS int64
}

// CanBePaid проверяет, можно ли зарегистрировать оплату продажи.
func (s Sale) CanBePaid() error {
	switch s.Status {
	case SaleStatusPending:
		return nil
	case SaleStatusPaid:
		return ErrSaleAlreadyPaid
	case SaleStatusCancelled:
		return ErrSaleCancelled
	default:
		return NewValidationError("status", "unknown sale status "+string(s.Status))
	}
}

// CanBeCancelled проверяет, можно ли отменить продажу.
// Отменить можно только неоплаченную продажу; возвраты — отдельный процесс (не реализован).
func (s Sale) CanBeCancelled() error {
	switch s.Status {
	case SaleStatusPending:
		return nil
	case SaleStatusPaid:
		return ErrSaleAlreadyPaid
	case SaleStatusCancelled:
		return ErrSaleCancelled
	default:
		return NewValidationError("status", "unknown sale status "+string(s.Status))
	}
}
