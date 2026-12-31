package paymentmock

import (
	"context"
	"strings"
	"time"

	"github.com/brionac626/payment-mock-service/pkg/mockpay"

	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

// Adapter implements ports.PaymentProvider using the standalone payment-mock-service Go SDK.
type Adapter struct {
	client *mockpay.Client
}

// NewAdapter constructs a MockPaymentAdapter backed by pkg/mockpay.Client.
func NewAdapter(baseURL, publicBaseURL, apiKey, webhookSecret string, maxSkew time.Duration, opts ...mockpay.Option) *Adapter {
	if maxSkew <= 0 {
		maxSkew = 5 * time.Minute
	}
	if strings.TrimSpace(publicBaseURL) == "" {
		publicBaseURL = baseURL
	}
	clientOpts := make([]mockpay.Option, 0, len(opts)+2)
	clientOpts = append(clientOpts,
		mockpay.WithPublicBaseURL(publicBaseURL),
		mockpay.WithMaxSkew(maxSkew),
	)
	clientOpts = append(clientOpts, opts...)
	return &Adapter{
		client: mockpay.NewClient(baseURL, apiKey, webhookSecret, clientOpts...),
	}
}

func (a *Adapter) Name() string {
	return "mock"
}

func (a *Adapter) CreateSession(ctx context.Context, input ports.CreateSessionInput) (ports.CreateSessionOutput, error) {
	req := mockpay.CreateSessionRequest{
		OrderID:     input.OrderID,
		OrderNumber: input.OrderNumber,
		Amount: mockpay.Money{
			AmountMinor: input.Amount.AmountMinor,
			Currency:    input.Amount.Currency,
		},
		WebhookURL:       input.WebhookURL,
		ReturnURL:        input.ReturnURL,
		ExpiresInSeconds: input.ExpiresInSeconds,
		Metadata:         input.Metadata,
	}
	if input.CustomerName != "" || input.CustomerPhone != "" {
		req.Customer = &mockpay.CustomerInfo{
			Name:  input.CustomerName,
			Phone: input.CustomerPhone,
		}
	}

	var reqOpts []mockpay.RequestOption
	idemKey := strings.TrimSpace(input.IdempotencyKey)
	if idemKey == "" && input.OrderID != "" {
		idemKey = "order-" + input.OrderID
	}
	if idemKey != "" {
		reqOpts = append(reqOpts, mockpay.WithIdempotencyKey(idemKey))
	}

	sess, err := a.client.CreateSession(ctx, req, reqOpts...)
	if err != nil {
		return ports.CreateSessionOutput{}, err
	}
	return ports.CreateSessionOutput{
		SessionID:   sess.SessionID,
		CheckoutURL: sess.CheckoutURL,
	}, nil
}

func (a *Adapter) Refund(ctx context.Context, input ports.RefundInput) error {
	_, err := a.client.CreateRefund(ctx, mockpay.RefundRequest{
		SessionID: input.SessionID,
		Amount: mockpay.Money{
			AmountMinor: input.Amount.AmountMinor,
			Currency:    input.Amount.Currency,
		},
		Reason: input.Reason,
	})
	return err
}

func (a *Adapter) VerifyAndParseWebhook(rawBody []byte, headers map[string]string) (ports.VerifiedWebhookEvent, error) {
	evt, err := a.client.VerifyAndParseWebhook(rawBody, headers)
	if err != nil {
		return ports.VerifiedWebhookEvent{}, err
	}
	var reason string
	if evt.FailureReason != nil {
		reason = *evt.FailureReason
	}
	return ports.VerifiedWebhookEvent{
		EventID:   evt.EventID,
		EventType: evt.EventType,
		SessionID: evt.SessionID,
		OrderID:   evt.OrderID,
		Amount: platform.Money{
			AmountMinor: evt.Amount.AmountMinor,
			Currency:    evt.Amount.Currency,
		},
		FailureReason: reason,
		OccurredAt:    evt.OccurredAt,
	}, nil
}
