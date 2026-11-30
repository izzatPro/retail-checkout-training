package domain

import "time"

// Store — торговая точка (магазин) сети. Все операции продаж и остатков
// привязаны к конкретному магазину.
type Store struct {
	ID        int64
	Code      string // внутренний код точки, например "TAS-CHL-01"
	Name      string
	City      string
	Address   string
	IsActive  bool // неактивный магазин не может создавать новые продажи
	CreatedAt time.Time
}

// Product — позиция единого каталога сети. Цена каталожная и единая для всех
// магазинов, указывается в целых сумах (UZS), НДС включён в цену.
type Product struct {
	ID        int64
	SKU       string
	Barcode   string // EAN-13, может быть пустым
	Name      string
	Unit      string // единица измерения: "pcs"
	PriceUZS  int64
	IsActive  bool // снятый с продажи товар нельзя добавить в новую продажу
	CreatedAt time.Time
	UpdatedAt time.Time
}

// StockItem — остаток товара в конкретном магазине.
type StockItem struct {
	StoreID   int64
	Product   Product
	Quantity  int
	UpdatedAt time.Time
}
