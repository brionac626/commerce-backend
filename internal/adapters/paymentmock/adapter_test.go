package paymentmock

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/brionac626/payment-mock-service/pkg/mockpay"

	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

func TestAdapterCreateSession(t *testing.T) {
	var gotAPIKey, gotIdemKey string
	var gotReq mockpay.CreateSessionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/sessions" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotAPIKey = r.Header.Get(mockpay.HeaderAPIKey)
		gotIdemKey = r.Header.Get(mockpay.HeaderIdempotencyKey)
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(mockpay.Session{
			SessionID:   "ps_test_123",
			CheckoutURL: "http://" + r.Host + "/checkout/ps_test_123",
		})
	}))
	defer srv.Close()

	adapter := NewAdapter(srv.URL, "http://public-pay.example:8081", "api-key-1", "secret-1", 5*time.Minute)
	out, err := adapter.CreateSession(context.Background(), ports.CreateSessionInput{
		OrderID:          "ord-uuid-1",
		OrderNumber:      "ORD-20261231-0001",
		Amount:           platform.Money{AmountMinor: 1280, Currency: "TWD"},
		WebhookURL:       "http://core:8080/api/v1/webhooks/payment",
		ReturnURL:        "http://store:3000/checkout/result?orderId=ord-uuid-1",
		ExpiresInSeconds: 900,
		CustomerName:     "Alice",
		CustomerPhone:    "0912345678",
		Metadata:         map[string]string{"source": "commerce-core"},
	})
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	if gotAPIKey != "api-key-1" {
		t.Fatalf("expected API key api-key-1, got %q", gotAPIKey)
	}
	if gotIdemKey != "order-ord-uuid-1" {
		t.Fatalf("expected default idempotency key order-ord-uuid-1, got %q", gotIdemKey)
	}
	if gotReq.OrderID != "ord-uuid-1" || gotReq.OrderNumber != "ORD-20261231-0001" {
		t.Fatalf("unexpected order fields: %+v", gotReq)
	}
	if gotReq.Amount.AmountMinor != 1280 || gotReq.Amount.Currency != "TWD" {
		t.Fatalf("unexpected amount: %+v", gotReq.Amount)
	}
	if gotReq.Customer == nil || gotReq.Customer.Name != "Alice" || gotReq.Customer.Phone != "0912345678" {
		t.Fatalf("unexpected customer: %+v", gotReq.Customer)
	}
	if gotReq.Metadata["source"] != "commerce-core" {
		t.Fatalf("unexpected metadata: %+v", gotReq.Metadata)
	}
	if out.SessionID != "ps_test_123" {
		t.Fatalf("unexpected sessionId: %q", out.SessionID)
	}
	if out.CheckoutURL != "http://public-pay.example:8081/checkout/ps_test_123" {
		t.Fatalf("expected rewritten checkoutURL, got %q", out.CheckoutURL)
	}
}

func TestAdapterRefund(t *testing.T) {
	var gotAPIKey string
	var gotReq mockpay.RefundRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/refunds" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotAPIKey = r.Header.Get(mockpay.HeaderAPIKey)
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(mockpay.RefundRecord{
			RefundID:  "rf_123",
			SessionID: gotReq.SessionID,
			Status:    "SUCCEEDED",
			Amount:    gotReq.Amount,
		})
	}))
	defer srv.Close()

	adapter := NewAdapter(srv.URL, srv.URL, "refund-api-key", "secret-1", 5*time.Minute)
	err := adapter.Refund(context.Background(), ports.RefundInput{
		SessionID: "ps_test_123",
		Amount:    platform.Money{AmountMinor: 880, Currency: "TWD"},
		Reason:    "buyer return",
	})
	if err != nil {
		t.Fatalf("Refund failed: %v", err)
	}
	if gotAPIKey != "refund-api-key" {
		t.Fatalf("expected API key refund-api-key, got %q", gotAPIKey)
	}
	if gotReq.SessionID != "ps_test_123" || gotReq.Amount.AmountMinor != 880 || gotReq.Reason != "buyer return" {
		t.Fatalf("unexpected refund request: %+v", gotReq)
	}
}

func TestAdapterVerifyAndParseWebhook(t *testing.T) {
	secret := "test-webhook-secret"
	now := time.Unix(1798500000, 0).UTC()
	adapter := NewAdapter("http://127.0.0.1:8081", "http://127.0.0.1:8081", "api-key", secret, 5*time.Minute,
		mockpay.WithClock(func() time.Time { return now }),
	)

	validBody := []byte(`{"eventId":"evt_123","eventType":"payment.failed","sessionId":"ps_1","orderId":"ord_1","amount":{"amountMinor":500,"currency":"TWD"},"failureReason":"insufficient_funds","occurredAt":"2026-12-29T00:00:00Z"}`)
	sig := mockpay.SignPayload(secret, now.Add(-30*time.Second), validBody)

	// Valid signature with lowercase header keys
	evt, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		"x-payment-signature": sig,
		"x-payment-event-id":  "evt_123",
	})
	if err != nil {
		t.Fatalf("expected valid webhook, got error: %v", err)
	}
	if evt.EventID != "evt_123" || evt.EventType != "payment.failed" || evt.SessionID != "ps_1" || evt.OrderID != "ord_1" {
		t.Fatalf("unexpected event fields: %+v", evt)
	}
	if evt.Amount.AmountMinor != 500 || evt.Amount.Currency != "TWD" || evt.FailureReason != "insufficient_funds" {
		t.Fatalf("unexpected event details: %+v", evt)
	}

	// Tampered body
	if _, err := adapter.VerifyAndParseWebhook([]byte(`{"eventId":"evt_123","eventType":"tampered"}`), map[string]string{
		mockpay.HeaderSignature: sig,
		mockpay.HeaderEventID:   "evt_123",
	}); err == nil {
		t.Fatal("expected tampered body to fail verification")
	}

	// Wrong secret
	wrongSig := mockpay.SignPayload("wrong-secret", now, validBody)
	if _, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		mockpay.HeaderSignature: wrongSig,
		mockpay.HeaderEventID:   "evt_123",
	}); err == nil {
		t.Fatal("expected wrong secret to fail verification")
	}

	// Expired timestamp beyond maxSkew
	oldSig := mockpay.SignPayload(secret, now.Add(-10*time.Minute), validBody)
	if _, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		mockpay.HeaderSignature: oldSig,
		mockpay.HeaderEventID:   "evt_123",
	}); err == nil {
		t.Fatal("expected expired timestamp to fail verification")
	}

	// Malformed signature header
	if _, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		mockpay.HeaderSignature: "bad-format",
		mockpay.HeaderEventID:   "evt_123",
	}); err == nil {
		t.Fatal("expected malformed signature header to fail verification")
	}

	// Missing X-Payment-Event-Id
	if _, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		mockpay.HeaderSignature: sig,
	}); err == nil {
		t.Fatal("expected missing event id header to fail verification")
	}

	// Mismatched eventId between header and body
	if _, err := adapter.VerifyAndParseWebhook(validBody, map[string]string{
		mockpay.HeaderSignature: sig,
		mockpay.HeaderEventID:   "evt_other",
	}); err == nil {
		t.Fatal("expected mismatched eventId to fail verification")
	}
}
