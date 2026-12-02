# retail-checkout-service

Сервис кассовых операций для сети розничных магазинов: каталог, остатки по магазинам,
продажи (чеки) и регистрация оплаты кассиром. Валюта — узбекский сум (UZS), НДС 12% включён в цены.

> Учебный проект. Это самостоятельная реализация, не связанная с кодом или API какой-либо компании.

## Что умеет сервис

| Возможность | Описание |
|---|---|
| Магазины | Справочник торговых точек; неактивный магазин не может продавать |
| Каталог | Единый каталог товаров с ценой в целых сумах |
| Остатки | Количество каждого товара в каждом магазине |
| Продажа | Создание чека: проверка товаров и остатков, расчёт суммы, скидки, НДС |
| Оплата | Полная оплата одним способом (`cash` или `card`) или **смешанная** — частями разными способами (например, наличные + карта); списание остатков |
| Отмена | Отмена неоплаченной продажи |

Оплата — это запись о том, что кассир принял деньги (наличные или оплату на POS-терминале).
Сервис **не** взаимодействует с банками и эквайрингом.

## Основные бизнес-процессы

```
 Кассир                          Сервис
   │  POST /stores/1/sales         │  проверить магазин, товары, остатки
   │──────────────────────────────▶│  зафиксировать цены, посчитать итог
   │◀──────── 201 status=pending ──│  (остатки НЕ списываются)
   │                               │
   │  POST /stores/1/sales/{id}/payment
   │──────────────────────────────▶│  в одной транзакции:
   │                               │   lock продажи → проверить статус и сумму
   │                               │   → списать остатки → сохранить оплату → paid
   │◀──────────── 200 status=paid ─│
```

Статусы продажи: `pending → paid` или `pending → cancelled`. Оба конечных статуса терминальные.

Ключевые правила:
- все суммы — целые числа в сумах (`int64`, никаких `float`);
- сумма оплаты должна **точно** совпадать с `total_uzs`;
- сумма частей смешанной оплаты тоже должна **точно** совпадать с `total_uzs` (частичная оплата и сдача не поддерживаются);
- повторная оплата оплаченной продажи → `409 sale_already_paid`;
- повтор запроса `.../payments` с тем же `Idempotency-Key` не создаёт вторую оплату;
- продажа видна и доступна только в «своём» магазине (чужой `store_id` → `404`);
- остаток не может уйти в минус, даже при одновременных продажах на разных кассах.

## Архитектура

Классическая слоистая архитектура, зависимости направлены внутрь:

```
cmd/server ──▶ httpapi ──▶ service ──▶ domain
                              │
                              ▼ (интерфейсы в service/ports.go)
                 repository/postgres, repository/memory
```

- **domain** — модели, бизнес-ошибки, расчёт сумм и НДС, переходы статусов. Без зависимостей.
- **service** — сценарии (use cases): создать продажу, оплатить, отменить. Управляет транзакциями.
- **httpapi** — маршруты, DTO, валидация формата запросов, маппинг ошибок в HTTP-коды.
- **repository/postgres** — SQL на pgx/v5. Транзакция передаётся через `context`.
- **repository/memory** — in-memory реализация для unit-тестов.

## Структура проекта

```
cmd/
  server/            точка входа HTTP-сервиса
  migrate/           отдельный запуск миграций
internal/
  config/            конфигурация из env
  domain/            модели и бизнес-правила
  service/           бизнес-логика + интерфейсы репозиториев (ports.go)
  httpapi/           REST API
  migrate/           forward-only мигратор
  repository/
    postgres/        реализация на PostgreSQL + интеграционные тесты
    memory/          реализация для unit-тестов
migrations/          SQL-миграции (встраиваются в бинарник)
scripts/seed_demo.sql  демо-данные: 4 магазина, 11 товаров
deploy/postgres/init/  init-скрипты контейнера PostgreSQL
api/requests.http    примеры запросов
```

## Требования

- Go 1.27+
- Docker + Docker Compose
- make

## Быстрый старт

```bash
make up        # PostgreSQL + сервис в Docker, миграции применяются при старте
make seed      # демо-магазины, товары и остатки
curl -s localhost:8080/api/v1/stores
```

Локальный запуск сервиса без Docker (PostgreSQL всё равно в контейнере):

```bash
make db-up     # только PostgreSQL
make run       # go run ./cmd/server
make seed
```

