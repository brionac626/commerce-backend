package outbox

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

const (
	defaultMaxAttempts = 5
	defaultBatchSize   = 20
)

// EnqueueTx inserts a transactional outbox event inside the caller's Postgres transaction.
func EnqueueTx(ctx context.Context, tx pgx.Tx, aggregateType string, aggregateID uuid.UUID, eventType string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	q := coresql.New(tx)
	_, err = q.InsertOutboxEvent(ctx, coresql.InsertOutboxEventParams{
		ID:            platform.NewUUIDv7(),
		AggregateType: aggregateType,
		AggregateID:   aggregateID,
		EventType:     eventType,
		Payload:       raw,
	})
	return err
}

// LogPublisher is the default EventPublisher writing domain events to structured slog logs.
type LogPublisher struct {
	logger *slog.Logger
}

func NewLogPublisher(logger *slog.Logger) *LogPublisher {
	return &LogPublisher{logger: logger}
}

func (p *LogPublisher) Publish(_ context.Context, eventType string, aggregateID uuid.UUID, payload []byte) error {
	p.logger.Info("outbox event published",
		"event_type", eventType,
		"aggregate_id", aggregateID.String(),
		"payload", string(payload),
	)
	return nil
}

// Worker polls pending outbox_events and dispatches them via ports.EventPublisher.
type Worker struct {
	pool         *pgxpool.Pool
	publisher    ports.EventPublisher
	logger       *slog.Logger
	pollInterval time.Duration
	maxAttempts  int32
}

func NewWorker(pool *pgxpool.Pool, publisher ports.EventPublisher, logger *slog.Logger, pollInterval time.Duration) *Worker {
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	return &Worker{
		pool:         pool,
		publisher:    publisher,
		logger:       logger,
		pollInterval: pollInterval,
		maxAttempts:  defaultMaxAttempts,
	}
}

// ProcessBatch claims and dispatches one batch of pending outbox events.
func (w *Worker) ProcessBatch(ctx context.Context) (int, error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := coresql.New(tx)
	events, err := q.ClaimPendingOutboxEvents(ctx, defaultBatchSize)
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, nil
	}

	processed := 0
	for _, evt := range events {
		pubErr := w.publisher.Publish(ctx, evt.EventType, evt.AggregateID, evt.Payload)
		if pubErr == nil {
			if err := q.MarkOutboxEventSent(ctx, evt.ID); err != nil {
				return processed, err
			}
			processed++
			continue
		}

		backoff := time.Duration(1<<min(evt.Attempts, 6)) * time.Second
		nextRetry := time.Now().Add(backoff)
		errMsg := pubErr.Error()
		if err := q.MarkOutboxEventRetry(ctx, coresql.MarkOutboxEventRetryParams{
			ID:          evt.ID,
			Attempts:    w.maxAttempts,
			NextRetryAt: nextRetry,
			LastError:   &errMsg,
		}); err != nil {
			return processed, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return processed, nil
}

// Run polls continuously until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := w.ProcessBatch(ctx); err != nil && ctx.Err() == nil {
				w.logger.Error("outbox worker batch failed", "error", err)
			}
		}
	}
}
