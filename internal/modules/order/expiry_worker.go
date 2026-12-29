package order

import (
	"context"
	"log/slog"
	"time"
)

// ExpiryWorker periodically cancels overdue PENDING_PAYMENT orders and restores stock.
type ExpiryWorker struct {
	service  *Service
	logger   *slog.Logger
	interval time.Duration
}

func NewExpiryWorker(service *Service, logger *slog.Logger, interval time.Duration) *ExpiryWorker {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &ExpiryWorker{
		service:  service,
		logger:   logger,
		interval: interval,
	}
}

func (w *ExpiryWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			count, err := w.service.CancelExpiredOrders(ctx, 20)
			if err != nil && ctx.Err() == nil {
				w.logger.Error("order expiry sweep failed", "error", err)
			} else if count > 0 {
				w.logger.Info("expired pending orders cancelled and restocked", "count", count)
			}
		}
	}
}