Если порты 5432/8080 заняты: `POSTGRES_PORT=5433 APP_PORT=8081 make up`
(для `make run`/`make test-integration` передайте тот же `POSTGRES_PORT`).

### PostgreSQL

| Параметр | Значение |
|---|---|
| Пользователь / пароль | `checkout` / `checkout` |
| Основная БД | `checkout` |
| БД для интеграционных тестов | `checkout_test` (создаётся init-скриптом) |

Сбросить данные полностью: `make db-reset`.

### Конфигурация

| Переменная | По умолчанию | Описание |
|---|---|---|
| `DATABASE_URL` | — (обязательна) | строка подключения PostgreSQL |
| `HTTP_ADDR` | `:8080` | адрес HTTP-сервера |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `MIGRATE_ON_START` | `true` | применять миграции при старте |
| `SHUTDOWN_TIMEOUT` | `10s` | время на graceful shutdown |

## Тесты

```bash
make test               # unit-тесты (domain, service, httpapi) — без БД
make db-up
make test-integration   # интеграционные тесты против PostgreSQL (build tag integration)
make check              # gofmt + go vet + unit-тесты — перед каждым коммитом
```

## REST API

Базовый путь: `/api/v1`. Все тела запросов и ответов — JSON. Суммы — целые сумы.

| Метод | Путь | Описание |
|---|---|---|
| GET | `/healthz` | проверка живости |
| GET | `/stores` | список магазинов |
| GET | `/stores/{storeID}` | магазин |
| GET | `/stores/{storeID}/stock` | остатки магазина |
| GET | `/products?limit=&offset=` | каталог (limit ≤ 200) |
| GET | `/products/{productID}` | товар |
| POST | `/stores/{storeID}/sales` | создать продажу |
| GET | `/stores/{storeID}/sales/{saleID}` | получить продажу |
| POST | `/stores/{storeID}/sales/{saleID}/payment` | оплатить продажу одним способом |
| POST | `/stores/{storeID}/sales/{saleID}/payments` | оплатить продажу частями (смешанная оплата) |
| POST | `/stores/{storeID}/sales/{saleID}/cancel` | отменить продажу |

### Создать продажу

```bash
curl -s -X POST localhost:8080/api/v1/stores/1/sales \
  -H 'Content-Type: application/json' \
  -d '{
    "cashier_id": "cashier-07",
    "discount_uzs": 0,
    "items": [
      {"product_id": 1, "quantity": 1},
      {"product_id": 2, "quantity": 1},
      {"product_id": 3, "quantity": 1}
    ]
  }'
```

```json
{
  "id": "9a6099af-8633-42ba-958d-f46099dfc1cc",
  "store_id": 1,
  "cashier_id": "cashier-07",
  "status": "pending",
  "items": [
    {"product_id": 1, "sku": "SNK-RUN-42", "name": "Кроссовки беговые, р. 42",
     "unit_price_uzs": 650000, "quantity": 1, "line_total_uzs": 650000}
  ],
  "subtotal_uzs": 850000,
  "discount_uzs": 0,
  "total_uzs": 850000,
  "vat_uzs": 91071,
  "payment": null,
  "payments": [],
  "created_at": "2026-11-30T11:36:34.821Z"
}
```

### Оплатить продажу

```bash
curl -s -X POST localhost:8080/api/v1/stores/1/sales/$SALE_ID/payment \
  -H 'Content-Type: application/json' \
  -d '{"method": "cash", "amount_uzs": 850000}'
```

Ответ — продажа со `status: "paid"`, заполненными `paid_at`, `payment` и `payments` (одна часть).
Контракт эндпоинта не менялся; заголовок `Idempotency-Key` для него не требуется.

### Смешанная оплата (несколько способов)

Покупатель платит за чек на 850 000 сум: 500 000 наличными и 350 000 картой.

```bash
curl -s -X POST localhost:8080/api/v1/stores/1/sales/$SALE_ID/payments \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: $(uuidgen)" \
  -d '{
    "payments": [
      {"method": "cash", "amount_uzs": 500000},
      {"method": "card", "amount_uzs": 350000}
    ]
  }'
```

Ответ `200 OK` — продажа в том же формате, что и `GET`:

