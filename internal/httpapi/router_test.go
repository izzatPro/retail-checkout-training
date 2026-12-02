package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/httpapi"
	"example.com/retail-checkout-service/internal/repository/memory"
	"example.com/retail-checkout-service/internal/service"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	st := memory.NewStorage()
	st.AddStore(domain.Store{ID: 1, Code: "TAS-CHL-01", Name: "Чиланзар", City: "Ташкент", IsActive: true})
	st.AddStore(domain.Store{ID: 2, Code: "TAS-YUN-01", Name: "Юнусабад", City: "Ташкент", IsActive: true})
	st.AddProduct(domain.Product{ID: 1, SKU: "SNK-RUN-42", Name: "Кроссовки беговые, р. 42", Unit: "pcs", PriceUZS: 650_000, IsActive: true})
	st.AddProduct(domain.Product{ID: 2, SKU: "TSH-BAS-M", Name: "Футболка хлопковая базовая, M", Unit: "pcs", PriceUZS: 115_000, IsActive: true})
	st.AddProduct(domain.Product{ID: 3, SKU: "CAP-BSB-01", Name: "Бейсболка", Unit: "pcs", PriceUZS: 85_000, IsActive: true})
	st.SetStock(1, 1, 5)
	st.SetStock(1, 2, 5)
	st.SetStock(1, 3, 5)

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

	srv := httptest.NewServer(httpapi.NewRouter(catalog, sales, nil))
	t.Cleanup(srv.Close)
	return srv
}

type apiResponse struct {
	Status int
	Body   map[string]any
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) apiResponse {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	out := apiResponse{Status: resp.StatusCode}
	if err := json.NewDecoder(resp.Body).Decode(&out.Body); err != nil {
		t.Fatalf("decode response body: %v", err)
	}
	return out
}

func errorCode(r apiResponse) string {
	e, _ := r.Body["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

const basket = `{
	"cashier_id": "cashier-07",
	"items": [
		{"product_id": 1, "quantity": 1},
		{"product_id": 2, "quantity": 1},
		{"product_id": 3, "quantity": 1}
	]
}`

func createSale(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	resp := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", basket)
	if resp.Status != http.StatusCreated {
		t.Fatalf("create sale: status %d, body %v", resp.Status, resp.Body)
	}
	return resp.Body["id"].(string)
}

func TestSaleLifecycle(t *testing.T) {
	srv := newTestServer(t)

	created := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", basket)
	if created.Status != http.StatusCreated {
		t.Fatalf("create: status %d, body %v", created.Status, created.Body)
	}
	if created.Body["total_uzs"] != float64(850_000) || created.Body["status"] != "pending" || created.Body["payment"] != nil {
		t.Fatalf("unexpected created sale: %v", created.Body)
	}
	saleID := created.Body["id"].(string)

	paid := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+saleID+"/payment",
		`{"method": "card", "amount_uzs": 850000}`)
	if paid.Status != http.StatusOK {
		t.Fatalf("pay: status %d, body %v", paid.Status, paid.Body)
	}
	payment, _ := paid.Body["payment"].(map[string]any)
	if paid.Body["status"] != "paid" || payment["method"] != "card" || payment["amount_uzs"] != float64(850_000) {
		t.Fatalf("unexpected paid sale: %v", paid.Body)
	}

	got := do(t, srv, http.MethodGet, "/api/v1/stores/1/sales/"+saleID, "")
	if got.Status != http.StatusOK || got.Body["status"] != "paid" {
		t.Fatalf("get: status %d, body %v", got.Status, got.Body)
	}

	again := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+saleID+"/payment",
		`{"method": "cash", "amount_uzs": 850000}`)
	if again.Status != http.StatusConflict || errorCode(again) != "sale_already_paid" {
		t.Fatalf("second pay: status %d, body %v", again.Status, again.Body)
	}

	stock := do(t, srv, http.MethodGet, "/api/v1/stores/1/stock", "")
	for _, raw := range stock.Body["items"].([]any) {
		item := raw.(map[string]any)
		if item["quantity"] != float64(4) {
			t.Errorf("stock after sale: %v", item)
		}
	}
}

