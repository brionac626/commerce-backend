-- name: InsertOutboxEvent :one
INSERT INTO outbox_events (id, aggregate_type, aggregate_id, event_type, payload)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, aggregate_type, aggregate_id, event_type, payload, status, attempts, next_retry_at, last_error, created_at, sent_at;

-- name: ClaimPendingOutboxEvents :many
SELECT id, aggregate_type, aggregate_id, event_type, payload, status, attempts, next_retry_at, last_error, created_at, sent_at
FROM outbox_events
WHERE status = 'pending' AND next_retry_at <= now()
ORDER BY created_at ASC
LIMIT $1
FOR UPDATE SKIP LOCKED;

-- name: MarkOutboxEventSent :exec
UPDATE outbox_events
SET status = 'sent',
    attempts = attempts + 1,
    sent_at = now(),
    last_error = NULL
WHERE id = $1;

-- name: MarkOutboxEventRetry :exec
UPDATE outbox_events
SET status = CASE WHEN attempts + 1 >= $2 THEN 'failed' ELSE 'pending' END,
    attempts = attempts + 1,
    next_retry_at = $3,
    last_error = $4
WHERE id = $1;
