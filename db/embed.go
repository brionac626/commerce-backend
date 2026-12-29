package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/commerce_core/*.sql
var commerceCoreMigrations embed.FS

//go:embed migrations/payment_mock/*.sql
var paymentMockMigrations embed.FS

// MigrateCommerceCore runs all pending goose migrations for the commerce_core database.
func MigrateCommerceCore(ctx context.Context, pool *pgxpool.Pool) error {
	sub, err := fs.Sub(commerceCoreMigrations, "migrations/commerce_core")
	if err != nil {
		return fmt.Errorf("sub commerce_core migrations: %w", err)
	}
	return runMigrations(ctx, pool, sub)
}

// MigratePaymentMock runs all pending goose migrations for the payment_mock database.
func MigratePaymentMock(ctx context.Context, pool *pgxpool.Pool) error {
	sub, err := fs.Sub(paymentMockMigrations, "migrations/payment_mock")
	if err != nil {
		return fmt.Errorf("sub payment_mock migrations: %w", err)
	}
	return runMigrations(ctx, pool, sub)
}

func runMigrations(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys)
	if err != nil {
		return fmt.Errorf("create goose provider: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("run goose migrations: %w", err)
	}
	return nil
}
