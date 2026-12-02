package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"example.com/retail-checkout-service/internal/domain"
)

type errorResponse struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

// errorMapping — единственное место, где доменные ошибки превращаются в HTTP-статусы.
// Порядок важен: проверки идут сверху вниз.
var errorMapping = []struct {
	target error
	status int
	code   string
}{
	{domain.ErrStoreNotFound, http.StatusNotFound, "store_not_found"},
	{domain.ErrProductNotFound, http.StatusNotFound, "product_not_found"},
	{domain.ErrSaleNotFound, http.StatusNotFound, "sale_not_found"},
	{domain.ErrStoreInactive, http.StatusUnprocessableEntity, "store_inactive"},
	{domain.ErrProductInactive, http.StatusUnprocessableEntity, "product_inactive"},
	{domain.ErrPaymentAmountMismatch, http.StatusUnprocessableEntity, "payment_amount_mismatch"},
	{domain.ErrInsufficientStock, http.StatusConflict, "insufficient_stock"},
	{domain.ErrSaleAlreadyPaid, http.StatusConflict, "sale_already_paid"},
	{domain.ErrSaleCancelled, http.StatusConflict, "sale_cancelled"},
	{domain.ErrIdempotencyKeyConflict, http.StatusConflict, "idempotency_key_conflict"},
}

func (h *handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if ve, ok := errors.AsType[*domain.ValidationError](err); ok {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: errorBody{
			Code:    "validation_failed",
			Message: ve.Message,
			Field:   ve.Field,
		}})
		return
	}

	for _, m := range errorMapping {
		if errors.Is(err, m.target) {
			writeJSON(w, m.status, errorResponse{Error: errorBody{Code: m.code, Message: publicMessage(err)}})
			return
		}
	}

	// Неожиданная ошибка: детали только в лог, клиенту — общий ответ.
	// Запрос, отменённый самим клиентом (закрыл соединение), — не сбой сервиса:
	// логируем без уровня Error, чтобы не засорять алерты.
	level := slog.LevelError
	msg := "request failed"
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		level, msg = slog.LevelWarn, "request cancelled by client"
	}
	h.logger.Log(r.Context(), level, msg,
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Any("error", err),
	)
	writeJSON(w, http.StatusInternalServerError, errorResponse{Error: errorBody{
		Code:    "internal_error",
		Message: "internal server error",
	}})
}

// publicMessage возвращает текст бизнес-ошибки для клиента без внутренних
// префиксов, которые добавляют обёртки по пути из service и repository.
//
// Обёртка вида fmt.Errorf("decrease stock: %w", err) — это контекст для лога:
// её текст равен "<префикс>: " + текст вложенной ошибки, и она отбрасывается.
// Ошибка с деталями после sentinel (fmt.Errorf("%w: product_id=5", ErrX))
// и типизированные ошибки (*domain.InsufficientStockError) сохраняются целиком.
func publicMessage(err error) string {
	for {
		inner := errors.Unwrap(err)
		if inner == nil || !strings.HasSuffix(err.Error(), ": "+inner.Error()) {
			return err.Error()
		}
		err = inner
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
