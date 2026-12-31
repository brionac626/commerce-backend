package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/brionac626/payment-mock-service/pkg/mockpay"

	"github.com/brionac626/commerce-backend/db"
	"github.com/brionac626/commerce-backend/internal/adapters/paymentmock"
	"github.com/brionac626/commerce-backend/internal/app"
	"github.com/brionac626/commerce-backend/internal/config"
	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/modules/auth"
	"github.com/brionac626/commerce-backend/internal/modules/cart"
	"github.com/brionac626/commerce-backend/internal/modules/catalog"
	"github.com/brionac626/commerce-backend/internal/modules/media"
	"github.com/brionac626/commerce-backend/internal/modules/order"
	"github.com/brionac626/commerce-backend/internal/platform"
)

type testEnv struct {
	ctx        context.Context
	corePool   *pgxpool.Pool
	redis      *redis.Client
	coreSrv    *app.CoreServer
	coreHTTP   *httptest.Server
	payURL     string
	payClient  *mockpay.Client
	adminToken string
	cfg        config.CoreConfig
}

type stubSessionRecord struct {
	session   mockpay.Session
	webhook   string
	lastEvent mockpay.WebhookEvent
}

// newMockPaymentStub spins up a lightweight in-process httptest server implementing the
// standalone payment-mock-service HTTP contract when COMMERCE_TEST_PAYMENT_MOCK_URL is unset.
func newMockPaymentStub(t *testing.T, apiKey, webhookSecret string) *httptest.Server {
	t.Helper()

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		seq     atomic.Int64
		byID    = make(map[string]*stubSessionRecord)
		byIdem  = make(map[string]string)
		httpSrv *httptest.Server
	)

	dispatchWebhook := func(sessionID string, evt mockpay.WebhookEvent) {
		mu.Lock()
		rec, ok := byID[sessionID]
		if !ok {
			mu.Unlock()
			return
		}
		target := rec.webhook
		attemptNum := int32(len(rec.session.WebhookAttempts) + 1)
		mu.Unlock()

		raw, err := json.Marshal(evt)
		if err != nil {
			return
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			req, reqErr := http.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
			if reqErr != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(mockpay.HeaderEventID, evt.EventID)
			req.Header.Set(mockpay.HeaderSignature, mockpay.SignPayload(webhookSecret, time.Now().UTC(), raw))

			var statusPtr *int32
			client := &http.Client{Timeout: 5 * time.Second}
			resp, doErr := client.Do(req)
			if doErr == nil {
				st := int32(resp.StatusCode)
				statusPtr = &st
				_ = resp.Body.Close()
			}

			mu.Lock()
			if r, exists := byID[sessionID]; exists {
				r.session.WebhookAttempts = append(r.session.WebhookAttempts, mockpay.WebhookAttempt{
					EventID:       evt.EventID,
					EventType:     evt.EventType,
					AttemptNumber: attemptNum,
					HTTPStatus:    statusPtr,
					DeliveredAt:   time.Now().UTC(),
				})
			}
			mu.Unlock()
		}()
	}

	requireAPIKey := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get(mockpay.HeaderAPIKey) != apiKey {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(mockpay.ProblemDetail{
				Type:   "https://payment-mock.local/problems/unauthorized",
				Title:  "Unauthorized",
				Status: http.StatusUnauthorized,
				Detail: "invalid merchant api key",
			})
			return false
		}
		return true
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "payment-mock-service-stub"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "payment-mock-service-stub"})
	})

	mux.HandleFunc("POST /api/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		if !requireAPIKey(w, r) {
			return
		}
		var req mockpay.CreateSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		idemKey := strings.TrimSpace(r.Header.Get(mockpay.HeaderIdempotencyKey))

		mu.Lock()
		if idemKey != "" {
			if existingID, ok := byIdem[idemKey]; ok {
				sess := byID[existingID].session
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(sess)
				return
			}
		}

		now := time.Now().UTC()
		ttl := req.ExpiresInSeconds
		if ttl <= 0 {
			ttl = 900
		}
		sessionID := fmt.Sprintf("ps_stub_%06d", seq.Add(1))
		sess := mockpay.Session{
			SessionID:       sessionID,
			MerchantID:      "default",
			ProviderProfile: "standard",
			OrderID:         req.OrderID,
			OrderNumber:     req.OrderNumber,
			Status:          "PENDING",
			Amount:          req.Amount,
			CheckoutURL:     httpSrv.URL + "/checkout/" + sessionID,
			ReturnURL:       req.ReturnURL,
			Metadata:        req.Metadata,
			Customer:        req.Customer,
			WebhookAttempts: []mockpay.WebhookAttempt{},
			ExpiresAt:       now.Add(time.Duration(ttl) * time.Second),
			CreatedAt:       now,
		}
		byID[sessionID] = &stubSessionRecord{session: sess, webhook: req.WebhookURL}
		if idemKey != "" {
			byIdem[idemKey] = sessionID
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(sess)
	})

	mux.HandleFunc("GET /api/v1/sessions/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		if !requireAPIKey(w, r) {
			return
		}
		mu.Lock()
		rec, ok := byID[r.PathValue("sessionId")]
		if !ok {
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		sessCopy := rec.session
		sessCopy.WebhookAttempts = append([]mockpay.WebhookAttempt{}, rec.session.WebhookAttempts...)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sessCopy)
	})

	mux.HandleFunc("GET /checkout/{sessionId}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rec, ok := byID[r.PathValue("sessionId")]
		var orderNumber string
		if ok {
			orderNumber = rec.session.OrderNumber
		}
		mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!doctype html><html><body><h1>Mock Payment Simulator</h1><p>%s</p></body></html>", html.EscapeString(orderNumber))
	})

	mux.HandleFunc("POST /api/v1/sessions/{sessionId}/simulate", func(w http.ResponseWriter, r *http.Request) {
		sessionID := r.PathValue("sessionId")
		var req mockpay.SimulateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}

		mu.Lock()
		rec, ok := byID[sessionID]
		if !ok {
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}

		if req.Action == "replay_webhook" {
			evt := rec.lastEvent
			sessCopy := rec.session
			mu.Unlock()
			if evt.EventID == "" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			dispatchWebhook(sessionID, evt)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(mockpay.SimulateResponse{
				Session:            sessCopy,
				TriggeredEventType: evt.EventType,
				RedirectURL:        sessCopy.ReturnURL,
			})
			return
		}

		now := time.Now().UTC()
		var evtType string
		var failReason *string
		switch req.Action {
		case "succeed":
			rec.session.Status = "SUCCEEDED"
			evtType = "payment.succeeded"
		case "issue_virtual_account":
			rec.session.Status = "AWAITING_ACTION"
			evtType = "payment.pending_action"
			rec.session.PaymentInstruction = &mockpay.PaymentInstruction{
				Type:          "atm",
				BankCode:      "822",
				AccountNumber: "1234567890123456",
				ExpiresAt:     rec.session.ExpiresAt,
			}
		case "complete_async_payment":
			rec.session.Status = "SUCCEEDED"
			evtType = "payment.succeeded"
		case "fail_insufficient_funds":
			rec.session.Status = "FAILED"
			evtType = "payment.failed"
			msg := "insufficient_funds"
			failReason = &msg
		case "fail_3ds":
			rec.session.Status = "FAILED"
			evtType = "payment.failed"
			msg := "3ds_failed"
			failReason = &msg
		case "expire":
			rec.session.Status = "EXPIRED"
			evtType = "payment.expired"
		default:
			mu.Unlock()
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}

		evt := mockpay.WebhookEvent{
			EventID:            fmt.Sprintf("evt_stub_%06d", seq.Add(1)),
			EventType:          evtType,
			SessionID:          rec.session.SessionID,
			MerchantID:         rec.session.MerchantID,
			OrderID:            rec.session.OrderID,
			Amount:             rec.session.Amount,
			FailureReason:      failReason,
			PaymentInstruction: rec.session.PaymentInstruction,
			OccurredAt:         now,
		}
		rec.lastEvent = evt
		sessCopy := rec.session
		mu.Unlock()

		dispatchWebhook(sessionID, evt)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(mockpay.SimulateResponse{
			Session:            sessCopy,
			TriggeredEventType: evtType,
			RedirectURL:        sessCopy.ReturnURL,
		})
	})

	mux.HandleFunc("POST /api/v1/refunds", func(w http.ResponseWriter, r *http.Request) {
		if !requireAPIKey(w, r) {
			return
		}
		var req mockpay.RefundRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		mu.Lock()
		rec, ok := byID[req.SessionID]
		if !ok {
			mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		now := time.Now().UTC()
		refundID := fmt.Sprintf("rf_stub_%06d", seq.Add(1))
		rec.session.Status = "REFUNDED"
		evt := mockpay.WebhookEvent{
			EventID:    fmt.Sprintf("evt_stub_%06d", seq.Add(1)),
			EventType:  "refund.succeeded",
			SessionID:  rec.session.SessionID,
			MerchantID: rec.session.MerchantID,
			OrderID:    rec.session.OrderID,
			Amount:     req.Amount,
			RefundID:   refundID,
			OccurredAt: now,
		}
		rec.lastEvent = evt
		mu.Unlock()

		dispatchWebhook(req.SessionID, evt)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(mockpay.RefundRecord{
			RefundID:  refundID,
			SessionID: req.SessionID,
			Status:    "SUCCEEDED",
			Amount:    req.Amount,
			Reason:    req.Reason,
			CreatedAt: now,
		})
	})

	httpSrv = httptest.NewServer(mux)
	t.Cleanup(func() {
		wg.Wait()
		httpSrv.Close()
	})
	return httpSrv
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()

	coreDSN := envOr("COMMERCE_TEST_CORE_DSN", "postgres://commerce:commerce_dev_password@127.0.0.1:5432/commerce_core?sslmode=disable")
	redisURL := envOr("COMMERCE_TEST_REDIS_URL", "redis://127.0.0.1:6379/0")
	minioEndpoint := envOr("COMMERCE_TEST_S3_ENDPOINT", "http://127.0.0.1:9000")
	payMockURL := strings.TrimRight(os.Getenv("COMMERCE_TEST_PAYMENT_MOCK_URL"), "/")
	apiKey := envOr("COMMERCE_TEST_PAYMENT_API_KEY", "dev-merchant-api-key")
	webhookSecret := envOr("COMMERCE_TEST_PAYMENT_WEBHOOK_SECRET", "dev-webhook-hmac-secret")

	corePool, err := platform.NewPostgresPool(ctx, coreDSN)
	if err != nil {
		t.Fatalf("connect core postgres: %v", err)
	}
	redisClient, err := platform.NewRedisClient(ctx, redisURL)
	if err != nil {
		corePool.Close()
		t.Fatalf("connect redis: %v", err)
	}

	if err := db.MigrateCommerceCore(ctx, corePool); err != nil {
		t.Fatalf("migrate commerce_core: %v", err)
	}

	// Clean slate for deterministic tests
	_, err = corePool.Exec(ctx, `TRUNCATE TABLE outbox_events, processed_webhook_events, idempotency_keys, order_items, orders, cart_items, carts, product_skus, products, categories, refresh_tokens, users CASCADE`)
	if err != nil {
		t.Fatalf("truncate core tables: %v", err)
	}
	_ = redisClient.FlushDB(ctx).Err()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	var payURL string
	if payMockURL != "" {
		readyResp, readyErr := http.Get(payMockURL + "/readyz")
		if readyErr != nil {
			t.Fatalf("standalone payment-mock-service not reachable at %s/readyz: %v", payMockURL, readyErr)
		}
		assertStatus(t, readyResp, http.StatusOK)
		_ = readyResp.Body.Close()
		payURL = payMockURL
	} else {
		stub := newMockPaymentStub(t, apiKey, webhookSecret)
		payURL = stub.URL
	}
	payClient := mockpay.NewClient(payURL, apiKey, webhookSecret)

	cfg := config.CoreConfig{
		JWTSecret:             "integration-jwt-secret-key-min-32-bytes",
		AccessTokenTTL:        15 * time.Minute,
		RefreshTokenTTL:       24 * time.Hour,
		S3Endpoint:            minioEndpoint,
		S3PublicURL:           minioEndpoint,
		S3Bucket:              "commerce-media",
		S3AccessKey:           "minioadmin",
		S3SecretKey:           "minioadmin_dev_password",
		S3Region:              "us-east-1",
		PaymentMockBaseURL:    payURL,
		PaymentMockPublicURL:  payURL,
		PaymentMerchantAPIKey: apiKey,
		PaymentWebhookSecret:  webhookSecret,
		WebhookMaxSkew:        5 * time.Minute,
		CORSAllowedOrigins:    []string{"*"},
		ExpirySweepInterval:   30 * time.Second,
		OutboxPollInterval:    5 * time.Second,
		ServiceVersion:        "0.1.0",
		Brand: config.BrandConfig{
			Name:              "Test Atelier",
			Slug:              "test-atelier",
			DefaultCurrency:   "TWD",
			LowStockThreshold: 5,
			PaymentTTLMinutes: 15,
			DefaultReturnURL:  "http://localhost:3000/checkout/result",
		},
	}

	storage, err := app.NewDefaultMinioStorage(ctx, cfg)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Logf("skipping MinIO check in CI without MinIO service: %v", err)
			storage = nil
		} else {
			t.Fatalf("init MinIO storage: %v", err)
		}
	}

	coreSrv := app.BuildCoreServer(cfg, corePool, redisClient, storage, nil, logger)
	coreHTTP := httptest.NewServer(coreSrv.Echo)
	cfg.CoreWebhookURL = coreHTTP.URL + "/api/v1/webhooks/payment"

	// Re-build order service with the actual coreHTTP webhook URL.
	payAdapter := paymentmock.NewAdapter(cfg.PaymentMockBaseURL, cfg.PaymentMockPublicURL, apiKey, webhookSecret, cfg.WebhookMaxSkew)
	coreSrv = app.BuildCoreServer(cfg, corePool, redisClient, storage, payAdapter, logger)
	coreHTTP.Config.Handler = coreSrv.Echo

	// Seed admin directly
	hash, _ := bcrypt.GenerateFromPassword([]byte("Admin1234!"), bcrypt.MinCost)
	_, err = coresql.New(corePool).CreateUser(ctx, coresql.CreateUserParams{
		ID:           platform.NewUUIDv7(),
		Email:        "admin@commerce.local",
		PasswordHash: string(hash),
		DisplayName:  "Admin",
		Role:         "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}

	env := &testEnv{
		ctx:       ctx,
		corePool:  corePool,
		redis:     redisClient,
		coreSrv:   coreSrv,
		coreHTTP:  coreHTTP,
		payURL:    payURL,
		payClient: payClient,
		cfg:       cfg,
	}

	t.Cleanup(func() {
		coreHTTP.Close()
		_ = redisClient.Close()
		corePool.Close()
	})

	loginResp := env.doJSON(t, http.MethodPost, coreHTTP.URL+"/api/v1/auth/login", "", nil, map[string]string{
		"email":    "admin@commerce.local",
		"password": "Admin1234!",
	})
	assertStatus(t, loginResp, http.StatusOK)
	var tok auth.AuthTokenResponse
	decodeJSON(t, loginResp, &tok)
	env.adminToken = tok.AccessToken
	return env
}

func (e *testEnv) doJSON(t *testing.T, method, url, bearer string, headers map[string]string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(e.ctx, method, url, r)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s failed: %v", method, url, err)
	}
	return resp
}

func assertStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("expected status %d, got %d; body=%s", want, resp.StatusCode, string(body))
	}
}

func decodeJSON(t *testing.T, resp *http.Response, dst any) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
		t.Fatalf("decode json failed: %v", err)
	}
}

func (e *testEnv) registerCustomer(t *testing.T, email string) auth.AuthTokenResponse {
	t.Helper()
	resp := e.doJSON(t, http.MethodPost, e.coreHTTP.URL+"/api/v1/auth/register", "", nil, map[string]string{
		"email":       email,
		"password":    "Customer123!",
		"displayName": "Buyer",
	})
	assertStatus(t, resp, http.StatusCreated)
	var tok auth.AuthTokenResponse
	decodeJSON(t, resp, &tok)
	return tok
}

func (e *testEnv) createSampleProduct(t *testing.T, slug, skuCode string, priceMinor int64, stock int32) catalog.ProductDTO {
	t.Helper()
	catResp := e.doJSON(t, http.MethodPost, e.coreHTTP.URL+"/api/v1/admin/categories", e.adminToken, nil, map[string]any{
		"slug":      "cat-" + slug,
		"name":      "Category " + slug,
		"sortOrder": 1,
		"isActive":  true,
	})
	assertStatus(t, catResp, http.StatusCreated)
	var cat catalog.CategoryDTO
	decodeJSON(t, catResp, &cat)

	prodResp := e.doJSON(t, http.MethodPost, e.coreHTTP.URL+"/api/v1/admin/products", e.adminToken, nil, map[string]any{
		"slug":        slug,
		"title":       "Product " + slug,
		"description": "Showcase item " + slug,
		"status":      "active",
		"categoryId":  cat.ID,
		"imageUrls":   []string{},
		"skus": []map[string]any{
			{
				"skuCode":    skuCode,
				"attributes": map[string]string{"color": "Black", "size": "M"},
				"price":      map[string]any{"amountMinor": priceMinor, "currency": "TWD"},
				"stockQty":   stock,
				"isActive":   true,
			},
		},
	})
	assertStatus(t, prodResp, http.StatusCreated)
	var prod catalog.ProductDTO
	decodeJSON(t, prodResp, &prod)
	return prod
}

