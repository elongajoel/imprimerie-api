-- +goose Up
-- +goose StatementBegin
CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    full_name TEXT NOT NULL,
    username TEXT NOT NULL UNIQUE,
    email TEXT UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('ADMIN', 'ACCOUNTANT')),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_admin_requires_email CHECK (role <> 'ADMIN' OR email IS NOT NULL)
);

CREATE TABLE devices (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    name TEXT NOT NULL,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    is_authorized BOOLEAN NOT NULL DEFAULT TRUE,
    last_sync_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE exchange_rates (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    cdf_per_usd INTEGER NOT NULL CHECK (cdf_per_usd > 0),
    effective_date DATE NOT NULL DEFAULT CURRENT_DATE,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_exchange_rates_latest
    ON exchange_rates (effective_date DESC, created_at DESC);

CREATE TABLE business_settings (
    id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    regular_due_days INTEGER NOT NULL DEFAULT 4 CHECK (regular_due_days > 0),
    business_due_days INTEGER NOT NULL DEFAULT 10 CHECK (business_due_days > 0),
    business_credit_limit_usd_cents BIGINT NOT NULL DEFAULT 20000 CHECK (business_credit_limit_usd_cents >= 0),
    updated_by UUID REFERENCES users(id) ON DELETE RESTRICT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO business_settings (id) VALUES (1);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS business_settings;
DROP TABLE IF EXISTS exchange_rates;
DROP TABLE IF EXISTS devices;
DROP TABLE IF EXISTS users;
-- +goose StatementEnd