package order

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/brionac626/commerce-backend/internal/db/coresql"
	"github.com/brionac626/commerce-backend/internal/modules/cart"
	"github.com/brionac626/commerce-backend/internal/modules/outbox"
	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

// ShippingAddress matches OpenAPI ShippingAddress schema.
type ShippingAddress struct {
	RecipientName string `json:"recipientName"`
	Phone         string `json:"phone"`
	PostalCode    string `json:"postalCode"`
	City          string `json:"city"`
	AddressLine   string `json:"addressLine"`
}

// CreateOrderInput contains checkout request parameters.
type CreateOrderInput struct {
	UserID          uuid.UUID
	IdempotencyKey  string
	ShippingAddress ShippingAddress
	CustomerNote    string
	ReturnURL       string
}

// OrderItemDTO matches OpenAPI OrderItem schema.
type OrderItemDTO struct {
	SkuID        uuid.UUID      `json:"skuId"`
	SkuCode      string         `json:"skuCode"`
	ProductTitle string         `json:"productTitle"`
	UnitPrice    platform.Money `json:"unitPrice"`
	Quantity     int32          `json:"quantity"`
	LineTotal    platform.Money `json:"lineTotal"`
}

// OrderDTO matches OpenAPI Order schema.
type OrderDTO struct {
	ID               uuid.UUID       `json:"id"`
	OrderNumber      string          `json:"orderNumber"`
	UserID           uuid.UUID       `json:"userId"`
	Status           string          `json:"status"`
	TotalAmount      platform.Money  `json:"totalAmount"`
	PaymentSessionID *string         `json:"paymentSessionId"`
	PaymentReference *string         `json:"paymentReference"`
	TrackingNumber   *string         `json:"trackingNumber"`
	Items            []OrderItemDTO  `json:"items"`
	ShippingAddress  ShippingAddress `json:"shippingAddress"`
	CreatedAt        time.Time       `json:"createdAt"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

// CreateOrderResponse matches OpenAPI CreateOrderResponse schema.
type CreateOrderResponse struct {
	Order              OrderDTO `json:"order"`
	PaymentSessionID   string   `json:"paymentSessionId"`
	PaymentCheckoutURL string   `json:"paymentCheckoutUrl"`
}

// OrderListResponse matches OpenAPI OrderListResponse schema.
type OrderListResponse struct {
	Items      []OrderDTO              `json:"items"`
	Pagination platform.PaginationMeta `json:"pagination"`
}

// WebhookAck matches OpenAPI PaymentWebhookEvent 200 ACK response.
type WebhookAck struct {
	Received  bool `json:"received"`
	Duplicate bool `json:"duplicate"`
}

// DashboardSummary matches OpenAPI DashboardSummary schema.
type DashboardSummary struct {
	PaidRevenue          platform.Money      `json:"paidRevenue"`
	TotalOrders          int                 `json:"totalOrders"`
	PendingShipmentCount int                 `json:"pendingShipmentCount"`
	LowStockSkus         []ports.LowStockSku `json:"lowStockSkus"`
}

// Config configures order service behavior.
type Config struct {
	PaymentTTL        time.Duration
	WebhookURL        string
	DefaultReturnURL  string
	DefaultCurrency   string
	LowStockThreshold int32
}

// Service implements checkout transactions, idempotency, order state transitions, webhooks, and admin ops.
type Service struct {
	pool    *pgxpool.Pool
	queries *coresql.Queries
	catalog ports.CatalogService
	cart    *cart.Service
	payment ports.PaymentProvider
	logger  *slog.Logger
	cfg     Config
}

func NewService(
	pool *pgxpool.Pool,
	catalog ports.CatalogService,
	cartSvc *cart.Service,
	payment ports.PaymentProvider,
	logger *slog.Logger,
	cfg Config,
) *Service {
	if cfg.PaymentTTL <= 0 {
		cfg.PaymentTTL = 15 * time.Minute
	}
	if cfg.DefaultCurrency == "" {
		cfg.DefaultCurrency = "TWD"
	}
	if cfg.LowStockThreshold <= 0 {
		cfg.LowStockThreshold = 5
	}
	return &Service{
		pool:    pool,
		queries: coresql.New(pool),
		catalog: catalog,
		cart:    cartSvc,
		payment: payment,
		logger:  logger,
		cfg:     cfg,
	}
}

// CreateOrder performs an idempotent, anti-overselling checkout transaction and starts a payment session.
func (s *Service) CreateOrder(ctx context.Context, input CreateOrderInput) (CreateOrderResponse, error) {
	if err := validateCreateOrderInput(input); err != nil {
		return CreateOrderResponse{}, err
	}

	// Atomically claim the idempotency key for this user.
	claimed, err := s.queries.ClaimIdempotencyKey(ctx, coresql.ClaimIdempotencyKeyParams{
		UserID:    input.UserID,
		Key:       input.IdempotencyKey,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	})
	if err != nil {
		return CreateOrderResponse{}, fmt.Errorf("claim idempotency key: %w", err)
	}
	if claimed == 0 {
		existing, err := s.queries.GetIdempotencyKey(ctx, coresql.GetIdempotencyKeyParams{
			UserID: input.UserID,
			Key:    input.IdempotencyKey,
		})
		if err != nil {
			return CreateOrderResponse{}, fmt.Errorf("get existing idempotency key: %w", err)
		}
		if existing.Status == "completed" && len(existing.ResponseBody) > 0 {
			var cached CreateOrderResponse
			if err := json.Unmarshal(existing.ResponseBody, &cached); err == nil {
				return cached, nil
			}
		}
		return CreateOrderResponse{}, platform.Conflict("idempotency-in-progress", "相同的 Idempotency-Key 正在處理中，請稍後再試")
	}

	// Helper to release claim if order fails before completion.
	releaseClaim := func() {
		_ = s.queries.DeleteIdempotencyKey(context.Background(), coresql.DeleteIdempotencyKeyParams{
			UserID: input.UserID,
			Key:    input.IdempotencyKey,
		})
	}

	orderDTO, err := s.createOrderTx(ctx, input)
	if err != nil {
		releaseClaim()
		return CreateOrderResponse{}, err
	}

	s.cart.InvalidateCache(ctx, input.UserID)

	returnURL := strings.TrimSpace(input.ReturnURL)
	if returnURL == "" {
		returnURL = s.cfg.DefaultReturnURL
	}
	if strings.Contains(returnURL, "?") {
		returnURL = fmt.Sprintf("%s&orderId=%s", returnURL, orderDTO.ID.String())
	} else {
		returnURL = fmt.Sprintf("%s?orderId=%s", returnURL, orderDTO.ID.String())
	}

	sessionOut, err := s.payment.CreateSession(ctx, ports.CreateSessionInput{
		OrderID:          orderDTO.ID.String(),
		OrderNumber:      orderDTO.OrderNumber,
		Amount:           orderDTO.TotalAmount,
		WebhookURL:       s.cfg.WebhookURL,
		ReturnURL:        returnURL,
		ExpiresInSeconds: int(s.cfg.PaymentTTL.Seconds()),
		IdempotencyKey:   "order-" + orderDTO.ID.String(),
		CustomerName:     input.ShippingAddress.RecipientName,
		CustomerPhone:    input.ShippingAddress.Phone,
		Metadata: map[string]string{
			"source":      "commerce-core",
			"orderNumber": orderDTO.OrderNumber,
		},
	})
	if err != nil {
		s.logger.Error("payment session creation failed; compensating order", "order_id", orderDTO.ID, "error", err)
		_ = s.compensateCancelOrder(context.Background(), orderDTO.ID, "payment_session_init_failed")
		releaseClaim()
		return CreateOrderResponse{}, platform.ServiceUnavailable("payment-service-unavailable", "金流服務暫時無法使用，已自動取消訂單並釋放庫存")
	}

	if err := s.queries.SetOrderPaymentSession(ctx, coresql.SetOrderPaymentSessionParams{
		ID:               orderDTO.ID,
		PaymentSessionID: &sessionOut.SessionID,
	}); err != nil {
		return CreateOrderResponse{}, fmt.Errorf("save payment session id: %w", err)
	}
	orderDTO.PaymentSessionID = &sessionOut.SessionID

	resp := CreateOrderResponse{
		Order:              orderDTO,
		PaymentSessionID:   sessionOut.SessionID,
		PaymentCheckoutURL: sessionOut.CheckoutURL,
	}

	rawResp, err := json.Marshal(resp)
	if err == nil {
		_ = s.queries.CompleteIdempotencyKey(ctx, coresql.CompleteIdempotencyKeyParams{
			UserID:       input.UserID,
			Key:          input.IdempotencyKey,
			OrderID:      uuid.NullUUID{UUID: orderDTO.ID, Valid: true},
			ResponseBody: rawResp,
		})
	}

	return resp, nil
}

func (s *Service) createOrderTx(ctx context.Context, input CreateOrderInput) (OrderDTO, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrderDTO{}, fmt.Errorf("begin checkout tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	cartItems, err := s.cart.ListRawItemsTx(ctx, tx, input.UserID)
	if err != nil {
		return OrderDTO{}, fmt.Errorf("load cart items: %w", err)
	}
	if len(cartItems) == 0 {
		return OrderDTO{}, platform.Conflict("cart-empty", "購物車為空，無法建立訂單")
	}

	skuIDs := make([]uuid.UUID, 0, len(cartItems))
	for _, ci := range cartItems {
		skuIDs = append(skuIDs, ci.SkuID)
	}
	// Deterministic ascending order prevents deadlocks under concurrent checkouts.
	sort.Slice(skuIDs, func(i, j int) bool {
		return skuIDs[i].String() < skuIDs[j].String()
	})

	locked, err := s.catalog.LockSkusTx(ctx, tx, skuIDs)
	if err != nil {
		return OrderDTO{}, err
	}

	var totalMinor int64
	currency := s.cfg.DefaultCurrency
	type preparedLine struct {
		snap      ports.SkuSnapshot
		qty       int32
		lineTotal int64
	}
	lines := make([]preparedLine, 0, len(cartItems))

	// Process cart items sorted by SKU ID for consistent locking/updating order.
	sort.Slice(cartItems, func(i, j int) bool {
		return cartItems[i].SkuID.String() < cartItems[j].SkuID.String()
	})

	for _, ci := range cartItems {
		snap, ok := locked[ci.SkuID]
		if !ok || !snap.IsActive || snap.ProductStatus != "active" {
			return OrderDTO{}, platform.Conflict("sku-unavailable", "購物車內含已下架或無效的商品規格")
		}
		if snap.StockQty < ci.Quantity {
			return OrderDTO{}, platform.Conflict("insufficient-stock", fmt.Sprintf("SKU %s 庫存不足，剩餘 %d 件。", snap.SkuCode, snap.StockQty))
		}
		if err := s.catalog.DecrementStockTx(ctx, tx, snap.ID, ci.Quantity); err != nil {
			return OrderDTO{}, fmt.Errorf("decrement stock for %s: %w", snap.SkuCode, err)
		}
		currency = snap.Price.Currency
		lineMinor := snap.Price.AmountMinor * int64(ci.Quantity)
		totalMinor += lineMinor
		lines = append(lines, preparedLine{snap: snap, qty: ci.Quantity, lineTotal: lineMinor})
	}

	addrRaw, err := json.Marshal(input.ShippingAddress)
	if err != nil {
		return OrderDTO{}, fmt.Errorf("marshal shipping address: %w", err)
	}

	orderID := platform.NewUUIDv7()
	orderNumber := formatOrderNumber(time.Now().UTC(), orderID)
	expiresAt := time.Now().UTC().Add(s.cfg.PaymentTTL)

	q := coresql.New(tx)
	orderRow, err := q.CreateOrder(ctx, coresql.CreateOrderParams{
		ID:               orderID,
		OrderNumber:      orderNumber,
		UserID:           input.UserID,
		Status:           StatusPendingPayment,
		TotalAmountMinor: totalMinor,
		Currency:         currency,
		CustomerNote:     strings.TrimSpace(input.CustomerNote),
		ShippingAddress:  addrRaw,
		ExpiresAt:        expiresAt,
	})
	if err != nil {
		return OrderDTO{}, fmt.Errorf("create order: %w", err)
	}

	itemDTOs := make([]OrderItemDTO, 0, len(lines))
	for _, line := range lines {
		oi, err := q.CreateOrderItem(ctx, coresql.CreateOrderItemParams{
			ID:             platform.NewUUIDv7(),
			OrderID:        orderID,
			SkuID:          line.snap.ID,
			SkuCode:        line.snap.SkuCode,
			ProductTitle:   line.snap.ProductTitle,
			UnitPriceMinor: line.snap.Price.AmountMinor,
			Currency:       line.snap.Price.Currency,
			Quantity:       line.qty,
			LineTotalMinor: line.lineTotal,
		})
		if err != nil {
			return OrderDTO{}, fmt.Errorf("create order item: %w", err)
		}
		itemDTOs = append(itemDTOs, toOrderItemDTO(oi))
	}

	if err := s.cart.ClearCartTx(ctx, tx, input.UserID); err != nil {
		return OrderDTO{}, fmt.Errorf("clear cart: %w", err)
	}

	if err := outbox.EnqueueTx(ctx, tx, "order", orderID, "order.created", map[string]any{
		"orderId":     orderID.String(),
		"orderNumber": orderNumber,
		"userId":      input.UserID.String(),
		"amountMinor": totalMinor,
		"currency":    currency,
	}); err != nil {
		return OrderDTO{}, fmt.Errorf("enqueue order.created outbox: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return OrderDTO{}, fmt.Errorf("commit checkout tx: %w", err)
	}

	return toOrderDTO(orderRow, itemDTOs), nil
}

// ListUserOrders returns paginated orders owned by userID.
func (s *Service) ListUserOrders(ctx context.Context, userID uuid.UUID, page, pageSize int) (OrderListResponse, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 50 {
		pageSize = 20
	}
	total, err := s.queries.CountUserOrders(ctx, userID)
	if err != nil {
		return OrderListResponse{}, fmt.Errorf("count user orders: %w", err)
	}
	rows, err := s.queries.ListUserOrders(ctx, coresql.ListUserOrdersParams{
		UserID: userID,
		Limit:  int32(pageSize),
		Offset: int32((page - 1) * pageSize),
	})
	if err != nil {
		return OrderListResponse{}, fmt.Errorf("list user orders: %w", err)
	}
	items, err := s.hydrateOrders(ctx, rows)
	if err != nil {
		return OrderListResponse{}, err
	}
	return OrderListResponse{
		Items:      items,
		Pagination: platform.BuildPagination(page, pageSize, int(total)),
	}, nil
}

// GetUserOrder fetches a single order belonging to userID.
func (s *Service) GetUserOrder(ctx context.Context, userID, orderID uuid.UUID) (OrderDTO, error) {
	row, err := s.queries.GetUserOrderByID(ctx, coresql.GetUserOrderByIDParams{
		ID:     orderID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderDTO{}, platform.NotFound("order-not-found", "找不到指定訂單")
		}
		return OrderDTO{}, fmt.Errorf("get user order: %w", err)
	}
	items, err := s.hydrateOrders(ctx, []coresql.Order{row})
	if err != nil {
		return OrderDTO{}, err
	}
	return items[0], nil
}

// HandlePaymentWebhook verifies HMAC signatures, deduplicates events, and applies state transitions atomically.
func (s *Service) HandlePaymentWebhook(ctx context.Context, rawBody []byte, headers map[string]string) (WebhookAck, error) {
	evt, err := s.payment.VerifyAndParseWebhook(rawBody, headers)
	if err != nil {
		return WebhookAck{}, platform.Unauthorized("invalid-webhook-signature", fmt.Sprintf("Webhook 簽章驗證失敗：%s", err.Error()))
	}

	orderID, err := uuid.Parse(evt.OrderID)
	if err != nil {
		return WebhookAck{}, platform.ValidationError("Webhook orderId 格式不正確")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return WebhookAck{}, fmt.Errorf("begin webhook tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	inserted, err := q.InsertProcessedWebhookEvent(ctx, coresql.InsertProcessedWebhookEventParams{
		EventID:   evt.EventID,
		EventType: evt.EventType,
		OrderID:   orderID,
	})
	if err != nil {
		return WebhookAck{}, fmt.Errorf("record processed webhook event: %w", err)
	}
	if inserted == 0 {
		// Duplicate delivery: ACK idempotently with zero side effects.
		return WebhookAck{Received: true, Duplicate: true}, nil
	}

	ord, err := q.GetOrderByIDForUpdate(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return WebhookAck{}, platform.NotFound("order-not-found", "Webhook 對應的訂單不存在")
		}
		return WebhookAck{}, fmt.Errorf("lock order for webhook: %w", err)
	}

	switch evt.EventType {
	case "payment.succeeded", "payment.captured":
		if ord.Status == StatusPaid {
			break
		}
		if err := ValidateTransition(ord.Status, StatusPaid); err != nil {
			s.logger.Warn("ignoring payment completion webhook for non-pending order", "event_type", evt.EventType, "order_id", ord.ID, "status", ord.Status)
			break
		}
		ref := evt.SessionID
		if _, err := q.UpdateOrderStatus(ctx, coresql.UpdateOrderStatusParams{
			ID:               ord.ID,
			Status:           StatusPaid,
			PaymentReference: &ref,
		}); err != nil {
			return WebhookAck{}, err
		}
		if err := outbox.EnqueueTx(ctx, tx, "order", ord.ID, "order.paid", map[string]any{
			"orderId":          ord.ID.String(),
			"paymentSessionId": evt.SessionID,
			"eventId":          evt.EventID,
		}); err != nil {
			return WebhookAck{}, err
		}

	case "payment.pending_action", "payment.authorized":
		// Intermediate non-terminal state (ATM/CVS instruction issued or manual auth held).
		// Record processed event ID and keep the order in PENDING_PAYMENT to avoid 422 retries.
		s.logger.Info("received intermediate payment webhook", "event_type", evt.EventType, "order_id", ord.ID, "session_id", evt.SessionID, "status", ord.Status)

	case "payment.failed", "payment.expired", "payment.voided":
		if ord.Status == StatusCancelled {
			break
		}
		if err := ValidateTransition(ord.Status, StatusCancelled); err != nil {
			s.logger.Warn("ignoring payment failure/expiry/void for non-pending order", "event_type", evt.EventType, "order_id", ord.ID, "status", ord.Status)
			break
		}
		if err := s.cancelAndRestockTx(ctx, tx, ord.ID, evt.EventType, evt.FailureReason); err != nil {
			return WebhookAck{}, err
		}

	case "refund.succeeded":
		if ord.Status == StatusRefunded {
			break
		}
		if err := ValidateTransition(ord.Status, StatusRefunded); err != nil {
			s.logger.Warn("ignoring refund.succeeded for non-refunding order", "order_id", ord.ID, "status", ord.Status)
			break
		}
		if _, err := q.UpdateOrderStatus(ctx, coresql.UpdateOrderStatusParams{
			ID:     ord.ID,
			Status: StatusRefunded,
		}); err != nil {
			return WebhookAck{}, err
		}
		if err := outbox.EnqueueTx(ctx, tx, "order", ord.ID, "order.refunded", map[string]any{
			"orderId":          ord.ID.String(),
			"paymentSessionId": evt.SessionID,
			"eventId":          evt.EventID,
		}); err != nil {
			return WebhookAck{}, err
		}

	case "refund.failed":
		s.logger.Warn("payment refund failed webhook received", "order_id", ord.ID, "session_id", evt.SessionID, "reason", evt.FailureReason, "status", ord.Status)

	default:
		return WebhookAck{}, platform.ValidationError(fmt.Sprintf("不支援的 Webhook 事件類型：%s", evt.EventType))
	}

	if err := tx.Commit(ctx); err != nil {
		return WebhookAck{}, fmt.Errorf("commit webhook tx: %w", err)
	}
	return WebhookAck{Received: true, Duplicate: false}, nil
}

// CancelExpiredOrders locks and cancels overdue PENDING_PAYMENT orders and restores SKU inventory.
func (s *Service) CancelExpiredOrders(ctx context.Context, batchSize int32) (int, error) {
	if batchSize <= 0 {
		batchSize = 20
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := coresql.New(tx)
	expired, err := q.ListExpiredPendingOrdersForUpdate(ctx, batchSize)
	if err != nil {
		return 0, err
	}
	for _, ord := range expired {
		if err := s.cancelAndRestockTx(ctx, tx, ord.ID, "order.expired", "payment_timeout"); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(expired), nil
}

// ListAdminOrders lists orders across all customers with optional status and orderNumber/email search.
func (s *Service) ListAdminOrders(ctx context.Context, status, query string, page, pageSize int) (OrderListResponse, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	where := make([]string, 0, 2)
	args := make([]any, 0, 4)
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if status != "" {
		if !IsValidStatus(status) {
			return OrderListResponse{}, platform.ValidationError("status 不是有效的訂單狀態")
		}
		where = append(where, fmt.Sprintf("o.status = %s", addArg(status)))
	}
	if q := strings.TrimSpace(query); q != "" {
		p := addArg("%" + q + "%")
		where = append(where, fmt.Sprintf("(o.order_number ILIKE %s OR u.email ILIKE %s)", p, p))
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}

	var total int
	countSQL := fmt.Sprintf("SELECT COUNT(*)::int FROM orders o JOIN users u ON u.id = o.user_id %s", whereSQL)
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return OrderListResponse{}, fmt.Errorf("count admin orders: %w", err)
	}

	limitP := addArg(pageSize)
	offsetP := addArg((page - 1) * pageSize)
	listSQL := fmt.Sprintf(`
		SELECT o.id, o.order_number, o.user_id, o.status, o.total_amount_minor, o.currency,
		       o.payment_session_id, o.payment_reference, o.carrier, o.tracking_number,
		       o.customer_note, o.shipping_address, o.expires_at, o.created_at, o.updated_at
		FROM orders o
		JOIN users u ON u.id = o.user_id
		%s
		ORDER BY o.created_at DESC
		LIMIT %s OFFSET %s`, whereSQL, limitP, offsetP)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return OrderListResponse{}, fmt.Errorf("list admin orders: %w", err)
	}
	defer rows.Close()

	orders := make([]coresql.Order, 0)
	for rows.Next() {
		var o coresql.Order
		if err := rows.Scan(
			&o.ID, &o.OrderNumber, &o.UserID, &o.Status, &o.TotalAmountMinor, &o.Currency,
			&o.PaymentSessionID, &o.PaymentReference, &o.Carrier, &o.TrackingNumber,
			&o.CustomerNote, &o.ShippingAddress, &o.ExpiresAt, &o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return OrderListResponse{}, err
		}
		orders = append(orders, o)
	}
	if err := rows.Err(); err != nil {
		return OrderListResponse{}, err
	}
	items, err := s.hydrateOrders(ctx, orders)
	if err != nil {
		return OrderListResponse{}, err
	}
	return OrderListResponse{
		Items:      items,
		Pagination: platform.BuildPagination(page, pageSize, total),
	}, nil
}

// GetAdminOrder returns any order by ID for admin inspection.
func (s *Service) GetAdminOrder(ctx context.Context, orderID uuid.UUID) (OrderDTO, error) {
	row, err := s.queries.GetOrderByID(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderDTO{}, platform.NotFound("order-not-found", "找不到指定訂單")
		}
		return OrderDTO{}, err
	}
	items, err := s.hydrateOrders(ctx, []coresql.Order{row})
	if err != nil {
		return OrderDTO{}, err
	}
	return items[0], nil
}

// ShipOrder transitions a PAID order to SHIPPED with carrier and tracking metadata.
func (s *Service) ShipOrder(ctx context.Context, orderID uuid.UUID, carrier, trackingNumber string) (OrderDTO, error) {
	carrier = strings.TrimSpace(carrier)
	trackingNumber = strings.TrimSpace(trackingNumber)
	if carrier == "" || trackingNumber == "" {
		return OrderDTO{}, platform.ValidationError("carrier 與 trackingNumber 為必填欄位")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrderDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	ord, err := q.GetOrderByIDForUpdate(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderDTO{}, platform.NotFound("order-not-found", "找不到指定訂單")
		}
		return OrderDTO{}, err
	}
	if err := ValidateTransition(ord.Status, StatusShipped); err != nil {
		return OrderDTO{}, platform.Conflict("invalid-state-transition", err.Error())
	}

	updated, err := q.UpdateOrderStatus(ctx, coresql.UpdateOrderStatusParams{
		ID:             ord.ID,
		Status:         StatusShipped,
		Carrier:        &carrier,
		TrackingNumber: &trackingNumber,
	})
	if err != nil {
		return OrderDTO{}, err
	}
	if err := outbox.EnqueueTx(ctx, tx, "order", ord.ID, "order.shipped", map[string]any{
		"orderId":        ord.ID.String(),
		"carrier":        carrier,
		"trackingNumber": trackingNumber,
	}); err != nil {
		return OrderDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrderDTO{}, err
	}
	items, err := s.hydrateOrders(ctx, []coresql.Order{updated})
	if err != nil {
		return OrderDTO{}, err
	}
	return items[0], nil
}

// CancelOrderByAdmin cancels a PENDING_PAYMENT order and restores SKU stock atomically.
func (s *Service) CancelOrderByAdmin(ctx context.Context, orderID uuid.UUID, reason string) (OrderDTO, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrderDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	ord, err := q.GetOrderByIDForUpdate(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderDTO{}, platform.NotFound("order-not-found", "找不到指定訂單")
		}
		return OrderDTO{}, err
	}
	if err := ValidateTransition(ord.Status, StatusCancelled); err != nil {
		return OrderDTO{}, platform.Conflict("invalid-state-transition", err.Error())
	}
	if err := s.cancelAndRestockTx(ctx, tx, ord.ID, "order.cancelled", reason); err != nil {
		return OrderDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrderDTO{}, err
	}
	return s.GetAdminOrder(ctx, orderID)
}

// RefundOrder transitions a PAID or SHIPPED order to REFUNDING and initiates a refund with PaymentProvider.
func (s *Service) RefundOrder(ctx context.Context, orderID uuid.UUID, reason string) (OrderDTO, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return OrderDTO{}, platform.ValidationError("reason 為必填欄位")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrderDTO{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := coresql.New(tx)

	ord, err := q.GetOrderByIDForUpdate(ctx, orderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderDTO{}, platform.NotFound("order-not-found", "找不到指定訂單")
		}
		return OrderDTO{}, err
	}
	if err := ValidateTransition(ord.Status, StatusRefunding); err != nil {
		return OrderDTO{}, platform.Conflict("invalid-state-transition", err.Error())
	}
	if ord.PaymentSessionID == nil || *ord.PaymentSessionID == "" {
		return OrderDTO{}, platform.Conflict("missing-payment-session", "此訂單缺少金流 Session 紀錄，無法發起退款")
	}

	if err := s.payment.Refund(ctx, ports.RefundInput{
		SessionID: *ord.PaymentSessionID,
		Amount: platform.Money{
			AmountMinor: ord.TotalAmountMinor,
			Currency:    strings.TrimSpace(ord.Currency),
		},
		Reason: reason,
	}); err != nil {
		return OrderDTO{}, platform.ServiceUnavailable("refund-failed", fmt.Sprintf("發起退款失敗：%s", err.Error()))
	}

	updated, err := q.UpdateOrderStatus(ctx, coresql.UpdateOrderStatusParams{
		ID:     ord.ID,
		Status: StatusRefunding,
	})
	if err != nil {
		return OrderDTO{}, err
	}
	if err := outbox.EnqueueTx(ctx, tx, "order", ord.ID, "order.refunding", map[string]any{
		"orderId":   ord.ID.String(),
		"sessionId": *ord.PaymentSessionID,
		"reason":    reason,
	}); err != nil {
		return OrderDTO{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrderDTO{}, err
	}

	items, err := s.hydrateOrders(ctx, []coresql.Order{updated})
	if err != nil {
		return OrderDTO{}, err
	}
	return items[0], nil
}

// GetDashboardSummary aggregates order KPIs and active low-stock SKUs.
func (s *Service) GetDashboardSummary(ctx context.Context) (DashboardSummary, error) {
	stats, err := s.queries.GetOrderStats(ctx)
	if err != nil {
		return DashboardSummary{}, fmt.Errorf("get order stats: %w", err)
	}
	lowStock, err := s.catalog.ListLowStockSkus(ctx, s.cfg.LowStockThreshold)
	if err != nil {
		return DashboardSummary{}, err
	}
	return DashboardSummary{
		PaidRevenue: platform.Money{
			AmountMinor: stats.PaidRevenueMinor,
			Currency:    s.cfg.DefaultCurrency,
		},
		TotalOrders:          int(stats.TotalOrders),
		PendingShipmentCount: int(stats.PendingShipmentCount),
		LowStockSkus:         lowStock,
	}, nil
}

func (s *Service) compensateCancelOrder(ctx context.Context, orderID uuid.UUID, reason string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.cancelAndRestockTx(ctx, tx, orderID, "order.cancelled", reason); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) cancelAndRestockTx(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, eventType, reason string) error {
	q := coresql.New(tx)
	if _, err := q.UpdateOrderStatus(ctx, coresql.UpdateOrderStatusParams{
		ID:     orderID,
		Status: StatusCancelled,
	}); err != nil {
		return err
	}

	items, err := q.ListOrderItemsByOrderIDs(ctx, []uuid.UUID{orderID})
	if err != nil {
		return err
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].SkuID.String() < items[j].SkuID.String()
	})
	for _, item := range items {
		if err := s.catalog.IncrementStockTx(ctx, tx, item.SkuID, item.Quantity); err != nil {
			return err
		}
	}

	return outbox.EnqueueTx(ctx, tx, "order", orderID, eventType, map[string]any{
		"orderId": orderID.String(),
		"reason":  reason,
	})
}

func (s *Service) hydrateOrders(ctx context.Context, rows []coresql.Order) ([]OrderDTO, error) {
	if len(rows) == 0 {
		return []OrderDTO{}, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, o := range rows {
		ids = append(ids, o.ID)
	}
	itemRows, err := s.queries.ListOrderItemsByOrderIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list order items: %w", err)
	}
	itemMap := make(map[uuid.UUID][]OrderItemDTO, len(rows))
	for _, it := range itemRows {
		itemMap[it.OrderID] = append(itemMap[it.OrderID], toOrderItemDTO(it))
	}

	out := make([]OrderDTO, 0, len(rows))
	for _, o := range rows {
		items := itemMap[o.ID]
		if items == nil {
			items = []OrderItemDTO{}
		}
		out = append(out, toOrderDTO(o, items))
	}
	return out, nil
}

func validateCreateOrderInput(input CreateOrderInput) error {
	key := strings.TrimSpace(input.IdempotencyKey)
	if len(key) < 8 || len(key) > 128 {
		return platform.ValidationError("Idempotency-Key Header 長度必須介於 8 與 128 字元之間")
	}
	addr := input.ShippingAddress
	if strings.TrimSpace(addr.RecipientName) == "" ||
		strings.TrimSpace(addr.Phone) == "" ||
		strings.TrimSpace(addr.PostalCode) == "" ||
		strings.TrimSpace(addr.City) == "" ||
		strings.TrimSpace(addr.AddressLine) == "" {
		return platform.ValidationError("shippingAddress 所有欄位皆為必填")
	}
	if len(input.CustomerNote) > 500 {
		return platform.ValidationError("customerNote 長度不可超過 500 字元")
	}
	return nil
}

func formatOrderNumber(now time.Time, id uuid.UUID) string {
	suffix := strings.ToUpper(strings.ReplaceAll(id.String(), "-", ""))
	if len(suffix) > 6 {
		suffix = suffix[len(suffix)-6:]
	}
	return fmt.Sprintf("ORD-%s-%s", now.Format("20060102"), suffix)
}

func toOrderDTO(o coresql.Order, items []OrderItemDTO) OrderDTO {
	var addr ShippingAddress
	_ = json.Unmarshal(o.ShippingAddress, &addr)
	return OrderDTO{
		ID:          o.ID,
		OrderNumber: o.OrderNumber,
		UserID:      o.UserID,
		Status:      o.Status,
		TotalAmount: platform.Money{
			AmountMinor: o.TotalAmountMinor,
			Currency:    strings.TrimSpace(o.Currency),
		},
		PaymentSessionID: o.PaymentSessionID,
		PaymentReference: o.PaymentReference,
		TrackingNumber:   o.TrackingNumber,
		Items:            items,
		ShippingAddress:  addr,
		CreatedAt:        o.CreatedAt,
		UpdatedAt:        o.UpdatedAt,
	}
}

func toOrderItemDTO(it coresql.OrderItem) OrderItemDTO {
	return OrderItemDTO{
		SkuID:        it.SkuID,
		SkuCode:      it.SkuCode,
		ProductTitle: it.ProductTitle,
		UnitPrice: platform.Money{
			AmountMinor: it.UnitPriceMinor,
			Currency:    strings.TrimSpace(it.Currency),
		},
		Quantity: it.Quantity,
		LineTotal: platform.Money{
			AmountMinor: it.LineTotalMinor,
			Currency:    strings.TrimSpace(it.Currency),
		},
	}
}
