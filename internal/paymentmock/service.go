package paymentmocksvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	mockadapter "github.com/brionac626/commerce-backend/internal/adapters/paymentmock"
	"github.com/brionac626/commerce-backend/internal/db/paymentsql"
	"github.com/brionac626/commerce-backend/internal/platform"
)

const (
	StatusPending   = "PENDING"
	StatusSucceeded = "SUCCEEDED"
	StatusFailed    = "FAILED"
	StatusExpired   = "EXPIRED"
	StatusRefunded  = "REFUNDED"

	ActionSucceed               = "succeed"
	ActionFailInsufficientFunds = "fail_insufficient_funds"
	ActionFail3DS               = "fail_3ds"
	ActionExpire                = "expire"
	ActionReplayWebhook         = "replay_webhook"
)

// CreateSessionInput matches OpenAPI CreateSessionRequest.
type CreateSessionInput struct {
	OrderID          uuid.UUID      `json:"orderId"`
	OrderNumber      string         `json:"orderNumber"`
	Amount           platform.Money `json:"amount"`
	WebhookURL       string         `json:"webhookUrl"`
	ReturnURL        string         `json:"returnUrl"`
	ExpiresInSeconds int            `json:"expiresInSeconds"`
}

// WebhookAttemptDTO matches OpenAPI WebhookAttempt.
type WebhookAttemptDTO struct {
	EventID       string    `json:"eventId"`
	EventType     string    `json:"eventType"`
	AttemptNumber int32     `json:"attemptNumber"`
	HTTPStatus    *int32    `json:"httpStatus"`
	DeliveredAt   time.Time `json:"deliveredAt"`
}

// SessionDTO matches OpenAPI PaymentSession.
type SessionDTO struct {
	SessionID       string              `json:"sessionId"`
	OrderID         uuid.UUID           `json:"orderId"`
	OrderNumber     string              `json:"orderNumber"`
	Status          string              `json:"status"`
	Amount          platform.Money      `json:"amount"`
	CheckoutURL     string              `json:"checkoutUrl"`
	ReturnURL       string              `json:"returnUrl"`
	FailureReason   *string             `json:"failureReason"`
	WebhookAttempts []WebhookAttemptDTO `json:"webhookAttempts"`
	ExpiresAt       time.Time           `json:"expiresAt"`
	CreatedAt       time.Time           `json:"createdAt"`
}

// CreateRefundInput matches OpenAPI CreateRefundRequest.
type CreateRefundInput struct {
	SessionID string         `json:"sessionId"`
	Amount    platform.Money `json:"amount"`
	Reason    string         `json:"reason"`
}

// RefundDTO matches OpenAPI RefundRecord.
type RefundDTO struct {
	RefundID  string         `json:"refundId"`
	SessionID string         `json:"sessionId"`
	Status    string         `json:"status"`
	Amount    platform.Money `json:"amount"`
	CreatedAt time.Time      `json:"createdAt"`
}

// SimulateResponse matches OpenAPI SimulatePaymentResponse.
type SimulateResponse struct {
	Session            SessionDTO `json:"session"`
	TriggeredEventType string     `json:"triggeredEventType"`
	RedirectURL        string     `json:"redirectUrl"`
}

type webhookEventPayload struct {
	EventID       string         `json:"eventId"`
	EventType     string         `json:"eventType"`
	SessionID     string         `json:"sessionId"`
	OrderID       string         `json:"orderId"`
	Amount        platform.Money `json:"amount"`
	FailureReason *string        `json:"failureReason"`
	OccurredAt    time.Time      `json:"occurredAt"`
}

// Service implements payment-mock-service backed by the isolated payment_mock database.
type Service struct {
	pool          *pgxpool.Pool
	queries       *paymentsql.Queries
	publicBaseURL string
	webhookSecret string
	retryDelays   []time.Duration
	httpClient    *http.Client
	logger        *slog.Logger
	wg            sync.WaitGroup
}

func NewService(pool *pgxpool.Pool, publicBaseURL, webhookSecret string, retryDelays []time.Duration, logger *slog.Logger) *Service {
	if len(retryDelays) == 0 {
		retryDelays = []time.Duration{1 * time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute}
	}
	return &Service{
		pool:          pool,
		queries:       paymentsql.New(pool),
		publicBaseURL: strings.TrimRight(publicBaseURL, "/"),
		webhookSecret: webhookSecret,
		retryDelays:   retryDelays,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		logger: logger,
	}
}

