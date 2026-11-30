package httpapi

import (
	"net/http"

	"example.com/retail-checkout-service/internal/service"
)

func (h *handler) listStores(w http.ResponseWriter, r *http.Request) {
	stores, err := h.catalog.ListStores(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	resp := listResponse[storeResponse]{Items: make([]storeResponse, 0, len(stores))}
	for _, s := range stores {
		resp.Items = append(resp.Items, toStoreResponse(s))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) getStore(w http.ResponseWriter, r *http.Request) {
	storeID, err := pathID(r, "storeID", "store_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	store, err := h.catalog.GetStore(r.Context(), storeID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toStoreResponse(store))
}

func (h *handler) listStock(w http.ResponseWriter, r *http.Request) {
	storeID, err := pathID(r, "storeID", "store_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	items, err := h.catalog.ListStock(r.Context(), storeID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	resp := listResponse[stockItemResponse]{Items: make([]stockItemResponse, 0, len(items))}
	for _, it := range items {
		resp.Items = append(resp.Items, stockItemResponse{
			Product:  toProductResponse(it.Product),
			Quantity: it.Quantity,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) listProducts(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", service.DefaultPageLimit)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	products, err := h.catalog.ListProducts(r.Context(), limit, offset)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	resp := pageResponse[productResponse]{
		Items:  make([]productResponse, 0, len(products)),
		Limit:  limit,
		Offset: offset,
	}
	for _, p := range products {
		resp.Items = append(resp.Items, toProductResponse(p))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) getProduct(w http.ResponseWriter, r *http.Request) {
	productID, err := pathID(r, "productID", "product_id")
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	product, err := h.catalog.GetProduct(r.Context(), productID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProductResponse(product))
}
