-- +goose Up
-- +goose StatementBegin
CREATE TABLE clients (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    category TEXT NOT NULL CHECK (category IN ('REGULAR', 'BUSINESS')),
    full_name TEXT NOT NULL,
    phone_normalized TEXT UNIQUE,
    contact_details TEXT,
    notes TEXT,
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE SEQUENCE invoice_number_seq START 1;

CREATE TABLE invoices (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    invoice_number TEXT UNIQUE,
    client_id UUID REFERENCES clients(id) ON DELETE RESTRICT,
    client_name_snapshot TEXT NOT NULL,
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    notes TEXT,
    issued_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT
);

CREATE TABLE service_records (
    id UUID PRIMARY KEY DEFAULT uuidv7(),
    reference TEXT NOT NULL UNIQUE,
    client_id UUID REFERENCES clients(id) ON DELETE RESTRICT,
    invoice_id UUID REFERENCES invoices(id) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    quantity INTEGER NOT NULL DEFAULT 1 CHECK (quantity > 0),
    unit_price BIGINT NOT NULL CHECK (unit_price > 0),
    total_amount BIGINT NOT NULL CHECK (total_amount = quantity * unit_price AND total_amount > 0),
    paid_amount BIGINT NOT NULL DEFAULT 0 CHECK (paid_amount >= 0 AND paid_amount <= total_amount),
    currency TEXT NOT NULL CHECK (currency IN ('USD', 'CDF')),
    status TEXT NOT NULL CHECK (status IN ('UNPAID', 'PARTIAL', 'PAID', 'CANCELLED')),
    delivered_at TIMESTAMPTZ,
    due_date DATE,
    sync_status TEXT NOT NULL DEFAULT 'CONFIRMED' CHECK (sync_status IN ('PROVISIONAL', 'CONFIRMED')),
    created_by UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_unpaid_requires_client CHECK (client_id IS NOT NULL OR status IN ('PAID', 'CANCELLED')),
    CONSTRAINT chk_status_matches_paid_amount CHECK (
        (status = 'UNPAID' AND paid_amount = 0) OR
        (status = 'PARTIAL' AND paid_amount > 0 AND paid_amount < total_amount) OR
        (status = 'PAID' AND paid_amount = total_amount) OR
        (status = 'CANCELLED')
    )
);

CREATE INDEX idx_clients_phone ON clients (phone_normalized) WHERE phone_normalized IS NOT NULL;
CREATE INDEX idx_service_records_client_status ON service_records (client_id, status);
CREATE INDEX idx_service_records_overdue ON service_records (due_date) WHERE status IN ('UNPAID', 'PARTIAL');
CREATE INDEX idx_service_records_invoice ON service_records (invoice_id) WHERE invoice_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS service_records;
DROP TABLE IF EXISTS invoices;
DROP SEQUENCE IF EXISTS invoice_number_seq;
DROP TABLE IF EXISTS clients;
-- +goose StatementEnd