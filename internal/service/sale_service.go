package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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
	idem     IdempotencyRepository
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
	// Idempotency нужен для PayParts (ключи Idempotency-Key).
	Idempotency IdempotencyRepository
	Logger      *slog.Logger
	Clock       func() time.Time
}

func NewSaleService(d SaleDeps) *SaleService {
	s := &SaleService{
		tx:       d.Tx,
		stores:   d.Stores,
		products: d.Products,
		stock:    d.Stock,
		sales:    d.Sales,
		payments: d.Payments,
		idem:     d.Idempotency,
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
	if utf8.RuneCountInString(cashier) > maxCashierIDLength {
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

// Get возвращает продажу магазина вместе со строками и всеми частями оплаты.
func (s *SaleService) Get(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if err := domain.ValidateSaleRef(storeID, saleID); err != nil {
		return domain.Sale{}, err
	}
	return s.load(ctx, storeID, saleID)
}

// load читает продажу магазина и её оплату.
//
// Оплаты читаются, только если продажа уже в статусе paid: части оплаты
// сохраняются в одной транзакции со сменой статуса (см. settle), поэтому
// у pending/cancelled продажи их нет. Это защищает от несогласованного
// ответа «pending, но с оплатами», если оплата закоммитилась между двумя
// запросами (read skew в READ COMMITTED), и экономит запрос.
//
// Внутри Transactor.WithinTx читает в той же транзакции.
func (s *SaleService) load(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	sale, err := s.sales.GetByID(ctx, storeID, saleID)
	if err != nil {
		return domain.Sale{}, err
	}
	sale.Payments = []domain.Payment{}
	if sale.Status == domain.SaleStatusPaid {
		sale.Payments, err = s.payments.ListBySaleID(ctx, storeID, sale.ID)
		if err != nil {
			return domain.Sale{}, fmt.Errorf("load payments: %w", err)
		}
	}
	// Deprecated-поле Payment заполняется, только если оплата состоит из одной части.
	if len(sale.Payments) == 1 {
		p := sale.Payments[0]
		sale.Payment = &p
	}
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
	if err := domain.ValidateSaleRef(in.StoreID, in.SaleID); err != nil {
		return err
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
//  2. проверяет статус и сумму, списывает остатки, сохраняет оплату
//     и переводит продажу в статус paid (см. settle);
//  3. читает итоговое состояние продажи для ответа.
//
// Ответ собирается до коммита: если после успешной оплаты не удалось бы
// прочитать продажу, клиент получил бы 500 при уже проведённой оплате.
// Любая ошибка откатывает все изменения.
func (s *SaleService) Pay(ctx context.Context, in PayInput) (domain.Sale, error) {
	if err := in.validate(); err != nil {
		return domain.Sale{}, err
	}

	var result domain.Sale
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		sale, err := s.sales.GetForUpdate(ctx, in.StoreID, in.SaleID)
		if err != nil {
			return err
		}
		if err := s.settle(ctx, sale, []domain.Payment{{Method: in.Method, AmountUZS: in.AmountUZS}}); err != nil {
			return err
		}
		result, err = s.load(ctx, in.StoreID, in.SaleID)
		return err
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
	return result, nil
}

// PaymentPartInput — одна часть оплаты: способ и сумма.
type PaymentPartInput struct {
	Method    domain.PaymentMethod
	AmountUZS int64
}

// PayPartsInput — регистрация оплаты продажи, состоящей из одной или
// нескольких частей (например, наличные + карта), с ключом идемпотентности.
type PayPartsInput struct {
	StoreID        int64
	SaleID         string
	IdempotencyKey string
	Parts          []PaymentPartInput
}

func (in PayPartsInput) validate() error {
	if err := domain.ValidateSaleRef(in.StoreID, in.SaleID); err != nil {
		return err
	}
	if in.IdempotencyKey == "" {
		return domain.NewValidationError("Idempotency-Key", "header is required")
	}
	if n := utf8.RuneCountInString(in.IdempotencyKey); n < domain.MinIdempotencyKeyLength || n > domain.MaxIdempotencyKeyLength {
		return domain.NewValidationError("Idempotency-Key", fmt.Sprintf("must be between %d and %d characters",
			domain.MinIdempotencyKeyLength, domain.MaxIdempotencyKeyLength))
	}
	if len(in.Parts) == 0 || len(in.Parts) > domain.MaxPaymentParts {
		return domain.NewValidationError("payments", fmt.Sprintf("must contain from 1 to %d parts", domain.MaxPaymentParts))
	}
	seen := make(map[domain.PaymentMethod]struct{}, len(in.Parts))
	for i, p := range in.Parts {
		if !p.Method.Valid() {
			return domain.NewValidationError(fmt.Sprintf("payments[%d].method", i), "must be one of: cash, card")
		}
		if _, dup := seen[p.Method]; dup {
			return domain.NewValidationError(fmt.Sprintf("payments[%d].method", i), "each payment method may be used only once")
		}
		seen[p.Method] = struct{}{}
		if p.AmountUZS <= 0 {
			return domain.NewValidationError(fmt.Sprintf("payments[%d].amount_uzs", i), "must be positive")
		}
	}
	return nil
}

// payments превращает части запроса в несохранённые части оплаты.
func (in PayPartsInput) payments() []domain.Payment {
	parts := make([]domain.Payment, 0, len(in.Parts))
	for _, p := range in.Parts {
		parts = append(parts, domain.Payment{Method: p.Method, AmountUZS: p.AmountUZS})
	}
	return parts
}

// PayParts регистрирует оплату продажи одной или несколькими частями
// (смешанная оплата) и завершает продажу.
//
// В одной транзакции:
//  1. блокирует продажу (SELECT ... FOR UPDATE) — оплаты одной продажи,
//     в том числе через Pay, выполняются последовательно;
//  2. если ключ идемпотентности уже сохранён: тот же магазин, продажа и тело —
//     повтор, возвращается текущее состояние продажи без изменений;
//     иначе — domain.ErrIdempotencyKeyConflict;
//  3. сохраняет ключ (конкурентная транзакция с тем же ключом ждёт здесь);
//  4. проверяет статус и сумму, списывает остатки, сохраняет все части
//     и переводит продажу в paid (см. settle);
//  5. читает итоговое состояние продажи для ответа (см. Pay).
//
// Любая ошибка откатывает все изменения, включая ключ: неудачная попытка
// не резервирует ключ, и исправленный повтор обрабатывается как новый запрос.
func (s *SaleService) PayParts(ctx context.Context, in PayPartsInput) (domain.Sale, error) {
	if err := in.validate(); err != nil {
		return domain.Sale{}, err
	}
	parts := in.payments()
	hash := domain.PaymentRequestHash(parts)

	var (
		result   domain.Sale
		replayed bool
	)
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		sale, err := s.sales.GetForUpdate(ctx, in.StoreID, in.SaleID)
		if err != nil {
			return err
		}

		// Ключ проверяется до статуса продажи: повтор успешного запроса
		// должен получить тот же результат, а не sale_already_paid.
		rec, err := s.idem.Get(ctx, in.IdempotencyKey)
		if err != nil {
			return fmt.Errorf("load idempotency key: %w", err)
		}
		if rec != nil {
			if !rec.Matches(sale.StoreID, sale.ID, hash) {
				return errIdempotencyKeyReused
			}
			replayed = true
		} else {
			err = s.idem.Create(ctx, &domain.IdempotencyRecord{
				Key:         in.IdempotencyKey,
				StoreID:     sale.StoreID,
				SaleID:      sale.ID,
				RequestHash: hash,
				CreatedAt:   s.now(),
			})
			if errors.Is(err, domain.ErrIdempotencyKeyConflict) {
				return errIdempotencyKeyReused
			}
			if err != nil {
				return fmt.Errorf("save idempotency key: %w", err)
			}
			if err := s.settle(ctx, sale, parts); err != nil {
				return err
			}
		}

		result, err = s.load(ctx, in.StoreID, in.SaleID)
		return err
	})
	if err != nil {
		return domain.Sale{}, err
	}

	if replayed {
		s.logger.InfoContext(ctx, "sale payment replayed",
			slog.String("sale_id", in.SaleID),
			slog.Int64("store_id", in.StoreID),
		)
	} else {
		methods := make([]string, 0, len(in.Parts))
		for _, p := range in.Parts {
			methods = append(methods, string(p.Method))
		}
		s.logger.InfoContext(ctx, "sale paid",
			slog.String("sale_id", in.SaleID),
			slog.Int64("store_id", in.StoreID),
			slog.Int("parts", len(in.Parts)),
			slog.String("methods", strings.Join(methods, ",")),
		)
	}
	return result, nil
}

var errIdempotencyKeyReused = fmt.Errorf("%w: Idempotency-Key was already used for a different request",
	domain.ErrIdempotencyKeyConflict)

// settle — общий шаг оплаты для Pay и PayParts. Вызывается только внутри
// Transactor.WithinTx, когда продажа уже заблокирована через GetForUpdate.
//
// Проверяет статус и точное совпадение суммы частей с итогом, списывает
// остатки (в порядке product_id — защита от взаимоблокировок), сохраняет
// части оплаты в порядке parts и переводит продажу в статус paid.
func (s *SaleService) settle(ctx context.Context, sale domain.Sale, parts []domain.Payment) error {
	if err := sale.CanBePaid(); err != nil {
		return err
	}
	if err := domain.CheckPaidAmount(sale.TotalUZS, parts); err != nil {
		return err
	}

	items := slices.Clone(sale.Items)
	slices.SortFunc(items, func(a, b domain.SaleItem) int { return cmp.Compare(a.ProductID, b.ProductID) })
	for _, it := range items {
		if err := s.stock.Decrease(ctx, sale.StoreID, it.ProductID, it.Quantity); err != nil {
			return fmt.Errorf("decrease stock: %w", err)
		}
	}

	now := s.now()
	for i := range parts {
		p := &parts[i]
		p.SaleID = sale.ID
		p.PartNo = i
		p.CreatedAt = now
		if err := s.payments.Create(ctx, p); err != nil {
			return fmt.Errorf("create payment: %w", err)
		}
	}
	if err := s.sales.MarkPaid(ctx, sale.StoreID, sale.ID, now); err != nil {
		return fmt.Errorf("mark sale paid: %w", err)
	}
	return nil
}

// Cancel отменяет неоплаченную продажу. Остатки не меняются, т.к. до оплаты
// они не списывались. Ответ, как и в Pay, собирается внутри транзакции.
func (s *SaleService) Cancel(ctx context.Context, storeID int64, saleID string) (domain.Sale, error) {
	if err := domain.ValidateSaleRef(storeID, saleID); err != nil {
		return domain.Sale{}, err
	}

	var result domain.Sale
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		sale, err := s.sales.GetForUpdate(ctx, storeID, saleID)
		if err != nil {
			return err
		}
		if err := sale.CanBeCancelled(); err != nil {
			return err
		}
		if err := s.sales.MarkCancelled(ctx, storeID, sale.ID, s.now()); err != nil {
			return fmt.Errorf("mark sale cancelled: %w", err)
		}
		result, err = s.load(ctx, storeID, saleID)
		return err
	})
	if err != nil {
		return domain.Sale{}, err
	}

	s.logger.InfoContext(ctx, "sale cancelled",
		slog.String("sale_id", saleID),
		slog.Int64("store_id", storeID),
	)
	return result, nil
}
