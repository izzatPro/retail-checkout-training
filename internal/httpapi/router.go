// Package httpapi — REST API сервиса: маршруты, DTO, валидация формата
// запросов и маппинг доменных ошибок в HTTP-ответы.
//
// Бизнес-правила здесь НЕ проверяются — только формат входных данных.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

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
	ready   func(ctx context.Context) error
}

// Option — необязательная настройка роутера.
type Option func(*handler)

// WithReadinessCheck задаёт проверку для GET /readyz, например pool.Ping:
// под, у которого недоступна БД, не должен получать трафик.
// Без неё /readyz отвечает так же, как /healthz.
func WithReadinessCheck(check func(ctx context.Context) error) Option {
	return func(h *handler) { h.ready = check }
}

// readinessTimeout ограничивает проверку готовности: зависшая БД
// должна давать быстрый 503, а не таймаут пробы.
const readinessTimeout = 2 * time.Second

// NewRouter собирает все маршруты API и middleware.
func NewRouter(catalog CatalogService, sales SaleService, logger *slog.Logger, opts ...Option) http.Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	h := &handler{catalog: catalog, sales: sales, logger: logger}
	for _, opt := range opts {
		opt(h)
	}

	mux := http.NewServeMux()
	// /healthz — процесс жив (liveness); /readyz — готов принимать трафик (readiness).
	mux.HandleFunc("GET /healthz", h.health)
	mux.HandleFunc("GET /readyz", h.readiness)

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

func (h *handler) readiness(w http.ResponseWriter, r *http.Request) {
	if h.ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()
		if err := h.ready(ctx); err != nil {
			h.logger.WarnContext(r.Context(), "readiness check failed",
				slog.String("request_id", requestIDFrom(r.Context())),
				slog.Any("error", err),
			)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