// Wait blocks until background webhook delivery goroutines finish (useful for graceful shutdown and tests).
func (s *Service) Wait() {
	s.wg.Wait()
}

func (s *Service) CreateSession(ctx context.Context, input CreateSessionInput) (SessionDTO, error) {
	if input.OrderID == uuid.Nil || strings.TrimSpace(input.OrderNumber) == "" {
		return SessionDTO{}, platform.ValidationError("orderId 與 orderNumber 為必填欄位")
	}
	if input.Amount.AmountMinor < 0 || len(strings.TrimSpace(input.Amount.Currency)) != 3 {
		return SessionDTO{}, platform.ValidationError("amount 格式不正確")
	}
	if strings.TrimSpace(input.WebhookURL) == "" || strings.TrimSpace(input.ReturnURL) == "" {
		return SessionDTO{}, platform.ValidationError("webhookUrl 與 returnUrl 為必填欄位")
	}

	ttl := input.ExpiresInSeconds
	if ttl == 0 {
		ttl = 900
	}
	if ttl < 60 || ttl > 86400 {
		return SessionDTO{}, platform.ValidationError("expiresInSeconds 必須介於 60 與 86400 之間")
	}

	sessionID := "ps_" + strings.ReplaceAll(platform.NewUUIDv7().String(), "-", "")
	row, err := s.queries.CreatePaymentSession(ctx, paymentsql.CreatePaymentSessionParams{
		SessionID:   sessionID,
		OrderID:     input.OrderID,
		OrderNumber: strings.TrimSpace(input.OrderNumber),
		Status:      StatusPending,
		AmountMinor: input.Amount.AmountMinor,
		Currency:    strings.ToUpper(strings.TrimSpace(input.Amount.Currency)),
		WebhookUrl:  strings.TrimSpace(input.WebhookURL),
		ReturnUrl:   strings.TrimSpace(input.ReturnURL),
		ExpiresAt:   time.Now().UTC().Add(time.Duration(ttl) * time.Second),
	})
	if err != nil {
		return SessionDTO{}, fmt.Errorf("create payment session: %w", err)
	}
	return s.toSessionDTO(row, []WebhookAttemptDTO{}), nil
}

func (s *Service) GetSession(ctx context.Context, sessionID string) (SessionDTO, error) {
	row, err := s.queries.GetPaymentSession(ctx, sessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SessionDTO{}, platform.NotFound("session-not-found", "找不到指定的付款 Session")
		}
		return SessionDTO{}, fmt.Errorf("get payment session: %w", err)
	}
	attemptRows, err := s.queries.ListWebhookAttempts(ctx, sessionID)
	if err != nil {
		return SessionDTO{}, fmt.Errorf("list webhook attempts: %w", err)
	}
	attempts := make([]WebhookAttemptDTO, 0, len(attemptRows))
	for _, a := range attemptRows {
		attempts = append(attempts, WebhookAttemptDTO{
			EventID:       a.EventID,
			EventType:     a.EventType,
			AttemptNumber: a.AttemptNumber,
			HTTPStatus:    a.HttpStatus,
			DeliveredAt:   a.DeliveredAt,
		})
	}
	return s.toSessionDTO(row, attempts), nil
}

