package service

import (
	"context"
	"time"

	"example.com/retail-checkout-service/internal/domain"
)

// Интерфейсы хранилищ объявлены на стороне потребителя (service), а не
// в пакете реализации. Реализации: internal/repository/postgres (prod)
// и internal/repository/memory (unit-тесты).

// Transactor выполняет fn в одной транзакции. Репозитории, вызванные с ctx,
// который получен внутри fn, работают в этой же транзакции.
// Если fn возвращает ошибку, все изменения откатываются.
type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type StoreRepository interface {
	List(ctx context.Context) ([]domain.Store, error)
	// GetByID возвращает domain.ErrStoreNotFound, если магазина нет.
	GetByID(ctx context.Context, id int64) (domain.Store, error)
}

type ProductRepository interface {
	List(ctx context.Context, limit, offset int) ([]domain.Product, error)
	// GetByID возвращает domain.ErrProductNotFound, если товара нет.
	GetByID(ctx context.Context, id int64) (domain.Product, error)
	// GetByIDs возвращает найденные товары; отсутствующие id просто не попадают в map.
	GetByIDs(ctx context.Context, ids []int64) (map[int64]domain.Product, error)
}

type StockRepository interface {
	ListByStore(ctx context.Context, storeID int64) ([]domain.StockItem, error)
	// GetQuantities возвращает текущие остатки; если записи нет, остаток считается 0.
	GetQuantities(ctx context.Context, storeID int64, productIDs []int64) (map[int64]int, error)
	// Decrease атомарно уменьшает остаток. Если остатка не хватает,
	// возвращает *domain.InsufficientStockError и ничего не меняет.
	Decrease(ctx context.Context, storeID, productID int64, quantity int) error
}

type SaleRepository interface {
	// Create сохраняет продажу вместе со строками и заполняет sale.ID и ID строк.
	Create(ctx context.Context, sale *domain.Sale) error
	// GetByID возвращает продажу со строками (без оплаты).
	// Продажа другого магазина считается ненайденной: domain.ErrSaleNotFound.
	GetByID(ctx context.Context, storeID int64, saleID string) (domain.Sale, error)
	// GetForUpdate — то же, что GetByID, но блокирует продажу до конца транзакции.
	// Вызывать только внутри Transactor.WithinTx.
	GetForUpdate(ctx context.Context, storeID int64, saleID string) (domain.Sale, error)
	MarkPaid(ctx context.Context, saleID string, paidAt time.Time) error
	MarkCancelled(ctx context.Context, saleID string, cancelledAt time.Time) error
}

type PaymentRepository interface {
	// Create сохраняет одну часть оплаты и заполняет payment.ID.
	// Если у продажи уже есть часть с тем же payment.PartNo, возвращает
	// domain.ErrSaleAlreadyPaid (ограничение payments_sale_id_part_no_uniq).
	Create(ctx context.Context, payment *domain.Payment) error
	// ListBySaleID возвращает все части оплаты продажи в порядке PartNo.
	// Если оплат нет, возвращает пустой слайс (не nil).
	ListBySaleID(ctx context.Context, saleID string) ([]domain.Payment, error)
}

type IdempotencyRepository interface {
	// Get возвращает запись по ключу или (nil, nil), если ключа нет.
	Get(ctx context.Context, key string) (*domain.IdempotencyRecord, error)
	// Create сохраняет запись. Если ключ уже существует (в том числе
	// вставлен конкурентной транзакцией), возвращает domain.ErrIdempotencyKeyConflict.
	// Вызывать внутри Transactor.WithinTx вместе с оплатой, чтобы ключ
	// сохранялся только для успешных попыток.
	Create(ctx context.Context, rec *domain.IdempotencyRecord) error
}
