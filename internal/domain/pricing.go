package domain

const (
	// VATRatePercent — ставка НДС в Узбекистане. Цены каталога указаны с НДС.
	VATRatePercent = 12

	// MaxItemsPerSale — максимальное количество строк в одном чеке.
	MaxItemsPerSale = 100

	// MaxQuantityPerLine — защитный лимит количества в одной строке.
	MaxQuantityPerLine = 10_000

	// MaxSaleTotalUZS — защитный лимит суммы чека (10 млрд сум).
	// Защищает от опечаток кассира и от переполнения int64 при расчётах.
	MaxSaleTotalUZS int64 = 10_000_000_000
)

// Totals — итоговые суммы чека в целых сумах.
type Totals struct {
	SubtotalUZS int64
	DiscountUZS int64
	TotalUZS    int64
	VATUZS      int64
}

// LineTotal считает стоимость строки чека с защитой от переполнения.
func LineTotal(unitPriceUZS int64, quantity int) (int64, error) {
	if unitPriceUZS <= 0 {
		return 0, NewValidationError("unit_price_uzs", "must be positive")
	}
	if quantity <= 0 {
		return 0, NewValidationError("quantity", "must be positive")
	}
	if unitPriceUZS > MaxSaleTotalUZS/int64(quantity) {
		return 0, NewValidationError("items", "sale total exceeds the allowed limit")
	}
	return unitPriceUZS * int64(quantity), nil
}

// CalculateTotals считает итоги чека по уже рассчитанным строкам и скидке на чек.
//
// Правила:
//   - скидка не может быть отрицательной;
//   - скидка строго меньше суммы строк (чек на 0 сум не допускается);
//   - НДС включён в цену и считается от итоговой суммы.
func CalculateTotals(items []SaleItem, discountUZS int64) (Totals, error) {
	if len(items) == 0 {
		return Totals{}, NewValidationError("items", "must contain at least one item")
	}
	if discountUZS < 0 {
		return Totals{}, NewValidationError("discount_uzs", "must not be negative")
	}

	var subtotal int64
	for _, it := range items {
		if it.LineTotalUZS <= 0 {
			return Totals{}, NewValidationError("items", "line total must be positive")
		}
		if subtotal > MaxSaleTotalUZS-it.LineTotalUZS {
			return Totals{}, NewValidationError("items", "sale total exceeds the allowed limit")
		}
		subtotal += it.LineTotalUZS
	}

	if discountUZS >= subtotal {
		return Totals{}, NewValidationError("discount_uzs", "must be less than the sale subtotal")
	}

	total := subtotal - discountUZS
	return Totals{
		SubtotalUZS: subtotal,
		DiscountUZS: discountUZS,
		TotalUZS:    total,
		VATUZS:      IncludedVAT(total),
	}, nil
}

// IncludedVAT выделяет НДС, уже включённый в сумму:
// VAT = total * 12 / 112, округление до целого сума по правилу half-up.
func IncludedVAT(totalUZS int64) int64 {
	if totalUZS <= 0 {
		return 0
	}
	const divisor = 100 + VATRatePercent
	return (totalUZS*VATRatePercent + divisor/2) / divisor
}
