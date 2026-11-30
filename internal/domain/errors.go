package domain

import (
	"errors"
	"fmt"
)

// Sentinel-ошибки бизнес-уровня. HTTP-слой маппит их в коды ответа
// (см. internal/httpapi/errors.go). Репозитории обязаны возвращать именно их,
// а не ошибки драйвера, когда речь идёт о бизнес-ситуации (не найдено, конфликт).
var (
	ErrStoreNotFound         = errors.New("store not found")
	ErrStoreInactive         = errors.New("store is inactive")
	ErrProductNotFound       = errors.New("product not found")
	ErrProductInactive       = errors.New("product is inactive")
	ErrSaleNotFound          = errors.New("sale not found")
	ErrSaleAlreadyPaid       = errors.New("sale is already paid")
	ErrSaleCancelled         = errors.New("sale is cancelled")
	ErrPaymentAmountMismatch = errors.New("payment amount does not match sale total")
	ErrInsufficientStock     = errors.New("insufficient stock")
	// ErrIdempotencyKeyConflict — ключ идемпотентности уже использован
	// для другой продажи или с другим телом запроса.
	ErrIdempotencyKeyConflict = errors.New("idempotency key conflict")
)

// ValidationError описывает некорректные входные данные.
// Field — имя поля в терминах публичного API (snake_case), например "items[0].quantity".
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return "validation failed: " + e.Message
	}
	return fmt.Sprintf("validation failed: %s: %s", e.Field, e.Message)
}

// NewValidationError создаёт ошибку валидации конкретного поля.
func NewValidationError(field, message string) error {
	return &ValidationError{Field: field, Message: message}
}

// InsufficientStockError — детализированная ошибка нехватки остатка.
// errors.Is(err, ErrInsufficientStock) возвращает true.
type InsufficientStockError struct {
	ProductID int64
	Requested int
	Available int
}

func (e *InsufficientStockError) Error() string {
	return fmt.Sprintf("insufficient stock for product %d: requested %d, available %d",
		e.ProductID, e.Requested, e.Available)
}

// Is позволяет сравнивать ошибку с ErrInsufficientStock через errors.Is.
func (e *InsufficientStockError) Is(target error) bool {
	return target == ErrInsufficientStock
}
