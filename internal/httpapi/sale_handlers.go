package httpapi

import (
	"fmt"
	"net/http"

	"example.com/retail-checkout-service/internal/domain"
	"example.com/retail-checkout-service/internal/service"
)

// POST /api/v1/stores/{storeID}/sales
func (h *handler) createSale(w http.ResponseWriter, r *http.Request) {
	storeID, err := pathID(r, "storeID", "store_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	var req createSaleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, err)
		return
	}

	in := service.CreateSaleInput{
		StoreID:     storeID,
		CashierID:   req.CashierID,
		DiscountUZS: req.DiscountUZS,
		Items:       make([]service.CreateSaleItemInput, 0, len(req.Items)),
	}
	for _, it := range req.Items {
		in.Items = append(in.Items, service.CreateSaleItemInput{ProductID: it.ProductID, Quantity: it.Quantity})
	}

	sale, err := h.sales.Create(r.Context(), in)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toSaleResponse(sale))
}

// GET /api/v1/stores/{storeID}/sales/{saleID}
func (h *handler) getSale(w http.ResponseWriter, r *http.Request) {
	storeID, saleID, err := saleRef(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	sale, err := h.sales.Get(r.Context(), storeID, saleID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSaleResponse(sale))
}

// POST /api/v1/stores/{storeID}/sales/{saleID}/payment
func (h *handler) paySale(w http.ResponseWriter, r *http.Request) {
	storeID, saleID, err := saleRef(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	var req payRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, err)
		return
	}

	sale, err := h.sales.Pay(r.Context(), service.PayInput{
		StoreID:   storeID,
		SaleID:    saleID,
		Method:    domain.PaymentMethod(req.Method),
		AmountUZS: req.AmountUZS,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSaleResponse(sale))
}

// idempotencyKeyHeader — заголовок ключа идемпотентности для POST .../payments.
const idempotencyKeyHeader = "Idempotency-Key"

// POST /api/v1/stores/{storeID}/sales/{saleID}/payments
func (h *handler) payParts(w http.ResponseWriter, r *http.Request) {
	storeID, saleID, err := saleRef(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	var req payPartsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, r, err)
		return
	}

	in := service.PayPartsInput{
		StoreID:        storeID,
		SaleID:         saleID,
		IdempotencyKey: r.Header.Get(idempotencyKeyHeader),
		Parts:          make([]service.PaymentPartInput, 0, len(req.Payments)),
	}
	// Здесь проверяется только формат элементов; количество частей,
	// способы и суммы проверяет сервис (тело ограничено maxBodyBytes).
	for i, raw := range req.Payments {
		var part payPartRequest
		if err := decodeJSONElement(raw, &part, fmt.Sprintf("payments[%d]", i)); err != nil {
			h.writeError(w, r, err)
			return
		}
		in.Parts = append(in.Parts, service.PaymentPartInput{
			Method:    domain.PaymentMethod(part.Method),
			AmountUZS: part.AmountUZS,
		})
	}

	sale, err := h.sales.PayParts(r.Context(), in)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSaleResponse(sale))
}

// POST /api/v1/stores/{storeID}/sales/{saleID}/cancel
func (h *handler) cancelSale(w http.ResponseWriter, r *http.Request) {
	storeID, saleID, err := saleRef(r)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	sale, err := h.sales.Cancel(r.Context(), storeID, saleID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSaleResponse(sale))
}

func saleRef(r *http.Request) (int64, string, error) {
	storeID, err := pathID(r, "storeID", "store_id")
	if err != nil {
		return 0, "", err
	}
	saleID, err := pathUUID(r, "saleID", "sale_id")
	if err != nil {
		return 0, "", err
	}
	return storeID, saleID, nil
}
