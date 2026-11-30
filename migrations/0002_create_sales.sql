-- Продажи (чеки), строки продаж и оплаты.

CREATE TABLE sales (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    store_id      BIGINT      NOT NULL REFERENCES stores (id),
    cashier_id    TEXT        NOT NULL,
    status        TEXT        NOT NULL,
    subtotal_uzs  BIGINT      NOT NULL,
    discount_uzs  BIGINT      NOT NULL DEFAULT 0,
    total_uzs     BIGINT      NOT NULL,
    vat_uzs       BIGINT      NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    paid_at       TIMESTAMPTZ,
    cancelled_at  TIMESTAMPTZ,
    CONSTRAINT sales_status_check CHECK (status IN ('pending', 'paid', 'cancelled')),
    CONSTRAINT sales_amounts_check CHECK (
        subtotal_uzs > 0
        AND discount_uzs >= 0
        AND discount_uzs < subtotal_uzs
        AND total_uzs = subtotal_uzs - discount_uzs
        AND vat_uzs >= 0
    ),
    CONSTRAINT sales_paid_at_check CHECK ((status = 'paid') = (paid_at IS NOT NULL)),
    CONSTRAINT sales_cancelled_at_check CHECK ((status = 'cancelled') = (cancelled_at IS NOT NULL))
);

CREATE INDEX sales_store_id_created_at_idx ON sales (store_id, created_at DESC);

CREATE TABLE sale_items (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sale_id         UUID    NOT NULL REFERENCES sales (id) ON DELETE CASCADE,
    product_id      BIGINT  NOT NULL REFERENCES products (id),
    sku             TEXT    NOT NULL,
    name            TEXT    NOT NULL,
    unit_price_uzs  BIGINT  NOT NULL,
    quantity        INTEGER NOT NULL,
    line_total_uzs  BIGINT  NOT NULL,
    CONSTRAINT sale_items_sale_product_uniq UNIQUE (sale_id, product_id),
    CONSTRAINT sale_items_amounts_check CHECK (
        unit_price_uzs > 0
        AND quantity > 0
        AND line_total_uzs = unit_price_uzs * quantity
    )
);

-- Одна продажа — одна оплата на полную сумму (ограничение текущей версии сервиса).
CREATE TABLE payments (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    sale_id     UUID        NOT NULL REFERENCES sales (id),
    method      TEXT        NOT NULL,
    amount_uzs  BIGINT      NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payments_sale_id_uniq UNIQUE (sale_id),
    CONSTRAINT payments_method_check CHECK (method IN ('cash', 'card')),
    CONSTRAINT payments_amount_positive CHECK (amount_uzs > 0)
);