```json
{
  "id": "9a6099af-8633-42ba-958d-f46099dfc1cc",
  "status": "paid",
  "total_uzs": 850000,
  "payment": null,
  "payments": [
    {"id": "0c5f…", "method": "cash", "amount_uzs": 500000, "created_at": "2026-11-30T11:40:02.114Z"},
    {"id": "7d21…", "method": "card", "amount_uzs": 350000, "created_at": "2026-11-30T11:40:02.114Z"}
  ],
  "paid_at": "2026-11-30T11:40:02.114Z"
}
```

Правила:

| Правило | Ошибка |
|---|---|
| заголовок `Idempotency-Key` обязателен, 8–64 символа (рекомендуем UUID) | `400 validation_failed`, `field: "Idempotency-Key"` |
| `payments` — от 1 до 2 частей | `400 validation_failed`, `field: "payments"` |
| `method` — `cash` или `card`, каждый способ не более одного раза | `400 validation_failed`, `field: "payments[i].method"` |
| `amount_uzs` — целое положительное число (не дробь, не строка) | `400 validation_failed`, `field: "payments[i].amount_uzs"` |
| сумма частей точно равна `total_uzs` | `422 payment_amount_mismatch` (в сообщении — ожидаемая и полученная сумма) |
| продажа существует в этом магазине и в статусе `pending` | `404 sale_not_found`, `409 sale_already_paid`, `409 sale_cancelled` |

Идемпотентность (кассовое приложение повторяет запрос, если ответ не дошёл):

| Ситуация | Ответ |
|---|---|
| тот же ключ и то же тело, первая попытка успешна | `200`, тот же результат (те же `id` частей), остатки повторно не списываются |
| тот же ключ, другое тело (суммы, способы или их порядок) | `409 idempotency_key_conflict` |
| тот же ключ, другая продажа | `409 idempotency_key_conflict` |
| другой ключ, продажа уже оплачена | `409 sale_already_paid` |
| первая попытка завершилась ошибкой | ключ не сохраняется, повтор обрабатывается как новый запрос |

Ключ хранится не менее 24 часов. Форматирование JSON (пробелы, порядок полей внутри части) на сравнение тел не влияет.

### Части оплаты в ответе продажи

Ответы `GET`, `POST .../payment`, `POST .../payments` и `POST .../cancel` содержат:

- `payments` — все части оплаты в порядке запроса; для неоплаченной продажи — `[]`;
- `payment` — **deprecated**, оставлено для обратной совместимости: заполнено, только если продажа
  оплачена одним способом; при оплате несколькими способами и для неоплаченной продажи — `null`.
  Новым клиентам следует читать `payments`.

### Ошибки

Единый формат:

```json
{"error": {"code": "payment_amount_mismatch", "message": "...", "field": "..."}}
```

| HTTP | code | Когда |
|---|---|---|
| 400 | `validation_failed` | неверный формат запроса; `field` указывает поле |
| 404 | `store_not_found`, `product_not_found`, `sale_not_found` | объект не найден (в т.ч. продажа другого магазина) |
| 409 | `sale_already_paid`, `sale_cancelled`, `insufficient_stock` | конфликт состояния |
| 409 | `idempotency_key_conflict` | `Idempotency-Key` уже использован с другим телом или для другой продажи |
| 422 | `store_inactive`, `product_inactive`, `payment_amount_mismatch` | нарушено бизнес-правило |
| 500 | `internal_error` | неожиданная ошибка (детали — только в логах по `X-Request-ID`) |

Больше примеров — в [`api/requests.http`](api/requests.http).

## Демо-данные

| id | Магазин | Город | Активен |
|---|---|---|---|
| 1 | Модный квартал — Чиланзар | Ташкент | да |
| 2 | Модный квартал — Юнусабад | Ташкент | да |
| 3 | Модный квартал — Регистан | Самарканд | да |
| 4 | Модный квартал — Сергели | Ташкент | нет (ремонт) |

Товары 1–10 активны, товар 11 снят с продажи. Типовой чек для проверки:
кроссовки (650 000) + футболка (115 000) + бейсболка (85 000) = **850 000 сум**.

## Документы команды

- [`CLAUDE.md`](CLAUDE.md) — соглашения проекта (для людей и для Claude Code)
- [`TASKS.md`](TASKS.md) — текущие задачи
- [`BACKLOG.md`](BACKLOG.md) — запланированные задачи
