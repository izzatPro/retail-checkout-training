package httpapi

import (
	"encoding/json"
	"time"

	"example.com/retail-checkout-service/internal/domain"
)

// --- requests ---

type createSaleRequest struct {
	CashierID   string                  `json:"cashier_id"`
	DiscountUZS int64                   `json:"discount_uzs"`
	Items       []createSaleItemRequest `json:"items"`
}

type createSaleItemRequest struct {
	ProductID int64 `json:"product_id"`
	Quantity  int   `json:"quantity"`
}

type payRequest struct {
	Method    string `json:"method"`
	AmountUZS int64  `json:"amount_uzs"`
}

// payPartsRequest — тело POST .../payments. Элементы декодируются по одному
// (decodeJSONElement), чтобы ошибки формата указывали путь с индексом.
type payPartsRequest struct {
	Payments []json.RawMessage `json:"payments"`
}

type payPartRequest struct {
	Method    string `json:"method"`
	AmountUZS int64  `json:"amount_uzs"`
}

// --- responses ---

type listResponse[T any] struct {
	Items []T `json:"items"`
}

type pageResponse[T any] struct {
	Items  []T `json:"items"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

type storeResponse struct {
	ID        int64     `json:"id"`
	Code      string    `json:"code"`
	Name      string    `json:"name"`
	City      string    `json:"city"`
	Address   string    `json:"address"`
	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
}

func toStoreResponse(s domain.Store) storeResponse {
	return storeResponse{
		ID: s.ID, Code: s.Code, Name: s.Name, City: s.City, Address: s.Address,
		IsActive: s.IsActive, CreatedAt: s.CreatedAt.UTC(),
	}
}

type productResponse struct {
	ID       int64  `json:"id"`
	SKU      string `json:"sku"`
	Barcode  string `json:"barcode,omitempty"`
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	PriceUZS int64  `json:"price_uzs"`
	IsActive bool   `json:"is_active"`
}

func toProductResponse(p domain.Product) productResponse {
	return productResponse{
		ID: p.ID, SKU: p.SKU, Barcode: p.Barcode, Name: p.Name, Unit: p.Unit,
		PriceUZS: p.PriceUZS, IsActive: p.IsActive,
	}
}

type stockItemResponse struct {
	Product  productResponse `json:"product"`
	Quantity int             `json:"quantity"`
}

type saleResponse struct {
	ID          string             `json:"id"`
	StoreID     int64              `json:"store_id"`
	CashierID   string             `json:"cashier_id"`
	Status      string             `json:"status"`
	Items       []saleItemResponse `json:"items"`
	SubtotalUZS int64              `json:"subtotal_uzs"`
	DiscountUZS int64              `json:"discount_uzs"`
	TotalUZS    int64              `json:"total_uzs"`
	VATUZS      int64              `json:"vat_uzs"`
	// Payment — deprecated: заполнено, только если продажа оплачена одним способом.
	Payment *paymentResponse `json:"payment"`
	// Payments — все части оплаты в порядке запроса; [] для неоплаченной продажи.
	Payments    []paymentResponse `json:"payments"`
	CreatedAt   time.Time         `json:"created_at"`
	PaidAt      *time.Time        `json:"paid_at,omitempty"`
	CancelledAt *time.Time        `json:"cancelled_at,omitempty"`
}

type saleItemResponse struct {
	ProductID    int64  `json:"product_id"`
	SKU          string `json:"sku"`
	Name         string `json:"name"`
	UnitPriceUZS int64  `json:"unit_price_uzs"`
	Quantity     int    `json:"quantity"`
	LineTotalUZS int64  `json:"line_total_uzs"`
}

type paymentResponse struct {
	ID        string    `json:"id"`
	Method    string    `json:"method"`
	AmountUZS int64     `json:"amount_uzs"`
	CreatedAt time.Time `json:"created_at"`
}

func toSaleResponse(s domain.Sale) saleResponse {
	items := make([]saleItemResponse, 0, len(s.Items))
	for _, it := range s.Items {
		items = append(items, saleItemResponse{
			ProductID:    it.ProductID,
			SKU:          it.SKU,
			Name:         it.Name,
			UnitPriceUZS: it.UnitPriceUZS,
			Quantity:     it.Quantity,
			LineTotalUZS: it.LineTotalUZS,
		})
	}

	resp := saleResponse{
		ID:          s.ID,
		StoreID:     s.StoreID,
		CashierID:   s.CashierID,
		Status:      string(s.Status),
		Items:       items,
		SubtotalUZS: s.SubtotalUZS,
		DiscountUZS: s.DiscountUZS,
		TotalUZS:    s.TotalUZS,
		VATUZS:      s.VATUZS,
		CreatedAt:   s.CreatedAt.UTC(),
		PaidAt:      utcPtr(s.PaidAt),
		CancelledAt: utcPtr(s.CancelledAt),
	}
	if s.Payment != nil {
		p := toPaymentResponse(*s.Payment)
		resp.Payment = &p
	}
	resp.Payments = make([]paymentResponse, 0, len(s.Payments))
	for _, p := range s.Payments {
		resp.Payments = append(resp.Payments, toPaymentResponse(p))
	}
	return resp
}

func toPaymentResponse(p domain.Payment) paymentResponse {
	return paymentResponse{
		ID:        p.ID,
		Method:    string(p.Method),
		AmountUZS: p.AmountUZS,
		CreatedAt: p.CreatedAt.UTC(),
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