func TestPaymentErrors(t *testing.T) {
	srv := newTestServer(t)
	saleID := createSale(t, srv)
	payPath := "/api/v1/stores/1/sales/" + saleID + "/payment"

	tests := []struct {
		name       string
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"amount mismatch", payPath, `{"method":"cash","amount_uzs":500000}`, http.StatusUnprocessableEntity, "payment_amount_mismatch"},
		{"fractional amount", payPath, `{"method":"cash","amount_uzs":850000.5}`, http.StatusBadRequest, "validation_failed"},
		{"amount as string", payPath, `{"method":"cash","amount_uzs":"850000"}`, http.StatusBadRequest, "validation_failed"},
		{"unknown method", payPath, `{"method":"crypto","amount_uzs":850000}`, http.StatusBadRequest, "validation_failed"},
		{"unknown field", payPath, `{"method":"cash","amount_uzs":850000,"tip":1000}`, http.StatusBadRequest, "validation_failed"},
		{"malformed json", payPath, `{"method":`, http.StatusBadRequest, "validation_failed"},
		{"empty body", payPath, ``, http.StatusBadRequest, "validation_failed"},
		{"two json objects", payPath, `{"method":"cash","amount_uzs":850000}{}`, http.StatusBadRequest, "validation_failed"},
		{"invalid sale id", "/api/v1/stores/1/sales/not-a-uuid/payment", `{"method":"cash","amount_uzs":850000}`, http.StatusBadRequest, "validation_failed"},
		{"sale of another store", "/api/v1/stores/2/sales/" + saleID + "/payment", `{"method":"cash","amount_uzs":850000}`, http.StatusNotFound, "sale_not_found"},
		{"unknown sale", "/api/v1/stores/1/sales/00000000-0000-4000-8000-000000000000/payment", `{"method":"cash","amount_uzs":850000}`, http.StatusNotFound, "sale_not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := do(t, srv, http.MethodPost, tt.path, tt.body)
			if resp.Status != tt.wantStatus || errorCode(resp) != tt.wantCode {
				t.Fatalf("got %d %q, want %d %q (body %v)", resp.Status, errorCode(resp), tt.wantStatus, tt.wantCode, resp.Body)
			}
		})
	}

	// После всех ошибочных запросов продажа должна остаться неоплаченной.
	got := do(t, srv, http.MethodGet, "/api/v1/stores/1/sales/"+saleID, "")
	if got.Body["status"] != "pending" {
		t.Fatalf("sale must stay pending, got %v", got.Body["status"])
	}
}

func TestCreateSaleErrors(t *testing.T) {
	srv := newTestServer(t)

	tests := []struct {
		name       string
		path       string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"unknown store", "/api/v1/stores/99/sales", basket, http.StatusNotFound, "store_not_found"},
		{"invalid store id", "/api/v1/stores/abc/sales", basket, http.StatusBadRequest, "validation_failed"},
		{"empty items", "/api/v1/stores/1/sales", `{"cashier_id":"c1","items":[]}`, http.StatusBadRequest, "validation_failed"},
		{"insufficient stock", "/api/v1/stores/1/sales", `{"cashier_id":"c1","items":[{"product_id":1,"quantity":6}]}`, http.StatusConflict, "insufficient_stock"},
		{"unknown product", "/api/v1/stores/1/sales", `{"cashier_id":"c1","items":[{"product_id":42,"quantity":1}]}`, http.StatusNotFound, "product_not_found"},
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

func TestCatalogEndpoints(t *testing.T) {
	srv := newTestServer(t)

	stores := do(t, srv, http.MethodGet, "/api/v1/stores", "")
	if stores.Status != http.StatusOK || len(stores.Body["items"].([]any)) != 2 {
		t.Fatalf("stores: %d %v", stores.Status, stores.Body)
	}

	products := do(t, srv, http.MethodGet, "/api/v1/products?limit=2", "")
	if products.Status != http.StatusOK || len(products.Body["items"].([]any)) != 2 || products.Body["limit"] != float64(2) {
		t.Fatalf("products: %d %v", products.Status, products.Body)
	}

	for path, want := range map[string]int{
		"/api/v1/products/1":         http.StatusOK,
		"/api/v1/products/999":       http.StatusNotFound,
		"/api/v1/products?limit=500": http.StatusBadRequest,
		"/api/v1/stores/99/stock":    http.StatusNotFound,
		"/healthz":                   http.StatusOK,
	} {
		if got := do(t, srv, http.MethodGet, path, "").Status; got != want {
			t.Errorf("GET %s: status %d, want %d", path, got, want)
		}
	}
}

func TestRequestIDIsPropagated(t *testing.T) {
	srv := newTestServer(t)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
	req.Header.Set("X-Request-ID", "test-req-1")

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if got := resp.Header.Get("X-Request-ID"); got != "test-req-1" {
		t.Fatalf("X-Request-ID = %q, want test-req-1", got)
	}
}

// TestHealthz фиксирует контракт проверки живости: его использует healthcheck
// контейнера (docker-compose.yml), поэтому тело и заголовки сверяются точно.
func TestHealthz(t *testing.T) {
	srv := newTestServer(t)

	tests := []struct {
		name            string
		method          string
		wantStatus      int
		wantContentType string // пусто — не проверяем
		wantBody        string // пусто — не проверяем
	}{
		{
			name:            "GET returns ok",
			method:          http.MethodGet,
			wantStatus:      http.StatusOK,
			wantContentType: "application/json; charset=utf-8",
			wantBody:        `{"status":"ok"}`,
		},
		{
			name:       "POST is not allowed",
			method:     http.MethodPost,
			wantStatus: http.StatusMethodNotAllowed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(tt.method, srv.URL+"/healthz", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", resp.StatusCode, tt.wantStatus, body)
			}
			if tt.wantContentType != "" {
				if got := resp.Header.Get("Content-Type"); got != tt.wantContentType {
					t.Errorf("Content-Type = %q, want %q", got, tt.wantContentType)
				}
			}
			if tt.wantBody != "" {
				if got := strings.TrimSpace(string(body)); got != tt.wantBody {
					t.Errorf("body = %q, want %q", got, tt.wantBody)
				}
			}
		})
	}
}
