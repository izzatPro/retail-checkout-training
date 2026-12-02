// Package httpapi — REST API сервиса: маршруты, DTO, валидация формата
// запросов и маппинг доменных ошибок в HTTP-ответы.
//
// Бизнес-правила здесь НЕ проверяются — только формат входных данных.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/service"
)

// CatalogService — то, что HTTP-слою нужно от service.CatalogService.
type CatalogService interface {
	ListStores(ctx context.Context) ([]domain.Store, error)
	GetStore(ctx context.Context, id int64) (domain.Store, error)
	ListProducts(ctx context.Context, limit, offset int) ([]domain.Product, error)
	GetProduct(ctx context.Context, id int64) (domain.Product, error)
	ListStock(ctx context.Context, storeID int64) ([]domain.StockItem, error)
}

// SaleService — то, что HTTP-слою нужно от service.SaleService.
type SaleService interface {
	Create(ctx context.Context, in service.CreateSaleInput) (domain.Sale, error)
	Get(ctx context.Context, storeID int64, saleID string) (domain.Sale, error)
	Pay(ctx context.Context, in service.PayInput) (domain.Sale, error)
	PayParts(ctx context.Context, in service.PayPartsInput) (domain.Sale, error)
	Cancel(ctx context.Context, storeID int64, saleID string) (domain.Sale, error)
}

type handler struct {
	catalog CatalogService
	sales   SaleService
	logger  *slog.Logger
}

// NewRouter собирает все маршруты API и middleware.
func NewRouter(catalog CatalogService, sales SaleService, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	h := &handler{catalog: catalog, sales: sales, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)

	mux.HandleFunc("GET /api/v1/stores", h.listStores)
	mux.HandleFunc("GET /api/v1/stores/{storeID}", h.getStore)
	mux.HandleFunc("GET /api/v1/stores/{storeID}/stock", h.listStock)

	mux.HandleFunc("GET /api/v1/products", h.listProducts)
	mux.HandleFunc("GET /api/v1/products/{productID}", h.getProduct)

	mux.HandleFunc("POST /api/v1/stores/{storeID}/sales", h.createSale)
	mux.HandleFunc("GET /api/v1/stores/{storeID}/sales/{saleID}", h.getSale)
	mux.HandleFunc("POST /api/v1/stores/{storeID}/sales/{saleID}/payment", h.paySale)
	mux.HandleFunc("POST /api/v1/stores/{storeID}/sales/{saleID}/payments", h.payParts)
	mux.HandleFunc("POST /api/v1/stores/{storeID}/sales/{saleID}/cancel", h.cancelSale)

	return chain(mux,
		requestID,
		accessLog(logger),
		recoverPanic(logger),
	)
}

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
