-- name: CreatePaymentSession :one
INSERT INTO payment_sessions (
    session_id, order_id, order_number, status, amount_minor, currency,
    webhook_url, return_url, expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING session_id, order_id, order_number, status, amount_minor, currency,
          webhook_url, return_url, failure_reason, last_event_id, last_event_type,
          last_event_payload, expires_at, created_at;

-- name: GetPaymentSession :one
SELECT session_id, order_id, order_number, status, amount_minor, currency,
       webhook_url, return_url, failure_reason, last_event_id, last_event_type,
       last_event_payload, expires_at, created_at
FROM payment_sessions
WHERE session_id = $1;

-- name: GetPaymentSessionForUpdate :one
SELECT session_id, order_id, order_number, status, amount_minor, currency,
       webhook_url, return_url, failure_reason, last_event_id, last_event_type,
       last_event_payload, expires_at, created_at
FROM payment_sessions
WHERE session_id = $1
FOR UPDATE;

-- name: UpdatePaymentSessionState :one
UPDATE payment_sessions
SET status = $2,
    failure_reason = $3,
    last_event_id = $4,
    last_event_type = $5,
    last_event_payload = $6
WHERE session_id = $1
RETURNING session_id, order_id, order_number, status, amount_minor, currency,
          webhook_url, return_url, failure_reason, last_event_id, last_event_type,
          last_event_payload, expires_at, created_at;

-- name: InsertWebhookAttempt :one
INSERT INTO webhook_attempts (id, session_id, event_id, event_type, attempt_number, http_status, error_message)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id, session_id, event_id, event_type, attempt_number, http_status, error_message, delivered_at;

-- name: ListWebhookAttempts :many
SELECT id, session_id, event_id, event_type, attempt_number, http_status, error_message, delivered_at
FROM webhook_attempts
WHERE session_id = $1
ORDER BY delivered_at DESC, attempt_number DESC;

-- name: CreateRefundRecord :one
INSERT INTO refund_records (refund_id, session_id, status, amount_minor, currency, reason)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING refund_id, session_id, status, amount_minor, currency, reason, created_at;

-- name: UpdateRefundRecordStatus :exec
UPDATE refund_records
SET status = $2
WHERE refund_id = $1;
