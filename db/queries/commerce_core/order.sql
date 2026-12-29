-- name: ClaimIdempotencyKey :execrows
INSERT INTO idempotency_keys (user_id, key, status, expires_at)
VALUES ($1, $2, 'in_progress', $3)
ON CONFLICT (user_id, key) DO NOTHING;

-- name: GetIdempotencyKey :one
SELECT user_id, key, order_id, status, response_body, expires_at, created_at
FROM idempotency_keys
WHERE user_id = $1 AND key = $2;

-- name: CompleteIdempotencyKey :exec
UPDATE idempotency_keys
SET status = 'completed',
    order_id = $3,
    response_body = $4
WHERE user_id = $1 AND key = $2;

-- name: DeleteIdempotencyKey :exec
DELETE FROM idempotency_keys
WHERE user_id = $1 AND key = $2;

-- name: CreateOrder :one
INSERT INTO orders (
    id, order_number, user_id, status, total_amount_minor, currency,
    customer_note, shipping_address, expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, order_number, user_id, status, total_amount_minor, currency,
          payment_session_id, payment_reference, carrier, tracking_number,
          customer_note, shipping_address, expires_at, created_at, updated_at;

-- name: CreateOrderItem :one
INSERT INTO order_items (
    id, order_id, sku_id, sku_code, product_title,
    unit_price_minor, currency, quantity, line_total_minor
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, order_id, sku_id, sku_code, product_title,
          unit_price_minor, currency, quantity, line_total_minor;

-- name: SetOrderPaymentSession :exec
UPDATE orders
SET payment_session_id = $2, updated_at = now()
WHERE id = $1;

-- name: GetOrderByID :one
SELECT id, order_number, user_id, status, total_amount_minor, currency,
       payment_session_id, payment_reference, carrier, tracking_number,
       customer_note, shipping_address, expires_at, created_at, updated_at
FROM orders
WHERE id = $1;

-- name: GetOrderByIDForUpdate :one
SELECT id, order_number, user_id, status, total_amount_minor, currency,
       payment_session_id, payment_reference, carrier, tracking_number,
       customer_note, shipping_address, expires_at, created_at, updated_at
FROM orders
WHERE id = $1
FOR UPDATE;

-- name: GetUserOrderByID :one
SELECT id, order_number, user_id, status, total_amount_minor, currency,
       payment_session_id, payment_reference, carrier, tracking_number,
       customer_note, shipping_address, expires_at, created_at, updated_at
FROM orders
WHERE id = $1 AND user_id = $2;

-- name: ListUserOrders :many
SELECT id, order_number, user_id, status, total_amount_minor, currency,
       payment_session_id, payment_reference, carrier, tracking_number,
       customer_note, shipping_address, expires_at, created_at, updated_at
FROM orders
WHERE user_id = $1
ORDER BY created_at DESC
LIMIT $2 OFFSET $3;

-- name: CountUserOrders :one
SELECT COUNT(*)::int FROM orders WHERE user_id = $1;

-- name: ListOrderItemsByOrderIDs :many
SELECT id, order_id, sku_id, sku_code, product_title,
       unit_price_minor, currency, quantity, line_total_minor
FROM order_items
WHERE order_id = ANY($1::uuid[])
ORDER BY sku_code ASC;

-- name: UpdateOrderStatus :one
UPDATE orders
SET status = $2,
    payment_reference = COALESCE($3, payment_reference),
    carrier = COALESCE($4, carrier),
    tracking_number = COALESCE($5, tracking_number),
    updated_at = now()
WHERE id = $1
RETURNING id, order_number, user_id, status, total_amount_minor, currency,
          payment_session_id, payment_reference, carrier, tracking_number,
          customer_note, shipping_address, expires_at, created_at, updated_at;

-- name: ListExpiredPendingOrdersForUpdate :many
SELECT id, order_number, user_id, status, total_amount_minor, currency,
       payment_session_id, payment_reference, carrier, tracking_number,
       customer_note, shipping_address, expires_at, created_at, updated_at
FROM orders
WHERE status = 'PENDING_PAYMENT' AND expires_at <= now()
ORDER BY expires_at ASC
LIMIT $1
FOR UPDATE SKIP LOCKED;

-- name: InsertProcessedWebhookEvent :execrows
INSERT INTO processed_webhook_events (event_id, event_type, order_id)
VALUES ($1, $2, $3)
ON CONFLICT (event_id) DO NOTHING;

-- name: GetOrderStats :one
SELECT
    COALESCE(SUM(CASE WHEN status IN ('PAID', 'SHIPPED', 'COMPLETED') THEN total_amount_minor ELSE 0 END), 0)::bigint AS paid_revenue_minor,
    COUNT(*)::int AS total_orders,
    COUNT(*) FILTER (WHERE status = 'PAID')::int AS pending_shipment_count
FROM orders;
