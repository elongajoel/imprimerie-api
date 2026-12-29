-- +goose Up
-- +goose StatementBegin
CREATE TABLE approval_requests (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    request_type TEXT NOT NULL CHECK (request_type IN (
        'REGULAR_CREDIT_OVERRIDE', 'BUSINESS_LIMIT_OVERRIDE', 'ADVANCE_REFUND'
    )),
    client_id UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    service_record_id UUID REFERENCES service_records(id) ON DELETE RESTRICT,
    advance_id UUID REFERENCES advances(id) ON DELETE RESTRICT,
    requested_amount BIGINT NOT NULL CHECK (requested_amount > 0),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    reason TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'APPROVED', 'REJECTED')),
    requested_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reviewed_by UUID REFERENCES users(id) ON DELETE RESTRICT,
    review_note TEXT,
    reviewed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_review_consistency CHECK (
        (status = 'PENDING' AND reviewed_by IS NULL) OR
        (status IN ('APPROVED', 'REJECTED') AND reviewed_by IS NOT NULL AND reviewed_at IS NOT NULL)
    )
);

ALTER TABLE advance_movements
    ADD CONSTRAINT fk_advance_movements_approval
    FOREIGN KEY (approval_request_id) REFERENCES approval_requests(id) ON DELETE RESTRICT;

CREATE TABLE credit_exceptions (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    approval_request_id UUID NOT NULL UNIQUE REFERENCES approval_requests(id) ON DELETE RESTRICT,
    client_id UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    service_record_id UUID REFERENCES service_records(id) ON DELETE RESTRICT,
    existing_debt_usd_cents BIGINT NOT NULL,
    overflow_amount_usd_cents BIGINT NOT NULL CHECK (overflow_amount_usd_cents >= 0),
    exchange_rate_used INTEGER NOT NULL CHECK (exchange_rate_used > 0),
    approved_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    approved_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE daily_closings (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    closing_date DATE NOT NULL,
    cash_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    opening_balance BIGINT NOT NULL,
    total_in BIGINT NOT NULL DEFAULT 0 CHECK (total_in >= 0),
    total_out BIGINT NOT NULL DEFAULT 0 CHECK (total_out >= 0),
    theoretical_balance BIGINT NOT NULL CHECK (theoretical_balance = opening_balance + total_in - total_out),
    actual_counted_balance BIGINT NOT NULL,
    discrepancy BIGINT NOT NULL CHECK (discrepancy = actual_counted_balance - theoretical_balance),
    discrepancy_note TEXT,
    status TEXT NOT NULL DEFAULT 'PROVISIONAL' CHECK (status IN ('PROVISIONAL', 'FINALIZED', 'SUPERSEDED')),
    corrects_closing_id UUID REFERENCES daily_closings(id) ON DELETE RESTRICT,
    closed_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX uq_active_daily_closing
    ON daily_closings (closing_date, cash_account_id)
    WHERE status <> 'SUPERSEDED';

CREATE TABLE notifications (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    recipient_user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    notification_type TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    reference_type TEXT,
    reference_id UUID,
    status TEXT NOT NULL DEFAULT 'UNREAD' CHECK (status IN ('UNREAD', 'READ', 'PROCESSED')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    read_at TIMESTAMPTZ,
    processed_at TIMESTAMPTZ
);

CREATE TABLE reminders (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    client_id UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    total_due_amount BIGINT NOT NULL CHECK (total_due_amount > 0),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    service_references TEXT[] NOT NULL,
    message_text TEXT NOT NULL,
    confirmed_sent BOOLEAN NOT NULL DEFAULT FALSE,
    sent_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE audit_logs (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    device_id UUID REFERENCES devices(id) ON DELETE RESTRICT,
    action TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id UUID NOT NULL,
    before_data JSONB,
    after_data JSONB,
    reason TEXT,
    approval_request_id UUID REFERENCES approval_requests(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE sync_operations (
    operation_id UUID PRIMARY KEY,
    device_id UUID NOT NULL REFERENCES devices(id) ON DELETE RESTRICT,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    operation_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('APPLIED', 'CONFLICT', 'REJECTED')),
    server_error TEXT,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processed_at TIMESTAMPTZ
);

CREATE TABLE sync_conflicts (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    sync_operation_id UUID NOT NULL REFERENCES sync_operations(operation_id) ON DELETE RESTRICT,
    entity_type TEXT NOT NULL,
    entity_id UUID NOT NULL,
    conflict_reason TEXT NOT NULL,
    client_snapshot JSONB NOT NULL,
    server_snapshot JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN', 'RESOLVED', 'DISMISSED')),
    resolved_by UUID REFERENCES users(id) ON DELETE RESTRICT,
    resolution_note TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at TIMESTAMPTZ
);

CREATE INDEX idx_approval_requests_pending ON approval_requests (created_at DESC) WHERE status = 'PENDING';
CREATE INDEX idx_notifications_unread ON notifications (recipient_user_id, created_at DESC) WHERE status = 'UNREAD';
CREATE INDEX idx_audit_logs_entity ON audit_logs (entity_type, entity_id, created_at DESC);
CREATE INDEX idx_sync_conflicts_open ON sync_conflicts (created_at DESC) WHERE status = 'OPEN';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS sync_conflicts;
DROP TABLE IF EXISTS sync_operations;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS reminders;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS daily_closings;
DROP TABLE IF EXISTS credit_exceptions;
ALTER TABLE advance_movements DROP CONSTRAINT IF EXISTS fk_advance_movements_approval;
DROP TABLE IF EXISTS approval_requests;
-- +goose StatementEnd