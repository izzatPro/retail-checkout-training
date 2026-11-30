package domain

import "time"

// Границы длины ключа идемпотентности (заголовок Idempotency-Key), в символах.
const (
	MinIdempotencyKeyLength = 8
	MaxIdempotencyKeyLength = 64
)

// IdempotencyRecord — сохранённый факт успешной оплаты по ключу идемпотентности.
//
// Запись создаётся в той же транзакции, что и оплата, поэтому существует
// только для успешных попыток. По ней повтор запроса распознаётся как
// тот же самый (тот же магазин, продажа и тело) или как конфликт.
type IdempotencyRecord struct {
	Key         string
	StoreID     int64
	SaleID      string
	RequestHash []byte // sha256 канонического представления частей оплаты
	CreatedAt   time.Time
}

// Matches сообщает, относится ли запись к тому же самому запросу.
func (r IdempotencyRecord) Matches(storeID int64, saleID string, requestHash []byte) bool {
	return r.StoreID == storeID && r.SaleID == saleID && string(r.RequestHash) == string(requestHash)
}
