package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	mixedBody = `{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":350000}]}`
	testKey   = "3b7e1f0c-2d4a-4e8b-9c6d-5a1f2e3d4c5b"
)

// doWithHeaders — как do, но с дополнительными заголовками запроса.
func doWithHeaders(t *testing.T, srv *httptest.Server, method, path, body string, headers map[string]string) apiResponse {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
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

func payParts(t *testing.T, srv *httptest.Server, storeID, saleID, key, body string) apiResponse {
	t.Helper()
	headers := map[string]string{}
	if key != "" {
		headers["Idempotency-Key"] = key
	}
	return doWithHeaders(t, srv, http.MethodPost, "/api/v1/stores/"+storeID+"/sales/"+saleID+"/payments", body, headers)
}

func errorField(r apiResponse) string {
	e, _ := r.Body["error"].(map[string]any)
	f, _ := e["field"].(string)
	return f
}

func paymentsOf(t *testing.T, r apiResponse) []map[string]any {
	t.Helper()
	raw, ok := r.Body["payments"].([]any)
	if !ok {
		t.Fatalf("payments must be a JSON array, got %#v (body %v)", r.Body["payments"], r.Body)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, p := range raw {
		out = append(out, p.(map[string]any))
	}
	return out
}

func TestMixedPaymentLifecycle(t *testing.T) {
	srv := newTestServer(t)
	saleID := createSale(t, srv)

	paid := payParts(t, srv, "1", saleID, testKey, mixedBody)
	if paid.Status != http.StatusOK || paid.Body["status"] != "paid" || paid.Body["paid_at"] == nil {
		t.Fatalf("pay parts: status %d, body %v", paid.Status, paid.Body)
	}
	if v, ok := paid.Body["payment"]; !ok || v != nil {
		t.Errorf("deprecated payment must be present and null for mixed payment, got %v (present=%v)", v, ok)
	}
	parts := paymentsOf(t, paid)
	if len(parts) != 2 ||
		parts[0]["method"] != "cash" || parts[0]["amount_uzs"] != float64(500_000) ||
		parts[1]["method"] != "card" || parts[1]["amount_uzs"] != float64(350_000) {
		t.Fatalf("unexpected parts: %v", parts)
	}
	for i, p := range parts {
		if id, _ := p["id"].(string); id == "" || p["created_at"] == nil {
			t.Errorf("part %d must have id and created_at: %v", i, p)
		}
	}

	got := do(t, srv, http.MethodGet, "/api/v1/stores/1/sales/"+saleID, "")
	gotParts := paymentsOf(t, got)
	if got.Status != http.StatusOK || got.Body["payment"] != nil || len(gotParts) != 2 ||
		gotParts[0]["id"] != parts[0]["id"] || gotParts[1]["id"] != parts[1]["id"] {
		t.Fatalf("get: status %d, body %v", got.Status, got.Body)
	}

	// Повтор (ответ не дошёл до кассы) — тот же результат, остатки не меняются повторно.
	again := payParts(t, srv, "1", saleID, testKey, mixedBody)
	againParts := paymentsOf(t, again)
	if again.Status != http.StatusOK || len(againParts) != 2 ||
		againParts[0]["id"] != parts[0]["id"] || againParts[1]["id"] != parts[1]["id"] {
		t.Fatalf("replay: status %d, body %v", again.Status, again.Body)
	}
	// Форматирование JSON не делает запрос «другим».
	reformatted := payParts(t, srv, "1", saleID, testKey,
		"{ \"payments\": [ {\"amount_uzs\": 500000, \"method\": \"cash\"},\n {\"amount_uzs\": 350000, \"method\": \"card\"} ] }")
	if reformatted.Status != http.StatusOK {
		t.Fatalf("reformatted replay: status %d, body %v", reformatted.Status, reformatted.Body)
	}

	stock := do(t, srv, http.MethodGet, "/api/v1/stores/1/stock", "")
	for _, raw := range stock.Body["items"].([]any) {
		item := raw.(map[string]any)
		if item["quantity"] != float64(4) {
			t.Errorf("stock after mixed sale: %v", item)
		}
	}
}

func TestMixedPayment_SingleMethodFillsDeprecatedPayment(t *testing.T) {
	srv := newTestServer(t)
	saleID := createSale(t, srv)

	paid := payParts(t, srv, "1", saleID, testKey, `{"payments":[{"method":"card","amount_uzs":850000}]}`)

	if paid.Status != http.StatusOK {
		t.Fatalf("status %d, body %v", paid.Status, paid.Body)
	}
	parts := paymentsOf(t, paid)
	payment, _ := paid.Body["payment"].(map[string]any)
	if len(parts) != 1 || payment == nil || payment["id"] != parts[0]["id"] || payment["method"] != "card" {
		t.Fatalf("payment must mirror the single part: payment %v, payments %v", payment, parts)
	}
}

func TestMixedPaymentErrors(t *testing.T) {
	srv := newTestServer(t)
	saleID := createSale(t, srv)

	tests := []struct {
		name       string
		storeID    string
		saleID     string
		key        string
		body       string
		wantStatus int
		wantCode   string
		wantField  string
	}{
		{"missing idempotency key", "1", saleID, "", mixedBody, 400, "validation_failed", "Idempotency-Key"},
		{"short idempotency key", "1", saleID, "1234567", mixedBody, 400, "validation_failed", "Idempotency-Key"},
		{"long idempotency key", "1", saleID, strings.Repeat("k", 65), mixedBody, 400, "validation_failed", "Idempotency-Key"},
		{"empty payments", "1", saleID, testKey, `{"payments":[]}`, 400, "validation_failed", "payments"},
		{"null payments", "1", saleID, testKey, `{"payments":null}`, 400, "validation_failed", "payments"},
		{"missing payments", "1", saleID, testKey, `{}`, 400, "validation_failed", "payments"},
		{"three payments", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":1},{"method":"card","amount_uzs":1},{"method":"cash","amount_uzs":1}]}`,
			400, "validation_failed", "payments"},
		{"duplicate method", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"cash","amount_uzs":350000}]}`,
			400, "validation_failed", "payments[1].method"},
		{"unknown method", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"payme","amount_uzs":350000}]}`,
			400, "validation_failed", "payments[1].method"},
		{"zero amount", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":0},{"method":"card","amount_uzs":850000}]}`,
			400, "validation_failed", "payments[0].amount_uzs"},
		{"negative amount", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":1200000},{"method":"card","amount_uzs":-350000}]}`,
			400, "validation_failed", "payments[1].amount_uzs"},
		{"fractional amount", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":350000.5}]}`,
			400, "validation_failed", "payments[1].amount_uzs"},
		{"amount as string", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":"350000"}]}`,
			400, "validation_failed", "payments[1].amount_uzs"},
		{"amount exceeds int64", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":9223372036854775808},{"method":"card","amount_uzs":1}]}`,
			400, "validation_failed", "payments[0].amount_uzs"},
		{"unknown field in part", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000,"tip":1000},{"method":"card","amount_uzs":350000}]}`,
			400, "validation_failed", "payments[0]"},
		{"part is not an object", "1", saleID, testKey, `{"payments":[850000]}`, 400, "validation_failed", "payments[0]"},
		{"unknown top-level field", "1", saleID, testKey, `{"payments":[],"change":0}`, 400, "validation_failed", "body"},
		{"two json objects", "1", saleID, testKey, mixedBody + `{}`, 400, "validation_failed", "body"},
		{"sum less than total", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":300000}]}`,
			422, "payment_amount_mismatch", ""},
		{"sum greater than total", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":400000}]}`,
			422, "payment_amount_mismatch", ""},
		{"sum overflows int64", "1", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":9223372036854775807},{"method":"card","amount_uzs":9223372036854775807}]}`,
			422, "payment_amount_mismatch", ""},
		{"sale of another store", "2", saleID, testKey, mixedBody, 404, "sale_not_found", ""},
		{"unknown sale", "1", "00000000-0000-4000-8000-000000000000", testKey, mixedBody, 404, "sale_not_found", ""},
		{"invalid sale id", "1", "not-a-uuid", testKey, mixedBody, 400, "validation_failed", "sale_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := payParts(t, srv, tt.storeID, tt.saleID, tt.key, tt.body)
			if resp.Status != tt.wantStatus || errorCode(resp) != tt.wantCode || errorField(resp) != tt.wantField {
				t.Fatalf("got %d %q field %q, want %d %q field %q (body %v)",
					resp.Status, errorCode(resp), errorField(resp), tt.wantStatus, tt.wantCode, tt.wantField, resp.Body)
			}
		})
	}

	// Сообщение о несовпадении суммы содержит ожидаемую и полученную сумму.
	mismatch := payParts(t, srv, "1", saleID, testKey,
		`{"payments":[{"method":"cash","amount_uzs":500000},{"method":"card","amount_uzs":300000}]}`)
	msg, _ := mismatch.Body["error"].(map[string]any)["message"].(string)
	if !strings.Contains(msg, "850000") || !strings.Contains(msg, "800000") {
		t.Errorf("mismatch message must contain expected and received sums, got %q", msg)
	}

	// После всех ошибочных запросов продажа не оплачена и ключ свободен.
	got := do(t, srv, http.MethodGet, "/api/v1/stores/1/sales/"+saleID, "")
	if got.Body["status"] != "pending" || len(paymentsOf(t, got)) != 0 {
		t.Fatalf("sale must stay pending without payments, got %v", got.Body)
	}
	if ok := payParts(t, srv, "1", saleID, testKey, mixedBody); ok.Status != http.StatusOK {
		t.Fatalf("key must be free after failed attempts: status %d, body %v", ok.Status, ok.Body)
	}
}

