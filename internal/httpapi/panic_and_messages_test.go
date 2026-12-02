package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/retail-checkout-service/internal/domain"
)

func TestPublicMessage(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"sentinel", domain.ErrSaleAlreadyPaid, "sale is already paid"},
		{"context prefix is dropped", fmt.Errorf("create payment: %w", domain.ErrSaleAlreadyPaid), "sale is already paid"},
		{"nested prefixes are dropped",
			fmt.Errorf("mark sale paid: %w", fmt.Errorf("update: %w", domain.ErrSaleCancelled)), "sale is cancelled"},
		{"details after sentinel are kept",
			fmt.Errorf("%w: product_id=5", domain.ErrProductNotFound), "product not found: product_id=5"},
		{"prefix before details is dropped",
			fmt.Errorf("load: %w", fmt.Errorf("%w: product_id=5", domain.ErrProductNotFound)), "product not found: product_id=5"},
		{"typed error is kept",
			fmt.Errorf("decrease stock: %w", &domain.InsufficientStockError{ProductID: 1, Requested: 2, Available: 0}),
			"insufficient stock for product 1: requested 2, available 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := publicMessage(tt.err); got != tt.want {
				t.Errorf("publicMessage = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAPIFieldPath(t *testing.T) {
	tests := map[string]string{
		"cashier_id":           "cashier_id",
		"items.0.quantity":     "items[0].quantity",
		"items.12.product_id":  "items[12].product_id",
		"payments.1":           "payments[1]",
		"items.0.nested.3.qty": "items[0].nested[3].qty",
	}
	for in, want := range tests {
		if got := apiFieldPath(in); got != want {
			t.Errorf("apiFieldPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRecoverPanic(t *testing.T) {
	t.Run("panic before response: 500 JSON and stack in log", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, nil))
		h := recoverPanic(logger)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("boom")
		}))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"internal_error"`) {
			t.Fatalf("got %d %s, want 500 internal_error", rec.Code, rec.Body)
		}
		if !strings.Contains(logs.String(), `"stack"`) || !strings.Contains(logs.String(), "boom") {
			t.Errorf("log must contain panic value and stack, got %s", logs.String())
		}
	})

	t.Run("panic after response started: connection is aborted", func(t *testing.T) {
		h := recoverPanic(slog.New(slog.DiscardHandler))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"partial":`))
			panic("boom")
		}))

		rec := httptest.NewRecorder()
		defer func() {
			if v := recover(); v != http.ErrAbortHandler {
				t.Fatalf("want re-panic with http.ErrAbortHandler, got %v", v)
			}
			if rec.Code != http.StatusOK {
				t.Errorf("status must not be rewritten after it was sent, got %d", rec.Code)
			}
		}()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	})
}

func TestWriteErrorLogLevel(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		cancelReq bool
		wantLevel string
	}{
		{"unexpected error", errors.New("db is down"), false, "ERROR"},
		{"client went away", fmt.Errorf("load: %w", context.Canceled), true, "WARN"},
		// context.Canceled не от клиента (запрос жив) — это сбой сервиса.
		{"internal cancellation", fmt.Errorf("load: %w", context.Canceled), false, "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := &handler{logger: slog.New(slog.NewJSONHandler(&logs, nil))}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelReq {
				cancel()
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			h.writeError(rec, req, tt.err)

			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500", rec.Code)
			}
			if !strings.Contains(logs.String(), `"level":"`+tt.wantLevel+`"`) {
				t.Errorf("want level %s, got log %s", tt.wantLevel, logs.String())
			}
		})
	}
}
