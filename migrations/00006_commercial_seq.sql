-- +goose Up
-- +goose StatementBegin
CREATE SEQUENCE service_reference_seq START 1;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP SEQUENCE IF EXISTS service_reference_seq;
-- +goose StatementEnd
