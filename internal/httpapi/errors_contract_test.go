package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/httpapi"
	"example.com/retail-checkout-service/internal/repository/memory"
	"example.com/retail-checkout-service/internal/service"
)

// newServerWithInactive — тестовый сервер, где есть закрытый магазин (3)
// и снятый с продажи товар (4), а остаток кроссовок в магазине 1 — одна штука.
func newServerWithInactive(t *testing.T, opts ...httpapi.Option) *httptest.Server {
	t.Helper()
	st := memory.NewStorage()
	st.AddStore(domain.Store{ID: 1, Code: "TAS-CHL-01", Name: "Чиланзар", City: "Ташкент", IsActive: true})
	st.AddStore(domain.Store{ID: 3, Code: "TAS-SRG-01", Name: "Сергели", City: "Ташкент", IsActive: false})
	st.AddProduct(domain.Product{ID: 1, SKU: "SNK-RUN-42", Name: "Кроссовки беговые, р. 42", Unit: "pcs", PriceUZS: 650_000, IsActive: true})
	st.AddProduct(domain.Product{ID: 4, SKU: "BAG-WST-OLD", Name: "Сумка поясная", Unit: "pcs", PriceUZS: 150_000, IsActive: false})
	st.SetStock(1, 1, 1)
	st.SetStock(1, 4, 2)

	catalog := service.NewCatalogService(memory.NewStoreRepository(st), memory.NewProductRepository(st), memory.NewStockRepository(st))
	sales := service.NewSaleService(service.SaleDeps{
		Tx:          st,
		Stores:      memory.NewStoreRepository(st),
		Products:    memory.NewProductRepository(st),
		Stock:       memory.NewStockRepository(st),
		Sales:       memory.NewSaleRepository(st),
		Payments:    memory.NewPaymentRepository(st),
		Idempotency: memory.NewIdempotencyRepository(st),
	})
	srv := httptest.NewServer(httpapi.NewRouter(catalog, sales, nil, opts...))
	t.Cleanup(srv.Close)
	return srv
}

func errorMessage(r apiResponse) string {
	e, _ := r.Body["error"].(map[string]any)
	msg, _ := e["message"].(string)
	return msg
}

func TestInactiveStoreAndProductCodes(t *testing.T) {
	srv := newServerWithInactive(t)

	tests := []struct {
		name       string
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"inactive store", "/api/v1/stores/3/sales",
			`{"cashier_id":"c1","items":[{"product_id":1,"quantity":1}]}`,
			http.StatusUnprocessableEntity, "store_inactive"},
		{"inactive product", "/api/v1/stores/1/sales",
			`{"cashier_id":"c1","items":[{"product_id":4,"quantity":1}]}`,
			http.StatusUnprocessableEntity, "product_inactive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := do(t, srv, http.MethodPost, tt.path, tt.body)
			if resp.Status != tt.wantStatus || errorCode(resp) != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q (body %v)", resp.Status, errorCode(resp), tt.wantStatus, tt.wantCode, resp.Body)
			}
		})
	}
}

// Ответы 400 описывают ошибку в терминах API: без имён Go-типов,
// путь к полю — в том же формате, что у ошибок сервиса.
func TestValidationErrorsUseAPITerms(t *testing.T) {
	srv := newServerWithInactive(t)

	tests := []struct {
		name      string
		body      string
		wantField string
		wantMsg   string
	}{
		{"array instead of object", `[]`, "body", "must be a JSON object"},
		{"string instead of array", `{"cashier_id":"c1","items":"x"}`, "items", "must be of type array"},
		{"wrong item type", `{"cashier_id":"c1","items":[{"product_id":1,"quantity":"one"}]}`, "items[0].quantity", "must be of type integer"},
		{"second item", `{"cashier_id":"c1","items":[{"product_id":1,"quantity":1},{"product_id":"x","quantity":1}]}`, "items[1].product_id", "must be of type integer"},
		{"number instead of string", `{"cashier_id":7,"items":[]}`, "cashier_id", "must be of type string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", tt.body)
			if resp.Status != http.StatusBadRequest || errorCode(resp) != "validation_failed" {
				t.Fatalf("got %d %q, want 400 validation_failed (body %v)", resp.Status, errorCode(resp), resp.Body)
			}
			if got := errorField(resp); got != tt.wantField {
				t.Errorf("field = %q, want %q", got, tt.wantField)
			}
			if got := errorMessage(resp); got != tt.wantMsg {
				t.Errorf("message = %q, want %q", got, tt.wantMsg)
			}
		})
	}
}

// Сообщение бизнес-ошибки не содержит внутренних префиксов обёрток
// ("decrease stock: ..."), но сохраняет детали самой ошибки.
func TestBusinessErrorMessageHasNoInternalPrefixes(t *testing.T) {
	srv := newServerWithInactive(t)
	body := `{"cashier_id":"c1","items":[{"product_id":1,"quantity":1}]}`
	first := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", body)
	second := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", body)
	if first.Status != http.StatusCreated || second.Status != http.StatusCreated {
		t.Fatalf("create sales: %d, %d", first.Status, second.Status)
	}

	// Единственная пара кроссовок уходит первой продаже.
	paid := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+first.Body["id"].(string)+"/payment",
		`{"method":"card","amount_uzs":650000}`)
	if paid.Status != http.StatusOK {
		t.Fatalf("pay first sale: %d %v", paid.Status, paid.Body)
	}

	resp := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+second.Body["id"].(string)+"/payment",
		`{"method":"card","amount_uzs":650000}`)
	if resp.Status != http.StatusConflict || errorCode(resp) != "insufficient_stock" {
		t.Fatalf("got %d %q, want 409 insufficient_stock", resp.Status, errorCode(resp))
	}
	want := "insufficient stock for product 1: requested 1, available 0"
	if got := errorMessage(resp); got != want {
		t.Errorf("message = %q, want %q", got, want)
	}

	// Повторная оплата: ошибка из репозитория приходит обёрнутой, клиент видит только её текст.
	again := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+first.Body["id"].(string)+"/payment",
		`{"method":"card","amount_uzs":650000}`)
	if got := errorMessage(again); got != domain.ErrSaleAlreadyPaid.Error() {
		t.Errorf("message = %q, want %q", got, domain.ErrSaleAlreadyPaid.Error())
	}
}

func TestReadiness(t *testing.T) {
	tests := []struct {
		name       string
		opts       []httpapi.Option
		wantStatus int
		wantBody   string
	}{
		{"no check configured", nil, http.StatusOK, "ok"},
		{"check passes", []httpapi.Option{httpapi.WithReadinessCheck(func(context.Context) error { return nil })},
			http.StatusOK, "ok"},
		{"database is down", []httpapi.Option{httpapi.WithReadinessCheck(func(context.Context) error { return errors.New("connection refused") })},
			http.StatusServiceUnavailable, "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newServerWithInactive(t, tt.opts...)
			resp := do(t, srv, http.MethodGet, "/readyz", "")
			if resp.Status != tt.wantStatus || resp.Body["status"] != tt.wantBody {
				t.Fatalf("got %d %v, want %d status=%q", resp.Status, resp.Body, tt.wantStatus, tt.wantBody)
			}
			if strings.Contains(resp.Body["status"].(string), "refused") {
				t.Error("readiness response must not expose error details")
			}
		})
	}
}
