-- +goose Up
-- +goose StatementBegin
CREATE TABLE cash_accounts (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    name TEXT NOT NULL UNIQUE,
    account_type TEXT NOT NULL CHECK (account_type IN ('CASH', 'MOBILE_MONEY', 'BANK')),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    balance_cached BIGINT NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    client_id UUID REFERENCES clients(id) ON DELETE RESTRICT,
    cash_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    received_amount BIGINT NOT NULL CHECK (received_amount > 0),
    received_currency TEXT NOT NULL CHECK (received_currency IN ('USD', 'CDF')),
    exchange_rate_applied INTEGER CHECK (exchange_rate_applied IS NULL OR exchange_rate_applied > 0),
    status TEXT NOT NULL DEFAULT 'VALID' CHECK (status IN ('VALID', 'REVERSED')),
    reversed_at TIMESTAMPTZ,
    reversed_by UUID REFERENCES users(id) ON DELETE RESTRICT,
    reversal_reason TEXT,
    sync_status TEXT NOT NULL DEFAULT 'CONFIRMED' CHECK (sync_status IN ('PROVISIONAL', 'CONFIRMED')),
    paid_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE payment_allocations (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    payment_id UUID NOT NULL REFERENCES payments(id) ON DELETE RESTRICT,
    service_record_id UUID NOT NULL REFERENCES service_records(id) ON DELETE RESTRICT,
    debt_settled_amount BIGINT NOT NULL CHECK (debt_settled_amount > 0),
    debt_currency TEXT NOT NULL CHECK (debt_currency IN ('USD', 'CDF')),
    received_portion_amount BIGINT NOT NULL CHECK (received_portion_amount > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (payment_id, service_record_id)
);

CREATE TABLE advances (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    client_id UUID NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    source_payment_id UUID NOT NULL UNIQUE REFERENCES payments(id) ON DELETE RESTRICT,
    initial_amount BIGINT NOT NULL CHECK (initial_amount > 0),
    remaining_amount BIGINT NOT NULL CHECK (remaining_amount >= 0 AND remaining_amount <= initial_amount),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE advance_movements (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    advance_id UUID NOT NULL REFERENCES advances(id) ON DELETE RESTRICT,
    movement_type TEXT NOT NULL CHECK (movement_type IN ('USE_ON_SERVICE', 'REFUND', 'REVERSAL')),
    advance_amount_used BIGINT NOT NULL CHECK (advance_amount_used > 0),
    service_record_id UUID REFERENCES service_records(id) ON DELETE RESTRICT,
    debt_settled_amount BIGINT CHECK (debt_settled_amount IS NULL OR debt_settled_amount > 0),
    debt_currency TEXT CHECK (debt_currency IS NULL OR debt_currency IN ('USD', 'CDF')),
    exchange_rate_applied INTEGER CHECK (exchange_rate_applied IS NULL OR exchange_rate_applied > 0),
    cash_account_id UUID REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    approval_request_id UUID,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_use_on_service_fields CHECK (
        movement_type <> 'USE_ON_SERVICE' OR
        (service_record_id IS NOT NULL AND debt_settled_amount IS NOT NULL AND debt_currency IS NOT NULL)
    ),
    CONSTRAINT chk_refund_requires_approval_and_cash CHECK (
        movement_type <> 'REFUND' OR
        (approval_request_id IS NOT NULL AND cash_account_id IS NOT NULL)
    )
);

CREATE TABLE expenses (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    category TEXT NOT NULL CHECK (category IN (
        'PAPER_CONSUMABLES', 'ELECTRICITY', 'TRANSPORT', 'MAINTENANCE', 'SALARIES', 'OTHER'
    )),
    description TEXT NOT NULL,
    amount BIGINT NOT NULL CHECK (amount > 0),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    cash_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    receipt_reference TEXT,
    status TEXT NOT NULL DEFAULT 'VALID' CHECK (status IN ('VALID', 'REVERSED')),
    sync_status TEXT NOT NULL DEFAULT 'CONFIRMED' CHECK (sync_status IN ('PROVISIONAL', 'CONFIRMED')),
    spent_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE cash_transfers (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    from_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    to_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    amount_out BIGINT NOT NULL CHECK (amount_out > 0),
    amount_in BIGINT NOT NULL CHECK (amount_in > 0),
    exchange_rate_applied INTEGER CHECK (exchange_rate_applied IS NULL OR exchange_rate_applied > 0),
    note TEXT,
    transferred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    CONSTRAINT chk_different_accounts CHECK (from_account_id <> to_account_id)
);

CREATE TABLE cash_transactions (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    cash_account_id UUID NOT NULL REFERENCES cash_accounts(id) ON DELETE RESTRICT,
    direction TEXT NOT NULL CHECK (direction IN ('IN', 'OUT')),
    amount BIGINT NOT NULL CHECK (amount > 0),
    source_type TEXT NOT NULL CHECK (source_type IN (
        'PAYMENT', 'EXPENSE', 'TRANSFER_IN', 'TRANSFER_OUT', 'ADVANCE_REFUND', 'REVERSAL'
    )),
    source_id UUID NOT NULL,
    reverses_transaction_id UUID REFERENCES cash_transactions(id) ON DELETE RESTRICT,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT
);

CREATE INDEX idx_payments_client_date ON payments (client_id, paid_at DESC);
CREATE INDEX idx_allocations_service ON payment_allocations (service_record_id);
CREATE INDEX idx_advances_client_available ON advances (client_id) WHERE remaining_amount > 0;
CREATE INDEX idx_expenses_date ON expenses (spent_at DESC);
CREATE INDEX idx_cash_transactions_account_date ON cash_transactions (cash_account_id, occurred_at DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS cash_transactions;
DROP TABLE IF EXISTS cash_transfers;
DROP TABLE IF EXISTS expenses;
DROP TABLE IF EXISTS advance_movements;
DROP TABLE IF EXISTS advances;
DROP TABLE IF EXISTS payment_allocations;
DROP TABLE IF EXISTS payments;
DROP TABLE IF EXISTS cash_accounts;
-- +goose StatementEnd