package memory

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"example.com/retail-checkout-service/internal/domain"
)

// --- stores ---

type StoreRepository struct{ s *Storage }

func NewStoreRepository(s *Storage) *StoreRepository { return &StoreRepository{s: s} }

func (r *StoreRepository) List(_ context.Context) ([]domain.Store, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := make([]domain.Store, 0, len(r.s.stores))
	for _, st := range r.s.stores {
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b domain.Store) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (r *StoreRepository) GetByID(_ context.Context, id int64) (domain.Store, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	st, ok := r.s.stores[id]
	if !ok {
		return domain.Store{}, domain.ErrStoreNotFound
	}
	return st, nil
}

// --- products ---

type ProductRepository struct{ s *Storage }

func NewProductRepository(s *Storage) *ProductRepository { return &ProductRepository{s: s} }

func (r *ProductRepository) List(_ context.Context, limit, offset int) ([]domain.Product, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	all := make([]domain.Product, 0, len(r.s.products))
	for _, p := range r.s.products {
		all = append(all, p)
	}
	slices.SortFunc(all, func(a, b domain.Product) int { return cmp.Compare(a.ID, b.ID) })
	if offset >= len(all) {
		return []domain.Product{}, nil
	}
	end := min(offset+limit, len(all))
	return all[offset:end], nil
}

func (r *ProductRepository) GetByID(_ context.Context, id int64) (domain.Product, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	p, ok := r.s.products[id]
	if !ok {
		return domain.Product{}, domain.ErrProductNotFound
	}
	return p, nil
}

func (r *ProductRepository) GetByIDs(_ context.Context, ids []int64) (map[int64]domain.Product, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := make(map[int64]domain.Product, len(ids))
	for _, id := range ids {
		if p, ok := r.s.products[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

// --- stock ---

type StockRepository struct{ s *Storage }

func NewStockRepository(s *Storage) *StockRepository { return &StockRepository{s: s} }

// ListByStore повторяет SQL-запрос с JOIN products: остатки товаров,
// которых нет в каталоге, не возвращаются; пустой результат — [] (не nil).
func (r *StockRepository) ListByStore(_ context.Context, storeID int64) ([]domain.StockItem, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := make([]domain.StockItem, 0)
	for k, row := range r.s.stock {
		if k.storeID != storeID {
			continue
		}
		p, ok := r.s.products[k.productID]
		if !ok {
			continue
		}
		out = append(out, domain.StockItem{StoreID: storeID, Product: p, Quantity: row.quantity, UpdatedAt: row.updatedAt})
	}
	slices.SortFunc(out, func(a, b domain.StockItem) int { return cmp.Compare(a.Product.Name, b.Product.Name) })
	return out, nil
}

func (r *StockRepository) GetQuantities(_ context.Context, storeID int64, productIDs []int64) (map[int64]int, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := make(map[int64]int, len(productIDs))
	for _, id := range productIDs {
		if row, ok := r.s.stock[stockKey{storeID, id}]; ok {
			out[id] = row.quantity
		}
	}
	return out, nil
}

func (r *StockRepository) Decrease(_ context.Context, storeID, productID int64, quantity int) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	key := stockKey{storeID, productID}
	row := r.s.stock[key]
	if row.quantity < quantity {
		return &domain.InsufficientStockError{ProductID: productID, Requested: quantity, Available: row.quantity}
	}
	r.s.stock[key] = stockRow{quantity: row.quantity - quantity, updatedAt: time.Now().UTC()}
	return nil
}

// --- sales ---

type SaleRepository struct{ s *Storage }

func NewSaleRepository(s *Storage) *SaleRepository { return &SaleRepository{s: s} }

func (r *SaleRepository) Create(_ context.Context, sale *domain.Sale) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	sale.ID = newUUID()
	for i := range sale.Items {
		r.s.itemSeq++
		sale.Items[i].ID = r.s.itemSeq
	}
	stored := cloneSale(*sale)
	stored.Payment = nil
	stored.Payments = nil
	r.s.sales[sale.ID] = stored
	return nil
}

func (r *SaleRepository) GetByID(_ context.Context, storeID int64, saleID string) (domain.Sale, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	sale, ok := r.s.sales[saleID]
	if !ok || sale.StoreID != storeID {
		return domain.Sale{}, domain.ErrSaleNotFound
	}
	return cloneSale(sale), nil
}

// GetForUpdate в памяти не блокирует запись (см. ограничения пакета),
// но, как и PostgreSQL-реализация, требует вызова внутри WithinTx.
func (r *SaleRepository) GetForUpdate(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if !inTx(ctx) {
		return domain.Sale{}, errors.New("GetForUpdate must be called within a transaction")
	}
	return r.GetByID(ctx, storeID, saleID)
}

func (r *SaleRepository) MarkPaid(_ context.Context, storeID int64, saleID string, paidAt time.Time) error {
	return r.setStatus(storeID, saleID, domain.SaleStatusPaid, func(s *domain.Sale) { s.PaidAt = &paidAt })
}

func (r *SaleRepository) MarkCancelled(_ context.Context, storeID int64, saleID string, cancelledAt time.Time) error {
	return r.setStatus(storeID, saleID, domain.SaleStatusCancelled, func(s *domain.Sale) { s.CancelledAt = &cancelledAt })
}

func (r *SaleRepository) setStatus(storeID int64, saleID string, status domain.SaleStatus, apply func(*domain.Sale)) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	sale, ok := r.s.sales[saleID]
	if !ok || sale.StoreID != storeID {
		return domain.ErrSaleNotFound
	}
	if err := sale.EnsurePending(); err != nil {
		return err
	}
	sale.Status = status
	apply(&sale)
	r.s.sales[saleID] = sale
	return nil
}

// --- payments ---

type PaymentRepository struct{ s *Storage }

func NewPaymentRepository(s *Storage) *PaymentRepository { return &PaymentRepository{s: s} }

func (r *PaymentRepository) Create(_ context.Context, p *domain.Payment) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	// Повторяет ограничение БД payments_sale_id_part_no_uniq.
	for _, existing := range r.s.payments {
		if existing.SaleID == p.SaleID && existing.PartNo == p.PartNo {
			return domain.ErrSaleAlreadyPaid
		}
	}
	p.ID = newUUID()
	r.s.payments[p.ID] = *p
	return nil
}

