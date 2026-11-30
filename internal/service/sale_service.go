package service

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"example.com/retail-checkout-service/internal/domain"
)

const maxCashierIDLength = 64

// SaleService — бизнес-логика продаж: создание чека, оплата, отмена.
type SaleService struct {
	tx       Transactor
	stores   StoreRepository
	products ProductRepository
	stock    StockRepository
	sales    SaleRepository
	payments PaymentRepository
	logger   *slog.Logger
	now      func() time.Time
}

// SaleDeps — зависимости SaleService. Clock и Logger опциональны.
type SaleDeps struct {
	Tx       Transactor
	Stores   StoreRepository
	Products ProductRepository
	Stock    StockRepository
	Sales    SaleRepository
	Payments PaymentRepository
	Logger   *slog.Logger
	Clock    func() time.Time
}

func NewSaleService(d SaleDeps) *SaleService {
	s := &SaleService{
		tx:       d.Tx,
		stores:   d.Stores,
		products: d.Products,
		stock:    d.Stock,
		sales:    d.Sales,
		payments: d.Payments,
		logger:   d.Logger,
		now:      d.Clock,
	}
	if s.logger == nil {
		s.logger = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = func() time.Time { return time.Now().UTC() }
	}
	return s
}

// CreateSaleInput — данные для создания продажи.
type CreateSaleInput struct {
	StoreID     int64
	CashierID   string
	Items       []CreateSaleItemInput
	DiscountUZS int64
}

type CreateSaleItemInput struct {
	ProductID int64
	Quantity  int
}

func (in CreateSaleInput) validate() error {
	if in.StoreID <= 0 {
		return domain.NewValidationError("store_id", "must be positive")
	}
	cashier := strings.TrimSpace(in.CashierID)
	if cashier == "" {
		return domain.NewValidationError("cashier_id", "is required")
	}
	if len(cashier) > maxCashierIDLength {
		return domain.NewValidationError("cashier_id", fmt.Sprintf("must be at most %d characters", maxCashierIDLength))
	}
	if len(in.Items) == 0 {
		return domain.NewValidationError("items", "must contain at least one item")
	}
	if len(in.Items) > domain.MaxItemsPerSale {
		return domain.NewValidationError("items", fmt.Sprintf("must contain at most %d items", domain.MaxItemsPerSale))
	}
	seen := make(map[int64]struct{}, len(in.Items))
	for i, it := range in.Items {
		if it.ProductID <= 0 {
			return domain.NewValidationError(fmt.Sprintf("items[%d].product_id", i), "must be positive")
		}
		if it.Quantity <= 0 || it.Quantity > domain.MaxQuantityPerLine {
			return domain.NewValidationError(fmt.Sprintf("items[%d].quantity", i),
				fmt.Sprintf("must be between 1 and %d", domain.MaxQuantityPerLine))
		}
		if _, dup := seen[it.ProductID]; dup {
			return domain.NewValidationError(fmt.Sprintf("items[%d].product_id", i),
				"duplicate product: merge quantities into a single line")
		}
		seen[it.ProductID] = struct{}{}
	}
	if in.DiscountUZS < 0 {
		return domain.NewValidationError("discount_uzs", "must not be negative")
	}
	return nil
}

// Create создаёт продажу в статусе pending.
//
// Остатки на этом шаге только проверяются, но не резервируются и не списываются:
// списание происходит при оплате (см. Pay). Поэтому между созданием и оплатой
// остаток может закончиться — Pay это корректно обрабатывает.
func (s *SaleService) Create(ctx context.Context, in CreateSaleInput) (domain.Sale, error) {
	if err := in.validate(); err != nil {
		return domain.Sale{}, err
	}

	store, err := s.stores.GetByID(ctx, in.StoreID)
	if err != nil {
		return domain.Sale{}, err
	}
	if !store.IsActive {
		return domain.Sale{}, fmt.Errorf("%w: store_id=%d", domain.ErrStoreInactive, store.ID)
	}

	ids := make([]int64, 0, len(in.Items))
	for _, it := range in.Items {
		ids = append(ids, it.ProductID)
	}
	products, err := s.products.GetByIDs(ctx, ids)
	if err != nil {
		return domain.Sale{}, fmt.Errorf("load products: %w", err)
	}
	available, err := s.stock.GetQuantities(ctx, in.StoreID, ids)
	if err != nil {
		return domain.Sale{}, fmt.Errorf("load stock: %w", err)
	}

	items := make([]domain.SaleItem, 0, len(in.Items))
	for _, it := range in.Items {
		p, ok := products[it.ProductID]
		if !ok {
			return domain.Sale{}, fmt.Errorf("%w: product_id=%d", domain.ErrProductNotFound, it.ProductID)
		}
		if !p.IsActive {
			return domain.Sale{}, fmt.Errorf("%w: product_id=%d", domain.ErrProductInactive, p.ID)
		}
		if qty := available[p.ID]; qty < it.Quantity {
			return domain.Sale{}, &domain.InsufficientStockError{ProductID: p.ID, Requested: it.Quantity, Available: qty}
		}
		lineTotal, err := domain.LineTotal(p.PriceUZS, it.Quantity)
		if err != nil {
			return domain.Sale{}, err
		}
		items = append(items, domain.SaleItem{
			ProductID:    p.ID,
			SKU:          p.SKU,
			Name:         p.Name,
			UnitPriceUZS: p.PriceUZS,
			Quantity:     it.Quantity,
			LineTotalUZS: lineTotal,
		})
	}

	totals, err := domain.CalculateTotals(items, in.DiscountUZS)
	if err != nil {
		return domain.Sale{}, err
	}

	sale := domain.Sale{
		StoreID:     in.StoreID,
		CashierID:   strings.TrimSpace(in.CashierID),
		Status:      domain.SaleStatusPending,
		Items:       items,
		SubtotalUZS: totals.SubtotalUZS,
		DiscountUZS: totals.DiscountUZS,
		TotalUZS:    totals.TotalUZS,
		VATUZS:      totals.VATUZS,
		CreatedAt:   s.now(),
	}

	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		return s.sales.Create(ctx, &sale)
	})
	if err != nil {
		return domain.Sale{}, fmt.Errorf("create sale: %w", err)
	}

	s.logger.InfoContext(ctx, "sale created",
		slog.String("sale_id", sale.ID),
		slog.Int64("store_id", sale.StoreID),
		slog.Int64("total_uzs", sale.TotalUZS),
		slog.Int("items", len(sale.Items)),
	)
	return sale, nil
}

