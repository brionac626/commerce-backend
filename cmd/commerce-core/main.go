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
	"github.com/brionac626/commerce-backend/internal/app"
	"github.com/brionac626/commerce-backend/internal/config"
	"github.com/brionac626/commerce-backend/internal/platform"
)

func main() {
	logger := platform.NewLogger("commerce-core")

	cfg, err := config.LoadCoreConfig()
	if err != nil {
		logger.Error("failed to load core config", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := platform.NewPostgresPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect postgres", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	if err := db.MigrateCommerceCore(ctx, pool); err != nil {
		logger.Error("failed to migrate commerce_core db", "error", err)
		os.Exit(1)
	}

	redisClient, err := platform.NewRedisClient(ctx, cfg.RedisURL)
	if err != nil {
		logger.Error("failed to connect redis", "error", err)
		os.Exit(1)
	}
	defer func() { _ = redisClient.Close() }()

	storage, err := app.NewDefaultMinioStorage(ctx, cfg)
	if err != nil {
		logger.Error("failed to initialize MinIO storage", "error", err)
		os.Exit(1)
	}

	coreSrv := app.BuildCoreServer(cfg, pool, redisClient, storage, nil, logger)

	go coreSrv.OutboxWorker.Run(ctx)
	go coreSrv.ExpiryWorker.Run(ctx)

	addr := ":" + cfg.Port
	go func() {
		logger.Info("starting commerce-core", "addr", addr, "brand", cfg.Brand.Name, "currency", cfg.Brand.DefaultCurrency)
		if err := coreSrv.Echo.Start(addr); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("commerce-core server error", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := coreSrv.Echo.Shutdown(shutdownCtx); err != nil {
		logger.Error("commerce-core graceful shutdown failed", "error", err)
	}
	logger.Info("commerce-core stopped")
}
