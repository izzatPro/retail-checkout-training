// Command migrate применяет SQL-миграции и завершается.
// Полезно, когда MIGRATE_ON_START=false (например, миграции выполняются отдельным job).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"example.com/retail-checkout-service/internal/config"
	"example.com/retail-checkout-service/internal/migrate"
	"example.com/retail-checkout-service/internal/repository/postgres"
	"example.com/retail-checkout-service/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// run вынесен из main, чтобы отложенные вызовы (закрытие пула, снятие
// обработчика сигналов) выполнялись и при ошибке: os.Exit их пропускает.
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	// SIGTERM от оркестратора отменяет контекст: текущая миграция
	// откатится, advisory lock освободится вместе с соединением.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()

	if err := migrate.Up(ctx, pool, migrations.FS, logger); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	logger.Info("migrations are up to date")
	return nil
}