// Get возвращает продажу магазина вместе со строками и оплатой.
func (s *SaleService) Get(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if storeID <= 0 {
		return domain.Sale{}, domain.NewValidationError("store_id", "must be positive")
	}
	if saleID == "" {
		return domain.Sale{}, domain.NewValidationError("sale_id", "is required")
	}
	sale, err := s.sales.GetByID(ctx, storeID, saleID)
	if err != nil {
		return domain.Sale{}, err
	}
	payment, err := s.payments.GetBySaleID(ctx, sale.ID)
	if err != nil {
		return domain.Sale{}, fmt.Errorf("load payment: %w", err)
	}
	sale.Payment = payment
	return sale, nil
}

// PayInput — регистрация оплаты продажи кассиром.
type PayInput struct {
	StoreID   int64
	SaleID    string
	Method    domain.PaymentMethod
	AmountUZS int64
}

func (in PayInput) validate() error {
	if in.StoreID <= 0 {
		return domain.NewValidationError("store_id", "must be positive")
	}
	if in.SaleID == "" {
		return domain.NewValidationError("sale_id", "is required")
	}
	if !in.Method.Valid() {
		return domain.NewValidationError("method", "must be one of: cash, card")
	}
	if in.AmountUZS <= 0 {
		return domain.NewValidationError("amount_uzs", "must be positive")
	}
	return nil
}

// Pay регистрирует полную оплату продажи одним способом и завершает продажу.
//
// В одной транзакции:
//  1. блокирует продажу (SELECT ... FOR UPDATE), чтобы параллельные оплаты
//     одной продажи выполнялись последовательно;
//  2. проверяет статус и сумму;
//  3. списывает остатки (в порядке product_id — защита от взаимоблокировок);
//  4. сохраняет оплату и переводит продажу в статус paid.
//
// Любая ошибка откатывает все изменения.
func (s *SaleService) Pay(ctx context.Context, in PayInput) (domain.Sale, error) {
	if err := in.validate(); err != nil {
		return domain.Sale{}, err
	}

	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		sale, err := s.sales.GetForUpdate(ctx, in.StoreID, in.SaleID)
		if err != nil {
			return err
		}
		if err := sale.CanBePaid(); err != nil {
			return err
		}
		if in.AmountUZS != sale.TotalUZS {
			return fmt.Errorf("%w: expected %d UZS, got %d UZS",
				domain.ErrPaymentAmountMismatch, sale.TotalUZS, in.AmountUZS)
		}

		items := slices.Clone(sale.Items)
		slices.SortFunc(items, func(a, b domain.SaleItem) int { return cmp.Compare(a.ProductID, b.ProductID) })
		for _, it := range items {
			if err := s.stock.Decrease(ctx, sale.StoreID, it.ProductID, it.Quantity); err != nil {
				return fmt.Errorf("decrease stock: %w", err)
			}
		}

		now := s.now()
		payment := domain.Payment{
			SaleID:    sale.ID,
			Method:    in.Method,
			AmountUZS: in.AmountUZS,
			CreatedAt: now,
		}
		if err := s.payments.Create(ctx, &payment); err != nil {
			return fmt.Errorf("create payment: %w", err)
		}
		if err := s.sales.MarkPaid(ctx, sale.ID, now); err != nil {
			return fmt.Errorf("mark sale paid: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.Sale{}, err
	}

	s.logger.InfoContext(ctx, "sale paid",
		slog.String("sale_id", in.SaleID),
		slog.Int64("store_id", in.StoreID),
		slog.String("method", string(in.Method)),
		slog.Int64("amount_uzs", in.AmountUZS),
	)
	return s.Get(ctx, in.StoreID, in.SaleID)
}

// Cancel отменяет неоплаченную продажу. Остатки не меняются, т.к. до оплаты
// они не списывались.
func (s *SaleService) Cancel(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if storeID <= 0 {
		return domain.Sale{}, domain.NewValidationError("store_id", "must be positive")
	}
	if saleID == "" {
		return domain.Sale{}, domain.NewValidationError("sale_id", "is required")
	}

	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		sale, err := s.sales.GetForUpdate(ctx, storeID, saleID)
		if err != nil {
			return err
		}
		if err := sale.CanBeCancelled(); err != nil {
			return err
		}
		return s.sales.MarkCancelled(ctx, sale.ID, s.now())
	})
	if err != nil {
		return domain.Sale{}, err
	}

	s.logger.InfoContext(ctx, "sale cancelled",
		slog.String("sale_id", saleID),
		slog.Int64("store_id", storeID),
	)
	return s.Get(ctx, storeID, saleID)
}
