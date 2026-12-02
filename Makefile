POSTGRES_PORT ?= 5432
DATABASE_URL ?= postgres://checkout:checkout@localhost:$(POSTGRES_PORT)/checkout?sslmode=disable
TEST_DATABASE_URL ?= postgres://checkout:checkout@localhost:$(POSTGRES_PORT)/checkout_test?sslmode=disable

.PHONY: help run build migrate seed test test-integration test-all fmt fmt-check vet check up down db-up db-reset logs

help: ## Список команд
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-18s %s\n", $$1, $$2}'

run: ## Запустить сервис локально (нужен make db-up)
	DATABASE_URL="$(DATABASE_URL)" go run ./cmd/server

build: ## Собрать бинарник в bin/
	go build -o bin/server ./cmd/server
	go build -o bin/migrate ./cmd/migrate

migrate: ## Применить миграции к локальной БД
	DATABASE_URL="$(DATABASE_URL)" go run ./cmd/migrate

seed: ## Загрузить демо-данные (магазины, товары, остатки)
	docker compose exec -T postgres psql -U checkout -d checkout -v ON_ERROR_STOP=1 < scripts/seed_demo.sql

test: ## Unit-тесты (без БД)
	go test -race -count=1 ./...

test-integration: ## Интеграционные тесты с PostgreSQL (нужен make db-up)
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -race -count=1 -tags=integration ./internal/repository/postgres/... ./internal/migrate/...

test-all: test test-integration ## Все тесты

fmt: ## Отформатировать код
	gofmt -w .

fmt-check: ## Проверить форматирование
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "not formatted:"; echo "$$out"; exit 1; fi

vet: ## go vet (включая интеграционные тесты)
	go vet ./...
	go vet -tags=integration ./...

check: fmt-check vet test ## Всё, что нужно перед коммитом

up: ## Поднять postgres + app в Docker (ждёт готовности)
	docker compose up -d --build --wait

down: ## Остановить контейнеры
	docker compose down

db-up: ## Поднять только PostgreSQL
	docker compose up -d --wait postgres

db-reset: ## Удалить контейнеры и данные PostgreSQL
	docker compose down -v

logs: ## Логи приложения
	docker compose logs -f app