func (s *Service) CreateRefund(ctx context.Context, input CreateRefundInput) (RefundDTO, error) {
	if strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.Reason) == "" {
		return RefundDTO{}, platform.ValidationError("sessionId 與 reason 為必填欄位")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RefundDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := paymentsql.New(tx)

	sess, err := q.GetPaymentSessionForUpdate(ctx, input.SessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RefundDTO{}, platform.NotFound("session-not-found", "找不到指定的付款 Session")
		}
		return RefundDTO{}, err
	}
	if sess.Status != StatusSucceeded {
		return RefundDTO{}, platform.Conflict("session-not-refundable", fmt.Sprintf("目前狀態 %s 無法發起退款", sess.Status))
	}

	refundID := "rf_" + strings.ReplaceAll(platform.NewUUIDv7().String(), "-", "")
	rec, err := q.CreateRefundRecord(ctx, paymentsql.CreateRefundRecordParams{
		RefundID:    refundID,
		SessionID:   sess.SessionID,
		Status:      StatusPending,
		AmountMinor: input.Amount.AmountMinor,
		Currency:    strings.ToUpper(strings.TrimSpace(input.Amount.Currency)),
		Reason:      strings.TrimSpace(input.Reason),
	})
	if err != nil {
		return RefundDTO{}, err
	}

	eventID := "evt_" + strings.ReplaceAll(platform.NewUUIDv7().String(), "-", "")
	payload := webhookEventPayload{
		EventID:   eventID,
		EventType: "refund.succeeded",
		SessionID: sess.SessionID,
		OrderID:   sess.OrderID.String(),
		Amount: platform.Money{
			AmountMinor: rec.AmountMinor,
			Currency:    strings.TrimSpace(rec.Currency),
		},
		OccurredAt: time.Now().UTC(),
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return RefundDTO{}, err
	}
	evtType := payload.EventType
	if _, err := q.UpdatePaymentSessionState(ctx, paymentsql.UpdatePaymentSessionStateParams{
		SessionID:        sess.SessionID,
		Status:           StatusRefunded,
		FailureReason:    sess.FailureReason,
		LastEventID:      &eventID,
		LastEventType:    &evtType,
		LastEventPayload: rawPayload,
	}); err != nil {
		return RefundDTO{}, err
	}
	if err := q.UpdateRefundRecordStatus(ctx, paymentsql.UpdateRefundRecordStatusParams{
		RefundID: rec.RefundID,
		Status:   StatusSucceeded,
	}); err != nil {
		return RefundDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RefundDTO{}, err
	}

	s.dispatchWebhookAsync(sess.SessionID, sess.WebhookUrl, eventID, evtType, rawPayload)

	return RefundDTO{
		RefundID:  rec.RefundID,
		SessionID: rec.SessionID,
		Status:    StatusPending,
		Amount: platform.Money{
			AmountMinor: rec.AmountMinor,
			Currency:    strings.TrimSpace(rec.Currency),
		},
		CreatedAt: rec.CreatedAt,
	}, nil
}

