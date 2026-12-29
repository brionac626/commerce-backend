package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/brionac626/commerce-backend/db"
	"github.com/brionac626/commerce-backend/internal/config"
	paymentmocksvc "github.com/brionac626/commerce-backend/internal/paymentmock"
	"github.com/brionac626/commerce-backend/internal/platform"
)

func main() {
	logger := platform.NewLogger("payment-mock-service")
	cfg := config.LoadPaymentMockConfig()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := platform.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect payment_mock postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := db.MigratePaymentMock(ctx, pool); err != nil {
		logger.Error("failed to migrate payment_mock db", "error", err)
		os.Exit(1)
	}

	svc := paymentmocksvc.NewService(pool, cfg.PublicBaseURL, cfg.WebhookSecret, cfg.RetryDelays, logger)
	e := platform.NewEchoServer(logger, cfg.CORSAllowedOrigins)
	handler := paymentmocksvc.NewHandler(svc, cfg.MerchantAPIKey, cfg.ServiceVersion)
	handler.RegisterRoutes(e)

	addr := ":" + cfg.Port
	go func() {
		logger.Info("starting payment-mock-service", "addr", addr, "public_base_url", cfg.PublicBaseURL)
		if err := e.Start(addr); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("payment-mock-service server error", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.Shutdown(shutdownCtx); err != nil {
		logger.Error("payment-mock-service shutdown error", "error", err)
	}
	svc.Wait()
	logger.Info("payment-mock-service stopped")
}
