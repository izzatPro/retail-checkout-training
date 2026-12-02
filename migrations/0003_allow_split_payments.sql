-- CHK-142: смешанная оплата. У продажи может быть несколько частей оплаты
-- (например, наличные + карта); каждая часть — отдельная строка payments.
--
-- Совместимость с предыдущей версией сервиса (rolling deploy):
--   * её INSERT без part_no получит part_no = 0;
--   * от повторной оплаты её защищают SELECT ... FOR UPDATE и проверка статуса
--     продажи, а не снимаемое ограничение payments_sale_id_uniq.
-- Уже сохранённые оплаты получают part_no = 0; новое ограничение на них
-- не нарушается, т.к. раньше у продажи была не более чем одна оплата.

ALTER TABLE payments ADD COLUMN part_no SMALLINT NOT NULL DEFAULT 0;

ALTER TABLE payments ADD CONSTRAINT payments_part_no_check CHECK (part_no >= 0);

-- Защита от двойной оплаты на уровне БД: две конкурентные оплаты одной
-- продажи обе вставляют part_no = 0, вторая получит unique violation.
ALTER TABLE payments ADD CONSTRAINT payments_sale_id_part_no_uniq UNIQUE (sale_id, part_no);

ALTER TABLE payments DROP CONSTRAINT payments_sale_id_uniq;
