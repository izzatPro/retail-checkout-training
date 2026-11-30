// Command migrate применяет SQL-миграции и завершается.
// Полезно, когда MIGRATE_ON_START=false (например, миграции выполняются отдельным job).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"example.com/retail-checkout-service/internal/migrate"
	"example.com/retail-checkout-service/internal/repository/postgres"
	"example.com/retail-checkout-service/migrations"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL is required")
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := migrate.Up(ctx, pool, migrations.FS, logger); err != nil {
		pool.Close()
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
	logger.Info("migrations are up to date")
}
