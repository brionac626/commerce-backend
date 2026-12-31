package ports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/brionac626/commerce-backend/internal/platform"
)

// CreateSessionInput contains data passed to a PaymentProvider to initiate checkout.
type CreateSessionInput struct {
	OrderID          string
	OrderNumber      string
	Amount           platform.Money
	WebhookURL       string
	ReturnURL        string
	ExpiresInSeconds int
	IdempotencyKey   string
	CustomerName     string
	CustomerPhone    string
	Metadata         map[string]string
}

// CreateSessionOutput holds the external payment session reference and browser redirect URL.
type CreateSessionOutput struct {
	SessionID   string
	CheckoutURL string
}

// RefundInput requests a full refund for a paid payment session.
type RefundInput struct {
	SessionID string
	Amount    platform.Money
	Reason    string
}

// VerifiedWebhookEvent represents a signature-verified payment lifecycle event.
type VerifiedWebhookEvent struct {
	EventID       string
	EventType     string // payment.succeeded | payment.captured | payment.pending_action | payment.authorized | payment.failed | payment.expired | payment.voided | refund.succeeded | refund.failed
	SessionID     string
	OrderID       string
	Amount        platform.Money
	FailureReason string
	OccurredAt    time.Time
}

// PaymentProvider abstracts external payment gateways (mock, ECPay, NewebPay, LINE Pay, Stripe).
type PaymentProvider interface {
	Name() string
	CreateSession(ctx context.Context, input CreateSessionInput) (CreateSessionOutput, error)
	Refund(ctx context.Context, input RefundInput) error
	VerifyAndParseWebhook(rawBody []byte, headers map[string]string) (VerifiedWebhookEvent, error)
}

// PresignUploadInput describes an object upload request.
type PresignUploadInput struct {
	Filename    string
	ContentType string
	ByteSize    int64
}

// PresignUploadOutput returns the presigned PUT URL and resulting public asset URL.
type PresignUploadOutput struct {
	UploadURL        string
	ObjectKey        string
	PublicURL        string
	ExpiresInSeconds int
}

// StorageProvider abstracts object storage backends (MinIO, AWS S3, Cloudflare R2, GCS).
type StorageProvider interface {
	PresignPut(ctx context.Context, input PresignUploadInput) (PresignUploadOutput, error)
}

// EventPublisher delivers domain events from the transactional outbox worker.
type EventPublisher interface {
	Publish(ctx context.Context, eventType string, aggregateID uuid.UUID, payload []byte) error
}

// SkuSnapshot provides read-only SKU metadata to cart and checkout modules without cross-table SQL coupling.
type SkuSnapshot struct {
	ID            uuid.UUID
	ProductID     uuid.UUID
	ProductSlug   string
	ProductTitle  string
	ProductStatus string
	ImageURLs     []string
	SkuCode       string
	Attributes    map[string]string
	Price         platform.Money
	StockQty      int32
	IsActive      bool
}

// LowStockSku represents an active SKU below the brand low-stock threshold.
type LowStockSku struct {
	SkuID        uuid.UUID `json:"skuId"`
	SkuCode      string    `json:"skuCode"`
	ProductTitle string    `json:"productTitle"`
	StockQty     int32     `json:"stockQty"`
}

// CatalogService defines the cross-module boundary exposed by the catalog module.
type CatalogService interface {
	GetSkuSnapshot(ctx context.Context, skuID uuid.UUID) (SkuSnapshot, error)
	LockSkusTx(ctx context.Context, tx pgx.Tx, skuIDs []uuid.UUID) (map[uuid.UUID]SkuSnapshot, error)
	DecrementStockTx(ctx context.Context, tx pgx.Tx, skuID uuid.UUID, qty int32) error
	IncrementStockTx(ctx context.Context, tx pgx.Tx, skuID uuid.UUID, qty int32) error
	ListLowStockSkus(ctx context.Context, threshold int32) ([]LowStockSku, error)
}
