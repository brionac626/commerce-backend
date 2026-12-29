package paymentmock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

// Adapter implements ports.PaymentProvider against the independent payment-mock-service.
type Adapter struct {
	baseURL       string
	publicBaseURL string
	apiKey        string
	webhookSecret string
	maxSkew       time.Duration
	httpClient    *http.Client
	now           func() time.Time
}

// NewAdapter constructs a MockPaymentAdapter.
func NewAdapter(baseURL, publicBaseURL, apiKey, webhookSecret string, maxSkew time.Duration) *Adapter {
	if maxSkew <= 0 {
		maxSkew = 5 * time.Minute
	}
	if publicBaseURL == "" {
		publicBaseURL = baseURL
	}
	return &Adapter{
		baseURL:       strings.TrimRight(baseURL, "/"),
		publicBaseURL: strings.TrimRight(publicBaseURL, "/"),
		apiKey:        apiKey,
		webhookSecret: webhookSecret,
		maxSkew:       maxSkew,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		now: time.Now,
	}
}

func (a *Adapter) Name() string {
	return "mock"
}

type createSessionReq struct {
	OrderID          string         `json:"orderId"`
	OrderNumber      string         `json:"orderNumber"`
	Amount           platform.Money `json:"amount"`
	WebhookURL       string         `json:"webhookUrl"`
	ReturnURL        string         `json:"returnUrl"`
	ExpiresInSeconds int            `json:"expiresInSeconds,omitempty"`
}

type createSessionResp struct {
	SessionID   string `json:"sessionId"`
	CheckoutURL string `json:"checkoutUrl"`
}

func (a *Adapter) CreateSession(ctx context.Context, input ports.CreateSessionInput) (ports.CreateSessionOutput, error) {
	bodyBytes, err := json.Marshal(createSessionReq{
		OrderID:          input.OrderID,
		OrderNumber:      input.OrderNumber,
		Amount:           input.Amount,
		WebhookURL:       input.WebhookURL,
		ReturnURL:        input.ReturnURL,
		ExpiresInSeconds: input.ExpiresInSeconds,
	})
	if err != nil {
		return ports.CreateSessionOutput{}, fmt.Errorf("marshal create session request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/v1/sessions", bytes.NewReader(bodyBytes))
	if err != nil {
		return ports.CreateSessionOutput{}, fmt.Errorf("build create session request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderAPIKey, a.apiKey)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return ports.CreateSessionOutput{}, fmt.Errorf("call payment-mock create session: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ports.CreateSessionOutput{}, fmt.Errorf("read create session response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return ports.CreateSessionOutput{}, fmt.Errorf("payment-mock create session returned %d: %s", resp.StatusCode, string(respBody))
	}

	var out createSessionResp
	if err := json.Unmarshal(respBody, &out); err != nil {
		return ports.CreateSessionOutput{}, fmt.Errorf("decode create session response: %w", err)
	}

	checkoutURL := out.CheckoutURL
	if strings.HasPrefix(checkoutURL, a.baseURL) && a.publicBaseURL != a.baseURL {
		checkoutURL = a.publicBaseURL + strings.TrimPrefix(checkoutURL, a.baseURL)
	}

	return ports.CreateSessionOutput{
		SessionID:   out.SessionID,
		CheckoutURL: checkoutURL,
	}, nil
}

type refundReq struct {
	SessionID string         `json:"sessionId"`
	Amount    platform.Money `json:"amount"`
	Reason    string         `json:"reason"`
}

func (a *Adapter) Refund(ctx context.Context, input ports.RefundInput) error {
	bodyBytes, err := json.Marshal(refundReq{
		SessionID: input.SessionID,
		Amount:    input.Amount,
		Reason:    input.Reason,
	})
	if err != nil {
		return fmt.Errorf("marshal refund request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/v1/refunds", bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("build refund request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderAPIKey, a.apiKey)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call payment-mock refund: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return fmt.Errorf("payment-mock refund returned %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}

type webhookWireEvent struct {
	EventID       string         `json:"eventId"`
	EventType     string         `json:"eventType"`
	SessionID     string         `json:"sessionId"`
	OrderID       string         `json:"orderId"`
	Amount        platform.Money `json:"amount"`
	FailureReason *string        `json:"failureReason"`
	OccurredAt    time.Time      `json:"occurredAt"`
}

func (a *Adapter) VerifyAndParseWebhook(rawBody []byte, headers map[string]string) (ports.VerifiedWebhookEvent, error) {
	sigHeader := headerLookup(headers, HeaderSignature)
	eventIDHeader := headerLookup(headers, HeaderEventID)
	if eventIDHeader == "" {
		return ports.VerifiedWebhookEvent{}, errors.New("missing X-Payment-Event-Id header")
	}

	if err := VerifySignature(a.webhookSecret, sigHeader, rawBody, a.now(), a.maxSkew); err != nil {
		return ports.VerifiedWebhookEvent{}, err
	}

	var evt webhookWireEvent
	if err := json.Unmarshal(rawBody, &evt); err != nil {
		return ports.VerifiedWebhookEvent{}, fmt.Errorf("decode webhook payload: %w", err)
	}
	if evt.EventID == "" {
		evt.EventID = eventIDHeader
	} else if evt.EventID != eventIDHeader {
		return ports.VerifiedWebhookEvent{}, errors.New("event id header does not match payload")
	}
	if evt.OrderID == "" || evt.EventType == "" || evt.SessionID == "" {
		return ports.VerifiedWebhookEvent{}, errors.New("missing required webhook event fields")
	}

	var reason string
	if evt.FailureReason != nil {
		reason = *evt.FailureReason
	}
	return ports.VerifiedWebhookEvent{
		EventID:       evt.EventID,
		EventType:     evt.EventType,
		SessionID:     evt.SessionID,
		OrderID:       evt.OrderID,
		Amount:        evt.Amount,
		FailureReason: reason,
		OccurredAt:    evt.OccurredAt,
	}, nil
}

func headerLookup(headers map[string]string, target string) string {
	for k, v := range headers {
		if strings.EqualFold(k, target) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