func TestMixedPaymentConflicts(t *testing.T) {
	srv := newTestServer(t)
	saleID := createSale(t, srv)
	otherSaleID := createSale(t, srv)
	if resp := payParts(t, srv, "1", saleID, testKey, mixedBody); resp.Status != http.StatusOK {
		t.Fatalf("first payment: status %d, body %v", resp.Status, resp.Body)
	}
	cancelledID := createSale(t, srv)
	if resp := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+cancelledID+"/cancel", ""); resp.Status != http.StatusOK {
		t.Fatalf("cancel: status %d", resp.Status)
	}

	tests := []struct {
		name     string
		saleID   string
		key      string
		body     string
		wantCode string
	}{
		{"same key, different body", saleID, testKey,
			`{"payments":[{"method":"cash","amount_uzs":600000},{"method":"card","amount_uzs":250000}]}`, "idempotency_key_conflict"},
		{"same key, different sale", otherSaleID, testKey, mixedBody, "idempotency_key_conflict"},
		{"different key, already paid", saleID, "another-key-0001", mixedBody, "sale_already_paid"},
		{"cancelled sale", cancelledID, "another-key-0002", mixedBody, "sale_cancelled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := payParts(t, srv, "1", tt.saleID, tt.key, tt.body)
			if resp.Status != http.StatusConflict || errorCode(resp) != tt.wantCode {
				t.Fatalf("got %d %q, want 409 %q (body %v)", resp.Status, errorCode(resp), tt.wantCode, resp.Body)
			}
		})
	}

	// Старый эндпоинт тоже видит продажу оплаченной.
	old := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+saleID+"/payment", `{"method":"cash","amount_uzs":850000}`)
	if old.Status != http.StatusConflict || errorCode(old) != "sale_already_paid" {
		t.Fatalf("old endpoint: got %d %q", old.Status, errorCode(old))
	}
	other := do(t, srv, http.MethodGet, "/api/v1/stores/1/sales/"+otherSaleID, "")
	if other.Body["status"] != "pending" {
		t.Fatalf("other sale must stay pending, got %v", other.Body["status"])
	}
}

func TestSaleResponsePaymentsField(t *testing.T) {
	srv := newTestServer(t)

	created := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales", basket)
	if parts := paymentsOf(t, created); len(parts) != 0 {
		t.Fatalf("new sale: payments = %v, want []", parts)
	}
	saleID := created.Body["id"].(string)

	paid := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+saleID+"/payment", `{"method":"cash","amount_uzs":850000}`)
	parts := paymentsOf(t, paid)
	payment, _ := paid.Body["payment"].(map[string]any)
	if len(parts) != 1 || payment == nil || payment["id"] != parts[0]["id"] || parts[0]["method"] != "cash" {
		t.Fatalf("old endpoint: payment %v, payments %v", payment, parts)
	}

	cancelledID := createSale(t, srv)
	cancelled := do(t, srv, http.MethodPost, "/api/v1/stores/1/sales/"+cancelledID+"/cancel", "")
	if parts := paymentsOf(t, cancelled); len(parts) != 0 || cancelled.Body["payment"] != nil {
		t.Fatalf("cancelled sale: payment %v, payments %v", cancelled.Body["payment"], parts)
	}
}
