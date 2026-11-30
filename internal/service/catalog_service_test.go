package service_test

import (
	"context"
	"errors"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/repository/memory"
	"example.com/retail-checkout-service/internal/service"
)

func newCatalog(st *memory.Storage) *service.CatalogService {
	return service.NewCatalogService(
		memory.NewStoreRepository(st),
		memory.NewProductRepository(st),
		memory.NewStockRepository(st),
	)
}

func TestCatalog_ListProductsPagination(t *testing.T) {
	f := newFixture(t)
	catalog := newCatalog(f.st)

	page, err := catalog.ListProducts(context.Background(), 2, 1)
	if err != nil {
		t.Fatalf("list products: %v", err)
	}
	if len(page) != 2 || page[0].ID != productTShirt || page[1].ID != productCap {
		t.Fatalf("unexpected page: %+v", page)
	}

	for _, limit := range []int{0, service.MaxPageLimit + 1} {
		if _, err := catalog.ListProducts(context.Background(), limit, 0); err == nil {
			t.Errorf("limit %d: expected validation error", limit)
		}
	}
}

func TestCatalog_ListStockOfUnknownStore(t *testing.T) {
	f := newFixture(t)

	_, err := newCatalog(f.st).ListStock(context.Background(), 999)

	if !errors.Is(err, domain.ErrStoreNotFound) {
		t.Fatalf("err = %v, want ErrStoreNotFound", err)
	}
}
