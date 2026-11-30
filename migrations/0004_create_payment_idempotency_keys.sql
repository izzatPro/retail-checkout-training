-- CHK-142: ключи идемпотентности для POST .../sales/{id}/payments.
--
-- Запись создаётся в одной транзакции с оплатой, т.е. только для успешных
-- попыток. Ключи хранятся не менее 24 часов; очистка — отдельной задачей
-- (индекс по created_at — для неё).

CREATE TABLE payment_idempotency_keys (
    key           TEXT        NOT NULL,
    store_id      BIGINT      NOT NULL REFERENCES stores (id),
    sale_id       UUID        NOT NULL REFERENCES sales (id),
    request_hash  BYTEA       NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT payment_idempotency_keys_pkey PRIMARY KEY (key),
    CONSTRAINT payment_idempotency_keys_key_length CHECK (char_length(key) BETWEEN 8 AND 64)
);

CREATE INDEX payment_idempotency_keys_created_at_idx ON payment_idempotency_keys (created_at);