func (e *testEnv) waitForOrderStatus(t *testing.T, bearer string, orderID uuid.UUID, want string) order.OrderDTO {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp := e.doJSON(t, http.MethodGet, fmt.Sprintf("%s/api/v1/orders/%s", e.coreHTTP.URL, orderID), bearer, nil, nil)
		assertStatus(t, resp, http.StatusOK)
		var dto order.OrderDTO
		decodeJSON(t, resp, &dto)
		if dto.Status == want {
			return dto
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("order %s did not reach status %s in time", orderID, want)
	return order.OrderDTO{}
}

func (e *testEnv) waitForWebhookAttempts(t *testing.T, sessionID string, minCount int) mockpay.Session {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		sess, err := e.payClient.GetSession(e.ctx, sessionID)
		if err == nil && len(sess.WebhookAttempts) >= minCount {
			return sess
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("session %s did not record >= %d webhook attempts in time", sessionID, minCount)
	return mockpay.Session{}
}

func TestPhase2FullEndToEnd(t *testing.T) {
	env := setupEnv(t)

	// BE-M1: Health & Readiness probes
	t.Run("BE-M1_ProbesAndProblemDetail", func(t *testing.T) {
		r1 := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/healthz", "", nil, nil)
		assertStatus(t, r1, http.StatusOK)
		_ = r1.Body.Close()

		r2 := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/readyz", "", nil, nil)
		assertStatus(t, r2, http.StatusOK)
		_ = r2.Body.Close()

		r3 := env.doJSON(t, http.MethodGet, env.payURL+"/healthz", "", nil, nil)
		assertStatus(t, r3, http.StatusOK)
		_ = r3.Body.Close()

		// 404 returns RFC 7807 application/problem+json
		r4 := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/products/does-not-exist", "", nil, nil)
		assertStatus(t, r4, http.StatusNotFound)
		if ct := r4.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("expected RFC 7807 content type, got %q", ct)
		}
		_ = r4.Body.Close()
	})

	// BE-M2: Auth RBAC, Catalog CRUD, MinIO Presigned PUT + Public GET
	t.Run("BE-M2_AuthRBAC_Catalog_MinIO", func(t *testing.T) {
		cust := env.registerCustomer(t, "alice@commerce.local")

		// Duplicate registration -> 409
		dup := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/auth/register", "", nil, map[string]string{
			"email":       "alice@commerce.local",
			"password":    "Customer123!",
			"displayName": "Alice Dup",
		})
		assertStatus(t, dup, http.StatusConflict)
		_ = dup.Body.Close()

		// Refresh rotation works once; old refresh token rejected
		ref1 := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/auth/refresh", "", nil, map[string]string{
			"refreshToken": cust.RefreshToken,
		})
		assertStatus(t, ref1, http.StatusOK)
		var rotated auth.AuthTokenResponse
		decodeJSON(t, ref1, &rotated)

		refOld := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/auth/refresh", "", nil, map[string]string{
			"refreshToken": cust.RefreshToken,
		})
		assertStatus(t, refOld, http.StatusUnauthorized)
		_ = refOld.Body.Close()

		// Customer hitting /admin/* -> 403 ProblemDetail
		forb := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/admin/products", rotated.AccessToken, nil, nil)
		assertStatus(t, forb, http.StatusForbidden)
		if !strings.Contains(forb.Header.Get("Content-Type"), "application/problem+json") {
			t.Fatalf("expected problem+json on 403")
		}
		_ = forb.Body.Close()

		// Admin CRUD + public filter/sort/slug
		p1 := env.createSampleProduct(t, "linen-shirt", "LSH-WHT-M", 1500, 10)
		_ = env.createSampleProduct(t, "wool-coat", "WCT-BLK-L", 4500, 3)

		listResp := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/products?minPrice=1000&maxPrice=2000&sort=price_asc&q=linen", "", nil, nil)
		assertStatus(t, listResp, http.StatusOK)
		var list catalog.ProductListResponse
		decodeJSON(t, listResp, &list)
		if len(list.Items) != 1 || list.Items[0].Slug != p1.Slug {
			t.Fatalf("unexpected filtered products: %+v", list.Items)
		}

		slugResp := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/products/"+p1.Slug, "", nil, nil)
		assertStatus(t, slugResp, http.StatusOK)
		_ = slugResp.Body.Close()

		// MinIO Presign PUT + Public GET verification
		if os.Getenv("CI") == "" {
			presignResp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/admin/media/presign", env.adminToken, nil, map[string]any{
				"filename":    "test-swatch.png",
				"contentType": "image/png",
				"byteSize":    8,
			})
			assertStatus(t, presignResp, http.StatusOK)
			var pr media.PresignResponse
			decodeJSON(t, presignResp, &pr)

			payload := []byte("PNGDATA!")
			putReq, err := http.NewRequestWithContext(env.ctx, http.MethodPut, pr.UploadURL, bytes.NewReader(payload))
			if err != nil {
				t.Fatalf("build presign PUT: %v", err)
			}
			putReq.Header.Set("Content-Type", "image/png")
			putResp, err := http.DefaultClient.Do(putReq)
			if err != nil {
				t.Fatalf("execute presign PUT: %v", err)
			}
			assertStatus(t, putResp, http.StatusOK)
			_ = putResp.Body.Close()

			getResp, err := http.Get(pr.PublicURL)
			if err != nil {
				t.Fatalf("GET publicUrl failed: %v", err)
			}
			assertStatus(t, getResp, http.StatusOK)
			gotBytes, _ := io.ReadAll(getResp.Body)
			_ = getResp.Body.Close()
			if !bytes.Equal(gotBytes, payload) {
				t.Fatalf("uploaded bytes mismatch: got %q want %q", gotBytes, payload)
			}
		}
	})

	// BE-M3: Cart Redis cache + Guest merge + Idempotency + 20 concurrent racing for 5 stock + Outbox worker
	t.Run("BE-M3_Cart_ConcurrencyOversell_Idempotency_Outbox", func(t *testing.T) {
		flash := env.createSampleProduct(t, "limited-drop", "DROP-001", 990, 5)
		skuID := flash.Skus[0].ID

		// Verify cart Redis cache & guest merge
		buyer := env.registerCustomer(t, "merge@commerce.local")
		mergeResp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/cart/merge", buyer.AccessToken, nil, map[string]any{
			"items": []map[string]any{{"skuId": skuID, "quantity": 1}},
		})
		assertStatus(t, mergeResp, http.StatusOK)
		var mergedCart cart.CartDTO
		decodeJSON(t, mergeResp, &mergedCart)
		if len(mergedCart.Items) != 1 || mergedCart.Items[0].Quantity != 1 {
			t.Fatalf("unexpected merged cart: %+v", mergedCart)
		}
		if exists, err := env.redis.Exists(env.ctx, "cart:user:"+buyer.User.ID.String()).Result(); err != nil || exists != 1 {
			t.Fatalf("expected Redis cart cache key to exist, exists=%d err=%v", exists, err)
		}

		// Idempotency test: duplicate Idempotency-Key returns same order without double deduction
		addr := map[string]string{
			"recipientName": "Tester",
			"phone":         "0912345678",
			"postalCode":    "100",
			"city":          "台北市",
			"addressLine":   "信義路一段 1 號",
		}
		idemKey := "idem-key-unique-0001"
		o1Resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", buyer.AccessToken, map[string]string{"Idempotency-Key": idemKey}, map[string]any{"shippingAddress": addr})
		assertStatus(t, o1Resp, http.StatusCreated)
		var o1 order.CreateOrderResponse
		decodeJSON(t, o1Resp, &o1)

		o2Resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", buyer.AccessToken, map[string]string{"Idempotency-Key": idemKey}, map[string]any{"shippingAddress": addr})
		assertStatus(t, o2Resp, http.StatusCreated)
		var o2 order.CreateOrderResponse
		decodeJSON(t, o2Resp, &o2)
		if o1.Order.ID != o2.Order.ID || o1.PaymentSessionID != o2.PaymentSessionID {
			t.Fatalf("idempotency failed: o1=%s o2=%s", o1.Order.ID, o2.Order.ID)
		}

		// Reset stock to exactly 5 for 20 concurrent customers stress test
		if _, err := env.corePool.Exec(env.ctx, `UPDATE product_skus SET stock_qty = 5 WHERE id = $1`, skuID); err != nil {
			t.Fatalf("reset stock: %v", err)
		}

		const racers = 20
		tokens := make([]string, racers)
		for i := range racers {
			tok := env.registerCustomer(t, fmt.Sprintf("racer-%d@commerce.local", i))
			tokens[i] = tok.AccessToken
			put := env.doJSON(t, http.MethodPut, env.coreHTTP.URL+"/api/v1/cart/items", tok.AccessToken, nil, map[string]any{
				"skuId":    skuID,
				"quantity": 1,
			})
			assertStatus(t, put, http.StatusOK)
			_ = put.Body.Close()
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		results := make(chan int, racers)
		for i := range racers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", tokens[idx], map[string]string{
					"Idempotency-Key": fmt.Sprintf("race-idem-%03d", idx),
				}, map[string]any{"shippingAddress": addr})
				results <- resp.StatusCode
				_ = resp.Body.Close()
			}(i)
		}
		close(start)
		wg.Wait()
		close(results)

		var created, conflicts int
		for code := range results {
			switch code {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
				conflicts++
			default:
				t.Errorf("unexpected status during concurrency race: %d", code)
			}
		}
		if created != 5 || conflicts != 15 {
			t.Fatalf("expected exactly 5 created and 15 conflicts, got created=%d conflicts=%d", created, conflicts)
		}

		var remaining int32
		if err := env.corePool.QueryRow(env.ctx, `SELECT stock_qty FROM product_skus WHERE id = $1`, skuID).Scan(&remaining); err != nil {
			t.Fatalf("read remaining stock: %v", err)
		}
		if remaining != 0 {
			t.Fatalf("expected remaining stock 0, got %d", remaining)
		}

		// Outbox worker processes pending events
		processed, err := env.coreSrv.OutboxWorker.ProcessBatch(env.ctx)
		if err != nil || processed == 0 {
			t.Fatalf("expected outbox worker to process events, got processed=%d err=%v", processed, err)
		}
	})

	// BE-M4: Mock Payment Simulator, HMAC Webhook, Replay Idempotency, Forged 401, Async ATM, Failure/Expiry Restock
	t.Run("BE-M4_MockPayment_Webhook_Replay_Restock", func(t *testing.T) {
		item := env.createSampleProduct(t, "ceramic-cup", "CUP-001", 880, 10)
		skuID := item.Skus[0].ID
		buyer := env.registerCustomer(t, "pay@commerce.local")
		addr := map[string]string{
			"recipientName": "Pay Tester",
			"phone":         "0988777666",
			"postalCode":    "106",
			"city":          "台北市",
			"addressLine":   "忠孝東路四段 10 號",
		}

		placeOrder := func(key string, qty int) order.CreateOrderResponse {
			put := env.doJSON(t, http.MethodPut, env.coreHTTP.URL+"/api/v1/cart/items", buyer.AccessToken, nil, map[string]any{
				"skuId": skuID, "quantity": qty,
			})
			assertStatus(t, put, http.StatusOK)
			_ = put.Body.Close()

			resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", buyer.AccessToken, map[string]string{
				"Idempotency-Key": key,
			}, map[string]any{"shippingAddress": addr})
			assertStatus(t, resp, http.StatusCreated)
			var out order.CreateOrderResponse
			decodeJSON(t, resp, &out)
			return out
		}

		// 1. Succeed flow + HTML checkout page + Replay idempotency + Forged signature 401
		ordOK := placeOrder("flow-succeed-0001", 2)

		htmlResp, err := http.Get(ordOK.PaymentCheckoutURL)
		if err != nil {
			t.Fatalf("GET checkout HTML: %v", err)
		}
		assertStatus(t, htmlResp, http.StatusOK)
		htmlBytes, _ := io.ReadAll(htmlResp.Body)
		_ = htmlResp.Body.Close()
		if !strings.Contains(string(htmlBytes), ordOK.Order.OrderNumber) {
			t.Fatalf("checkout HTML missing order number")
		}

		// Forged signature rejected with 401
		forged := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/webhooks/payment", "", map[string]string{
			mockpay.HeaderSignature: "t=1798500000,v1=deadbeef",
			mockpay.HeaderEventID:   "evt_forged_1",
		}, map[string]any{
			"eventId":    "evt_forged_1",
			"eventType":  "payment.succeeded",
			"sessionId":  ordOK.PaymentSessionID,
			"orderId":    ordOK.Order.ID,
			"amount":     ordOK.Order.TotalAmount,
			"occurredAt": time.Now().UTC(),
		})
		assertStatus(t, forged, http.StatusUnauthorized)
		_ = forged.Body.Close()

		if _, err := env.payClient.Simulate(env.ctx, ordOK.PaymentSessionID, mockpay.SimulateRequest{Action: "succeed"}); err != nil {
			t.Fatalf("simulate succeed: %v", err)
		}
		env.waitForOrderStatus(t, buyer.AccessToken, ordOK.Order.ID, order.StatusPaid)

		// Replay webhook returns duplicate=true with 200 ACK
		if _, err := env.payClient.Simulate(env.ctx, ordOK.PaymentSessionID, mockpay.SimulateRequest{Action: "replay_webhook"}); err != nil {
			t.Fatalf("simulate replay_webhook: %v", err)
		}

		// Confirm webhook replay attempt logged in payment-mock-service
		sessDTO := env.waitForWebhookAttempts(t, ordOK.PaymentSessionID, 2)
		if len(sessDTO.WebhookAttempts) < 2 {
			t.Fatalf("expected >= 2 webhook attempts recorded, got %d", len(sessDTO.WebhookAttempts))
		}

		// 2. Async ATM flow: issue_virtual_account (payment.pending_action) keeps PENDING_PAYMENT -> complete_async_payment -> PAID
		ordATM := placeOrder("flow-atm-async-01", 1)
		if _, err := env.payClient.Simulate(env.ctx, ordATM.PaymentSessionID, mockpay.SimulateRequest{Action: "issue_virtual_account"}); err != nil {
			t.Fatalf("simulate issue_virtual_account: %v", err)
		}
		env.waitForWebhookAttempts(t, ordATM.PaymentSessionID, 1)
		atmCheck := env.doJSON(t, http.MethodGet, fmt.Sprintf("%s/api/v1/orders/%s", env.coreHTTP.URL, ordATM.Order.ID), buyer.AccessToken, nil, nil)
		assertStatus(t, atmCheck, http.StatusOK)
		var atmDTO order.OrderDTO
		decodeJSON(t, atmCheck, &atmDTO)
		if atmDTO.Status != order.StatusPendingPayment {
			t.Fatalf("expected order to remain PENDING_PAYMENT after payment.pending_action, got %s", atmDTO.Status)
		}
		if _, err := env.payClient.Simulate(env.ctx, ordATM.PaymentSessionID, mockpay.SimulateRequest{Action: "complete_async_payment"}); err != nil {
			t.Fatalf("simulate complete_async_payment: %v", err)
		}
		env.waitForOrderStatus(t, buyer.AccessToken, ordATM.Order.ID, order.StatusPaid)

		// 3. Failure & Expiry simulations restock SKU
		for _, tc := range []struct {
			key    string
			action string
		}{
			{"flow-fail-funds-1", "fail_insufficient_funds"},
			{"flow-fail-3ds-001", "fail_3ds"},
			{"flow-expire-00001", "expire"},
		} {
			o := placeOrder(tc.key, 1)
			if _, err := env.payClient.Simulate(env.ctx, o.PaymentSessionID, mockpay.SimulateRequest{Action: tc.action}); err != nil {
				t.Fatalf("simulate %s: %v", tc.action, err)
			}
			env.waitForOrderStatus(t, buyer.AccessToken, o.Order.ID, order.StatusCancelled)
		}

		// 4. Auto expiry worker cancels overdue PENDING_PAYMENT order and restocks
		overdue := placeOrder("flow-auto-expire1", 2)
		if _, err := env.corePool.Exec(env.ctx, `UPDATE orders SET expires_at = now() - interval '1 minute' WHERE id = $1`, overdue.Order.ID); err != nil {
			t.Fatalf("backdate expires_at: %v", err)
		}
		cancelled, err := env.coreSrv.Order.CancelExpiredOrders(env.ctx, 10)
		if err != nil || cancelled != 1 {
			t.Fatalf("expected 1 auto-expired order, got %d err=%v", cancelled, err)
		}
		env.waitForOrderStatus(t, buyer.AccessToken, overdue.Order.ID, order.StatusCancelled)

		// Original 10 stock - 2 (succeed) - 1 (ATM succeed) = 7 remaining (all 3 failed/expired + 1 auto-expired restocked)
		var stock int32
		if err := env.corePool.QueryRow(env.ctx, `SELECT stock_qty FROM product_skus WHERE id = $1`, skuID).Scan(&stock); err != nil {
			t.Fatalf("check stock after restocks: %v", err)
		}
		if stock != 7 {
			t.Fatalf("expected stock 7 after failed/expired restocks, got %d", stock)
		}
	})

	// BE-M5: Admin Ship / Cancel / Refund / Dashboard Summary
	t.Run("BE-M5_AdminOperations_And_Summary", func(t *testing.T) {
		item := env.createSampleProduct(t, "admin-item", "ADM-001", 2000, 10)
		skuID := item.Skus[0].ID
		buyer := env.registerCustomer(t, "vip@commerce.local")
		addr := map[string]string{
			"recipientName": "VIP",
			"phone":         "0900111222",
			"postalCode":    "400",
			"city":          "台中市",
			"addressLine":   "台灣大道一段 99 號",
		}

		// Order 1: Paid -> Shipped -> Refunded
		put1 := env.doJSON(t, http.MethodPut, env.coreHTTP.URL+"/api/v1/cart/items", buyer.AccessToken, nil, map[string]any{"skuId": skuID, "quantity": 1})
		assertStatus(t, put1, http.StatusOK)
		_ = put1.Body.Close()
		o1Resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", buyer.AccessToken, map[string]string{"Idempotency-Key": "admin-order-0001"}, map[string]any{"shippingAddress": addr})
		assertStatus(t, o1Resp, http.StatusCreated)
		var o1 order.CreateOrderResponse
		decodeJSON(t, o1Resp, &o1)

		if _, err := env.payClient.Simulate(env.ctx, o1.PaymentSessionID, mockpay.SimulateRequest{Action: "succeed"}); err != nil {
			t.Fatalf("simulate succeed: %v", err)
		}
		env.waitForOrderStatus(t, buyer.AccessToken, o1.Order.ID, order.StatusPaid)

		// Search admin orders by buyer email
		searchResp := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/admin/orders?q=vip@commerce.local", env.adminToken, nil, nil)
		assertStatus(t, searchResp, http.StatusOK)
		var searchList order.OrderListResponse
		decodeJSON(t, searchResp, &searchList)
		if len(searchList.Items) != 1 {
			t.Fatalf("expected 1 order matching vip email, got %d", len(searchList.Items))
		}

		// Dashboard summary before ship
		sumResp := env.doJSON(t, http.MethodGet, env.coreHTTP.URL+"/api/v1/admin/dashboard/summary", env.adminToken, nil, nil)
		assertStatus(t, sumResp, http.StatusOK)
		var sum order.DashboardSummary
		decodeJSON(t, sumResp, &sum)
		if sum.PendingShipmentCount < 1 || sum.PaidRevenue.AmountMinor <= 0 {
			t.Fatalf("unexpected dashboard summary: %+v", sum)
		}

		// Ship
		shipResp := env.doJSON(t, http.MethodPost, fmt.Sprintf("%s/api/v1/admin/orders/%s/ship", env.coreHTTP.URL, o1.Order.ID), env.adminToken, nil, map[string]string{
			"carrier":        "黑貓宅急便",
			"trackingNumber": "MOCK-TRACK-900123",
		})
		assertStatus(t, shipResp, http.StatusOK)
		var shipped order.OrderDTO
		decodeJSON(t, shipResp, &shipped)
		if shipped.Status != order.StatusShipped {
			t.Fatalf("expected SHIPPED, got %s", shipped.Status)
		}

		// Refund -> REFUNDING -> async refund.succeeded webhook -> REFUNDED
		refResp := env.doJSON(t, http.MethodPost, fmt.Sprintf("%s/api/v1/admin/orders/%s/refund", env.coreHTTP.URL, o1.Order.ID), env.adminToken, nil, map[string]string{
			"reason": "買家申請退貨",
		})
		assertStatus(t, refResp, http.StatusOK)
		var refunding order.OrderDTO
		decodeJSON(t, refResp, &refunding)
		if refunding.Status != order.StatusRefunding {
			t.Fatalf("expected REFUNDING, got %s", refunding.Status)
		}
		env.waitForOrderStatus(t, buyer.AccessToken, o1.Order.ID, order.StatusRefunded)

		// Order 2: PENDING_PAYMENT -> Admin Cancel -> CANCELLED + restock
		put2 := env.doJSON(t, http.MethodPut, env.coreHTTP.URL+"/api/v1/cart/items", buyer.AccessToken, nil, map[string]any{"skuId": skuID, "quantity": 2})
		assertStatus(t, put2, http.StatusOK)
		_ = put2.Body.Close()
		o2Resp := env.doJSON(t, http.MethodPost, env.coreHTTP.URL+"/api/v1/orders", buyer.AccessToken, map[string]string{"Idempotency-Key": "admin-order-0002"}, map[string]any{"shippingAddress": addr})
		assertStatus(t, o2Resp, http.StatusCreated)
		var o2 order.CreateOrderResponse
		decodeJSON(t, o2Resp, &o2)

		cancelResp := env.doJSON(t, http.MethodPost, fmt.Sprintf("%s/api/v1/admin/orders/%s/cancel", env.coreHTTP.URL, o2.Order.ID), env.adminToken, nil, map[string]string{"reason": "重複下單"})
		assertStatus(t, cancelResp, http.StatusOK)
		var cancelled order.OrderDTO
		decodeJSON(t, cancelResp, &cancelled)
		if cancelled.Status != order.StatusCancelled {
			t.Fatalf("expected CANCELLED, got %s", cancelled.Status)
		}
	})
}
