// Command server запускает HTTP API retail-checkout-service.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/retail-checkout-service/internal/config"
	"example.com/retail-checkout-service/internal/httpapi"
	"example.com/retail-checkout-service/internal/migrate"
	"example.com/retail-checkout-service/internal/repository/postgres"
	"example.com/retail-checkout-service/internal/service"
	"example.com/retail-checkout-service/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if cfg.MigrateOnStart {
		if err := migrate.Up(ctx, pool, migrations.FS, logger); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}

	db := postgres.NewDB(pool)
	stores := postgres.NewStoreRepository(db)
	products := postgres.NewProductRepository(db)
	stock := postgres.NewStockRepository(db)

	catalog := service.NewCatalogService(stores, products, stock)
	sales := service.NewSaleService(service.SaleDeps{
		Tx:          db,
		Stores:      stores,
		Products:    products,
		Stock:       stock,
		Sales:       postgres.NewSaleRepository(db),
		Payments:    postgres.NewPaymentRepository(db),
		Idempotency: postgres.NewIdempotencyRepository(db),
		Logger:      logger,
	})

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewRouter(catalog, sales, logger, httpapi.WithReadinessCheck(pool.Ping)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("http server started", slog.String("addr", cfg.HTTPAddr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	select {
	case err := <-serveErr:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}
	// Возвращаем стандартную обработку сигналов: повторный Ctrl+C / SIGTERM
	// завершит процесс сразу, не дожидаясь окончания graceful shutdown.
	stop()

	logger.Info("shutting down", slog.Duration("timeout", cfg.ShutdownTimeout))
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	logger.Info("server stopped")
	return nil
}
