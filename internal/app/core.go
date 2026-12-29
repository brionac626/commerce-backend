package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"
	"github.com/redis/go-redis/v9"

	"github.com/brionac626/commerce-backend/internal/adapters/paymentmock"
	"github.com/brionac626/commerce-backend/internal/adapters/s3storage"
	"github.com/brionac626/commerce-backend/internal/config"
	"github.com/brionac626/commerce-backend/internal/modules/admin"
	"github.com/brionac626/commerce-backend/internal/modules/auth"
	"github.com/brionac626/commerce-backend/internal/modules/cart"
	"github.com/brionac626/commerce-backend/internal/modules/catalog"
	"github.com/brionac626/commerce-backend/internal/modules/media"
	"github.com/brionac626/commerce-backend/internal/modules/order"
	"github.com/brionac626/commerce-backend/internal/modules/outbox"
	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

// CoreServer wires all commerce-core modules and background workers cleanly.
type CoreServer struct {
	Echo         *echo.Echo
	Auth         *auth.Service
	Catalog      *catalog.Service
	Cart         *cart.Service
	Order        *order.Service
	OutboxWorker *outbox.Worker
	ExpiryWorker *order.ExpiryWorker
}

// BuildCoreServer constructs a wired commerce-core Echo v4 server.
func BuildCoreServer(
	cfg config.CoreConfig,
	pool *pgxpool.Pool,
	redisClient *redis.Client,
	storage ports.StorageProvider,
	payment ports.PaymentProvider,
	logger *slog.Logger,
) *CoreServer {
	if payment == nil {
		payment = paymentmock.NewAdapter(
			cfg.PaymentMockBaseURL,
			cfg.PaymentMockPublicURL,
			cfg.PaymentMerchantAPIKey,
			cfg.PaymentWebhookSecret,
			cfg.WebhookMaxSkew,
		)
	}

	e := platform.NewEchoServer(logger, cfg.CORSAllowedOrigins)

	e.GET("/healthz", func(c echo.Context) error {
		return c.JSON(http.StatusOK, platform.HealthStatus{
			Status:  "ok",
			Service: "commerce-core",
			Version: cfg.ServiceVersion,
		})
	})

	e.GET("/readyz", func(c echo.Context) error {
		ctx, cancel := context.WithTimeout(c.Request().Context(), 2*time.Second)
		defer cancel()

		checks := map[string]string{
			"postgres": "ok",
			"redis":    "ok",
		}
		ready := true
		if err := pool.Ping(ctx); err != nil {
			checks["postgres"] = "error: " + err.Error()
			ready = false
		}
		if err := redisClient.Ping(ctx).Err(); err != nil {
			checks["redis"] = "error: " + err.Error()
			ready = false
		}
		status := platform.HealthStatus{
			Status:  "ok",
			Service: "commerce-core",
			Version: cfg.ServiceVersion,
			Checks:  checks,
		}
		if !ready {
			status.Status = "degraded"
			return c.JSON(http.StatusServiceUnavailable, status)
		}
		return c.JSON(http.StatusOK, status)
	})

	authSvc := auth.NewService(pool, cfg.JWTSecret, cfg.AccessTokenTTL, cfg.RefreshTokenTTL)
	authHandler := auth.NewHandler(authSvc)
	authHandler.RegisterRoutes(e)

	catalogSvc := catalog.NewService(pool)
	catalogHandler := catalog.NewHandler(catalogSvc)
	catalogHandler.RegisterPublicRoutes(e)

	cartSvc := cart.NewService(pool, redisClient, catalogSvc, cfg.Brand.DefaultCurrency)
	cartHandler := cart.NewHandler(cartSvc)
	cartHandler.RegisterRoutes(e, authHandler.RequireAuth())

	orderSvc := order.NewService(pool, catalogSvc, cartSvc, payment, logger, order.Config{
		PaymentTTL:        time.Duration(cfg.Brand.PaymentTTLMinutes) * time.Minute,
		WebhookURL:        cfg.CoreWebhookURL,
		DefaultReturnURL:  cfg.Brand.DefaultReturnURL,
		DefaultCurrency:   cfg.Brand.DefaultCurrency,
		LowStockThreshold: cfg.Brand.LowStockThreshold,
	})
	orderHandler := order.NewHandler(orderSvc)
	orderHandler.RegisterRoutes(e, authHandler.RequireAuth())

	adminGroup := e.Group("/api/v1/admin", authHandler.RequireAdmin())
	catalogHandler.RegisterAdminRoutes(adminGroup)

	if storage != nil {
		mediaHandler := media.NewHandler(storage)
		mediaHandler.RegisterAdminRoutes(adminGroup)
	}

	adminHandler := admin.NewHandler(orderSvc)
	adminHandler.RegisterAdminRoutes(adminGroup)

	outboxWorker := outbox.NewWorker(pool, outbox.NewLogPublisher(logger), logger, cfg.OutboxPollInterval)
	expiryWorker := order.NewExpiryWorker(orderSvc, logger, cfg.ExpirySweepInterval)

	return &CoreServer{
		Echo:         e,
		Auth:         authSvc,
		Catalog:      catalogSvc,
		Cart:         cartSvc,
		Order:        orderSvc,
		OutboxWorker: outboxWorker,
		ExpiryWorker: expiryWorker,
	}
}

// NewDefaultMinioStorage creates and initializes the default MinIO adapter from CoreConfig.
func NewDefaultMinioStorage(ctx context.Context, cfg config.CoreConfig) (*s3storage.MinioAdapter, error) {
	adapter, err := s3storage.NewMinioAdapter(s3storage.Config{
		Endpoint:  cfg.S3Endpoint,
		PublicURL: cfg.S3PublicURL,
		Bucket:    cfg.S3Bucket,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
		UseSSL:    cfg.S3UseSSL,
		Region:    cfg.S3Region,
	})
	if err != nil {
		return nil, err
	}
	if err := adapter.EnsureBucket(ctx); err != nil {
		return nil, err
	}
	return adapter, nil
}
