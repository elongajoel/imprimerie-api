package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func (s *Service) Pull(ctx context.Context, since time.Time, userID string, limit int) (*PullResponse, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	cursor := time.Now().UTC()

	res, err := s.pullTable(ctx, `
		SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
			SELECT id::text, category, full_name, phone_normalized, contact_details, notes,
			       created_at, updated_at
			FROM clients WHERE updated_at > $1 ORDER BY updated_at LIMIT $2
		) t`, since, limit)
	if err != nil {
		return nil, err
	}
	out := &PullResponse{Cursor: cursor, Clients: res}

	tables := []struct {
		dest *json.RawMessage
		sql  string
	}{
		{&out.ServiceRecords, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, reference, client_id::text, invoice_id::text, description, quantity,
				       unit_price, total_amount, paid_amount, currency, status, delivered_at, due_date,
				       sync_status, created_at, updated_at
				FROM service_records WHERE updated_at > $1 ORDER BY updated_at LIMIT $2
			) t`},
		{&out.Payments, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, client_id::text, cash_account_id::text, received_amount,
				       received_currency, exchange_rate_applied, status, sync_status, paid_at,
				       reversed_at, reversal_reason, created_at
				FROM payments
				WHERE created_at > $1 OR COALESCE(reversed_at, 'epoch'::timestamptz) > $1
				ORDER BY created_at LIMIT $2
			) t`},
		{&out.Advances, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, client_id::text, source_payment_id::text, initial_amount,
				       remaining_amount, currency, created_at, updated_at
				FROM advances WHERE updated_at > $1 ORDER BY updated_at LIMIT $2
			) t`},
		{&out.Expenses, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, category, description, amount, currency, cash_account_id::text,
				       receipt_reference, status, sync_status, spent_at, created_at
				FROM expenses WHERE created_at > $1 ORDER BY created_at LIMIT $2
			) t`},
		{&out.CashAccounts, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, name, account_type, currency, balance_cached, is_active,
				       created_at, updated_at
				FROM cash_accounts WHERE updated_at > $1 ORDER BY updated_at LIMIT $2
			) t`},
		{&out.ExchangeRates, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, cdf_per_usd, effective_date, created_at
				FROM exchange_rates WHERE created_at > $1 ORDER BY created_at LIMIT $2
			) t`},
		{&out.ApprovalRequests, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, request_type, client_id::text, service_record_id::text, advance_id::text,
				       requested_amount, currency, reason, status, requested_by::text, reviewed_by::text,
				       review_note, reviewed_at, created_at
				FROM approval_requests
				WHERE created_at > $1 OR COALESCE(reviewed_at, 'epoch'::timestamptz) > $1
				ORDER BY created_at LIMIT $2
			) t`},
		{&out.DailyClosings, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, closing_date, cash_account_id::text, opening_balance, total_in,
				       total_out, theoretical_balance, actual_counted_balance, discrepancy,
				       discrepancy_note, status, corrects_closing_id::text, created_at
				FROM daily_closings WHERE created_at > $1 ORDER BY created_at LIMIT $2
			) t`},
		{&out.Reminders, `
			SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
				SELECT id::text, client_id::text, total_due_amount, currency, service_references,
				       message_text, confirmed_sent, created_at
				FROM reminders WHERE created_at > $1 ORDER BY created_at LIMIT $2
			) t`},
	}
	for _, t := range tables {
		raw, err := s.pullTable(ctx, t.sql, since, limit)
		if err != nil {
			return nil, err
		}
		*t.dest = raw
	}

	raw, err := s.pullTable(ctx, `
		SELECT COALESCE(json_agg(row_to_json(t)), '[]'::json) FROM (
			SELECT id::text, notification_type, title, body, reference_type, reference_id::text,
			       status, created_at, read_at, processed_at
			FROM notifications
			WHERE recipient_user_id = $2::uuid AND created_at > $1
			ORDER BY created_at LIMIT $3
		) t`, since, userID, limit)
	if err != nil {
		return nil, err
	}
	out.Notifications = raw

	return out, nil
}

func (s *Service) pullTable(ctx context.Context, query string, args ...any) (json.RawMessage, error) {
	var raw []byte
	if err := s.Pool.QueryRow(ctx, query, args...).Scan(&raw); err != nil {
		return nil, fmt.Errorf("lire le delta de synchronisation: %w", err)
	}
	if len(raw) == 0 {
		return json.RawMessage("[]"), nil
	}
	return json.RawMessage(raw), nil
}
