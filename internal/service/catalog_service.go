package service

import (
	"context"
	"fmt"

	"example.com/retail-checkout-service/internal/domain"
)

const (
	DefaultPageLimit = 50
	MaxPageLimit     = 200
)

// CatalogService — чтение справочников: магазины, каталог товаров, остатки.
type CatalogService struct {
	stores   StoreRepository
	products ProductRepository
	stock    StockRepository
}

func NewCatalogService(stores StoreRepository, products ProductRepository, stock StockRepository) *CatalogService {
	return &CatalogService{stores: stores, products: products, stock: stock}
}

func (s *CatalogService) ListStores(ctx context.Context) ([]domain.Store, error) {
	stores, err := s.stores.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list stores: %w", err)
	}
	return stores, nil
}

func (s *CatalogService) GetStore(ctx context.Context, id int64) (domain.Store, error) {
	return s.stores.GetByID(ctx, id)
}

func (s *CatalogService) ListProducts(ctx context.Context, limit, offset int) ([]domain.Product, error) {
	if limit <= 0 || limit > MaxPageLimit {
		return nil, domain.NewValidationError("limit", fmt.Sprintf("must be between 1 and %d", MaxPageLimit))
	}
	if offset < 0 {
		return nil, domain.NewValidationError("offset", "must not be negative")
	}
	products, err := s.products.List(ctx, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}
	return products, nil
}

func (s *CatalogService) GetProduct(ctx context.Context, id int64) (domain.Product, error) {
	return s.products.GetByID(ctx, id)
}

// ListStock возвращает остатки магазина. Для несуществующего магазина —
// domain.ErrStoreNotFound, а не пустой список.
func (s *CatalogService) ListStock(ctx context.Context, storeID int64) ([]domain.StockItem, error) {
	if _, err := s.stores.GetByID(ctx, storeID); err != nil {
		return nil, err
	}
	items, err := s.stock.ListByStore(ctx, storeID)
	if err != nil {
		return nil, fmt.Errorf("list stock: %w", err)
	}
	return items, nil
}
