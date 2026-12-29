-- +goose Up
CREATE TABLE payment_sessions (
    session_id TEXT PRIMARY KEY,
    order_id UUID NOT NULL,
    order_number TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'SUCCEEDED', 'FAILED', 'EXPIRED', 'REFUNDED')),
    amount_minor BIGINT NOT NULL CHECK (amount_minor >= 0),
    currency CHAR(3) NOT NULL,
    webhook_url TEXT NOT NULL,
    return_url TEXT NOT NULL,
    failure_reason TEXT,
    last_event_id TEXT,
    last_event_type TEXT,
    last_event_payload JSONB,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_payment_sessions_order_id ON payment_sessions(order_id);

CREATE TABLE webhook_attempts (
    id UUID PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES payment_sessions(session_id) ON DELETE CASCADE,
    event_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    attempt_number INT NOT NULL,
    http_status INT,
    error_message TEXT,
    delivered_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_webhook_attempts_session_id ON webhook_attempts(session_id, delivered_at DESC);

CREATE TABLE refund_records (
    refund_id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES payment_sessions(session_id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'SUCCEEDED')),
    amount_minor BIGINT NOT NULL CHECK (amount_minor >= 0),
    currency CHAR(3) NOT NULL,
    reason TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_refund_records_session_id ON refund_records(session_id);

-- +goose Down
DROP TABLE IF EXISTS refund_records;
DROP TABLE IF EXISTS webhook_attempts;
DROP TABLE IF EXISTS payment_sessions;