func (r *PaymentRepository) ListBySaleID(_ context.Context, storeID int64, saleID string) ([]domain.Payment, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	out := make([]domain.Payment, 0)
	if sale, ok := r.s.sales[saleID]; !ok || sale.StoreID != storeID {
		return out, nil
	}
	for _, p := range r.s.payments {
		if p.SaleID == saleID {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b domain.Payment) int {
		return cmp.Or(cmp.Compare(a.PartNo, b.PartNo), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// --- idempotency keys ---

type IdempotencyRepository struct{ s *Storage }

func NewIdempotencyRepository(s *Storage) *IdempotencyRepository { return &IdempotencyRepository{s: s} }

func (r *IdempotencyRepository) Get(_ context.Context, key string) (*domain.IdempotencyRecord, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	rec, ok := r.s.idempotency[key]
	if !ok {
		return nil, nil
	}
	rec.RequestHash = slices.Clone(rec.RequestHash)
	return &rec, nil
}

func (r *IdempotencyRepository) Create(_ context.Context, rec *domain.IdempotencyRecord) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	// Повторяет ограничение БД payment_idempotency_keys_pkey.
	if _, exists := r.s.idempotency[rec.Key]; exists {
		return domain.ErrIdempotencyKeyConflict
	}
	stored := *rec
	stored.RequestHash = slices.Clone(rec.RequestHash)
	r.s.idempotency[rec.Key] = stored
	return nil
}
