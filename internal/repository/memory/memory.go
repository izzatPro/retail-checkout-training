// Package memory — in-memory реализация репозиториев для unit-тестов
// сервисного и HTTP-слоя.
//
// Ограничения:
//   - WithinTx реализует откат через снимок состояния, но НЕ изоляцию:
//     для тестов конкурентного доступа используйте интеграционные тесты
//     с PostgreSQL (internal/repository/postgres, build tag integration);
//   - поведение должно повторять контракт интерфейсов из internal/service/ports.go
//     и ограничения схемы БД (уникальность, проверки остатков).
package memory

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"example.com/retail-checkout-service/internal/domain"
)

type stockKey struct {
	storeID   int64
	productID int64
}

// stockRow повторяет строку таблицы stock.
type stockRow struct {
	quantity  int
	updatedAt time.Time
}

// Storage — общее in-memory хранилище для всех репозиториев.
type Storage struct {
	mu       sync.Mutex
	stores   map[int64]domain.Store
	products map[int64]domain.Product
	stock    map[stockKey]stockRow
	sales    map[string]domain.Sale
	payments map[string]domain.Payment
	// idempotency — ключи идемпотентности оплат (payment_idempotency_keys).
	idempotency map[string]domain.IdempotencyRecord
	itemSeq     int64
}

func NewStorage() *Storage {
	return &Storage{
		stores:      make(map[int64]domain.Store),
		products:    make(map[int64]domain.Product),
		stock:       make(map[stockKey]stockRow),
		sales:       make(map[string]domain.Sale),
		payments:    make(map[string]domain.Payment),
		idempotency: make(map[string]domain.IdempotencyRecord),
	}
}

// --- тестовые хелперы ---

func (s *Storage) AddStore(st domain.Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stores[st.ID] = st
}

func (s *Storage) AddProduct(p domain.Product) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.products[p.ID] = p
}

func (s *Storage) SetStock(storeID, productID int64, qty int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stock[stockKey{storeID, productID}] = stockRow{quantity: qty, updatedAt: time.Now().UTC()}
}

func (s *Storage) StockOf(storeID, productID int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stock[stockKey{storeID, productID}].quantity
}

// PaymentsOf возвращает все оплаты продажи (для проверок в тестах).
func (s *Storage) PaymentsOf(saleID string) []domain.Payment {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Payment
	for _, p := range s.payments {
		if p.SaleID == saleID {
			out = append(out, p)
		}
	}
	return out
}

// HasIdempotencyKey сообщает, сохранён ли ключ идемпотентности (для проверок в тестах).
func (s *Storage) HasIdempotencyKey(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.idempotency[key]
	return ok
}

// --- транзакции ---

type snapshot struct {
	stores      map[int64]domain.Store
	products    map[int64]domain.Product
	stock       map[stockKey]stockRow
	sales       map[string]domain.Sale
	payments    map[string]domain.Payment
	idempotency map[string]domain.IdempotencyRecord
	itemSeq     int64
}

type txKey struct{}

func inTx(ctx context.Context) bool {
	_, ok := ctx.Value(txKey{}).(bool)
	return ok
}

// WithinTx выполняет fn и, если fn вернула ошибку или запаниковала,
// восстанавливает состояние хранилища (паника пробрасывается дальше).
// Как и в PostgreSQL, вложенный вызов переиспользует внешнюю «транзакцию»:
// откат внешней отменяет и изменения вложенной.
func (s *Storage) WithinTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if inTx(ctx) {
		return fn(ctx)
	}

	s.mu.Lock()
	snap := snapshot{
		stores:      maps.Clone(s.stores),
		products:    maps.Clone(s.products),
		stock:       maps.Clone(s.stock),
		sales:       maps.Clone(s.sales),
		payments:    maps.Clone(s.payments),
		idempotency: maps.Clone(s.idempotency),
		itemSeq:     s.itemSeq,
	}
	s.mu.Unlock()

	committed := false
	defer func() {
		if !committed {
			s.restore(snap)
		}
	}()

	if err := fn(context.WithValue(ctx, txKey{}, true)); err != nil {
		return err
	}
	committed = true
	return nil
}

func (s *Storage) restore(snap snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stores, s.products, s.stock = snap.stores, snap.products, snap.stock
	s.sales, s.payments, s.itemSeq = snap.sales, snap.payments, snap.itemSeq
	s.idempotency = snap.idempotency
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func cloneSale(s domain.Sale) domain.Sale {
	s.Items = slices.Clone(s.Items)
	return s
}