func (s *Service) Simulate(ctx context.Context, sessionID, action string) (SimulateResponse, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SimulateResponse{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := paymentsql.New(tx)

	sess, err := q.GetPaymentSessionForUpdate(ctx, sessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SimulateResponse{}, platform.NotFound("session-not-found", "找不到指定的付款 Session")
		}
		return SimulateResponse{}, err
	}

	var eventID, eventType string
	var rawPayload []byte

	if action == ActionReplayWebhook {
		if sess.LastEventID == nil || sess.LastEventType == nil || len(sess.LastEventPayload) == 0 {
			return SimulateResponse{}, platform.Conflict("no-previous-event", "此 Session 尚未產生可重送的 Webhook 事件")
		}
		eventID = *sess.LastEventID
		eventType = *sess.LastEventType
		rawPayload = sess.LastEventPayload
		if err := tx.Commit(ctx); err != nil {
			return SimulateResponse{}, err
		}
	} else {
		if sess.Status != StatusPending {
			return SimulateResponse{}, platform.Conflict("session-already-resolved", fmt.Sprintf("Session 目前狀態為 %s，不可重複模擬新結果（如需測試冪等性請使用 replay_webhook）", sess.Status))
		}

		var newStatus string
		var failureReason *string
		switch action {
		case ActionSucceed:
			newStatus = StatusSucceeded
			eventType = "payment.succeeded"
		case ActionFailInsufficientFunds:
			newStatus = StatusFailed
			eventType = "payment.failed"
			msg := "餘額不足（模擬）"
			failureReason = &msg
		case ActionFail3DS:
			newStatus = StatusFailed
			eventType = "payment.failed"
			msg := "3DS 驗證失敗（模擬）"
			failureReason = &msg
		case ActionExpire:
			newStatus = StatusExpired
			eventType = "payment.expired"
			msg := "付款連結逾時未付款（模擬）"
			failureReason = &msg
		default:
			return SimulateResponse{}, platform.ValidationError("action 必須為 succeed、fail_insufficient_funds、fail_3ds、expire 或 replay_webhook")
		}

		eventID = "evt_" + strings.ReplaceAll(platform.NewUUIDv7().String(), "-", "")
		payload := webhookEventPayload{
			EventID:   eventID,
			EventType: eventType,
			SessionID: sess.SessionID,
			OrderID:   sess.OrderID.String(),
			Amount: platform.Money{
				AmountMinor: sess.AmountMinor,
				Currency:    strings.TrimSpace(sess.Currency),
			},
			FailureReason: failureReason,
			OccurredAt:    time.Now().UTC(),
		}
		rawPayload, err = json.Marshal(payload)
		if err != nil {
			return SimulateResponse{}, err
		}
		if _, err := q.UpdatePaymentSessionState(ctx, paymentsql.UpdatePaymentSessionStateParams{
			SessionID:        sess.SessionID,
			Status:           newStatus,
			FailureReason:    failureReason,
			LastEventID:      &eventID,
			LastEventType:    &eventType,
			LastEventPayload: rawPayload,
		}); err != nil {
			return SimulateResponse{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return SimulateResponse{}, err
		}
	}

	s.dispatchWebhookAsync(sess.SessionID, sess.WebhookUrl, eventID, eventType, rawPayload)

	updated, err := s.GetSession(ctx, sessionID)
	if err != nil {
		return SimulateResponse{}, err
	}
	return SimulateResponse{
		Session:            updated,
		TriggeredEventType: eventType,
		RedirectURL:        sess.ReturnUrl,
	}, nil
}

func (s *Service) dispatchWebhookAsync(sessionID, webhookURL, eventID, eventType string, rawPayload []byte) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		maxAttempts := len(s.retryDelays) + 1
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			statusCode, err := s.sendSignedWebhook(context.Background(), webhookURL, eventID, rawPayload)
			var statusPtr *int32
			if statusCode > 0 {
				sc := int32(statusCode)
				statusPtr = &sc
			}
			var errMsgPtr *string
			if err != nil {
				msg := err.Error()
				errMsgPtr = &msg
			}
			_, _ = s.queries.InsertWebhookAttempt(context.Background(), paymentsql.InsertWebhookAttemptParams{
				ID:            platform.NewUUIDv7(),
				SessionID:     sessionID,
				EventID:       eventID,
				EventType:     eventType,
				AttemptNumber: int32(attempt),
				HttpStatus:    statusPtr,
				ErrorMessage:  errMsgPtr,
			})

			if err == nil && statusCode >= 200 && statusCode < 300 {
				s.logger.Info("mock webhook delivered",
					"session_id", sessionID,
					"event_id", eventID,
					"event_type", eventType,
					"attempt", attempt,
					"http_status", statusCode,
				)
				return
			}

			s.logger.Warn("mock webhook delivery failed",
				"session_id", sessionID,
				"event_id", eventID,
				"attempt", attempt,
				"http_status", statusCode,
				"error", err,
			)
			if attempt <= len(s.retryDelays) {
				time.Sleep(s.retryDelays[attempt-1])
			}
		}
	}()
}

func (s *Service) sendSignedWebhook(ctx context.Context, webhookURL, eventID string, rawPayload []byte) (int, error) {
	sig := mockadapter.SignPayload(s.webhookSecret, time.Now().UTC(), rawPayload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(rawPayload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(mockadapter.HeaderEventID, eventID)
	req.Header.Set(mockadapter.HeaderSignature, sig)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 500 {
		return resp.StatusCode, fmt.Errorf("upstream returned %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func (s *Service) toSessionDTO(row paymentsql.PaymentSession, attempts []WebhookAttemptDTO) SessionDTO {
	if attempts == nil {
		attempts = []WebhookAttemptDTO{}
	}
	return SessionDTO{
		SessionID:   row.SessionID,
		OrderID:     row.OrderID,
		OrderNumber: row.OrderNumber,
		Status:      row.Status,
		Amount: platform.Money{
			AmountMinor: row.AmountMinor,
			Currency:    strings.TrimSpace(row.Currency),
		},
		CheckoutURL:     fmt.Sprintf("%s/checkout/%s", s.publicBaseURL, row.SessionID),
		ReturnURL:       row.ReturnUrl,
		FailureReason:   row.FailureReason,
		WebhookAttempts: attempts,
		ExpiresAt:       row.ExpiresAt,
		CreatedAt:       row.CreatedAt,
	}
}
