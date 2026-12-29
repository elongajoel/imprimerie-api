package treasury

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

func (s *Service) Today() string {
	return time.Now().In(s.Location).Format("2006-01-02")
}

type cashAccount struct {
	ID       string
	Name     string
	Currency string
	IsActive bool
}

func lockAccount(ctx context.Context, tx pgx.Tx, id string) (*cashAccount, error) {
	var a cashAccount
	err := tx.QueryRow(ctx, `
		SELECT id::text, name, currency, is_active
		FROM cash_accounts
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&a.ID, &a.Name, &a.Currency, &a.IsActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la caisse: %w", err)
	}
	return &a, nil
}

func latestExchangeRate(ctx context.Context, tx pgx.Tx) (int64, error) {
	var rate int64
	err := tx.QueryRow(ctx, `
		SELECT cdf_per_usd
		FROM exchange_rates
		ORDER BY effective_date DESC, created_at DESC
		LIMIT 1`,
	).Scan(&rate)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("charger le taux officiel: %w", err)
	}
	return rate, nil
}

// resolveRate renvoie le taux à appliquer : surcharge manuelle si fournie, sinon taux officiel.
func resolveRate(ctx context.Context, tx pgx.Tx, override *int64) (int64, error) {
	if override != nil {
		if *override <= 0 {
			return 0, validationError("exchange_rate doit être un entier strictement positif")
		}
		return *override, nil
	}
	rate, err := latestExchangeRate(ctx, tx)
	if err != nil {
		return 0, err
	}
	if rate <= 0 {
		return 0, ErrNoExchangeRate
	}
	return rate, nil
}

func applyBalance(ctx context.Context, tx pgx.Tx, accountID string, delta int64) error {
	_, err := tx.Exec(ctx, `
		UPDATE cash_accounts
		SET balance_cached = balance_cached + $2, updated_at = NOW()
		WHERE id = $1::uuid`, accountID, delta)
	if err != nil {
		return fmt.Errorf("mettre à jour le solde de la caisse: %w", err)
	}
	return nil
}

func insertCashTx(
	ctx context.Context,
	tx pgx.Tx,
	accountID, direction string,
	amount int64,
	sourceType, sourceID string,
	reverses *string,
	occurredAt *time.Time,
	createdBy string,
) (string, time.Time, error) {
	var (
		id       string
		occurred time.Time
	)
	err := tx.QueryRow(ctx, `
		INSERT INTO cash_transactions
		    (cash_account_id, direction, amount, source_type, source_id, reverses_transaction_id, occurred_at, created_by)
		VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6::uuid, COALESCE($7, NOW()), $8::uuid)
		RETURNING id::text, occurred_at`,
		accountID, direction, amount, sourceType, sourceID, reverses, occurredAt, createdBy,
	).Scan(&id, &occurred)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("écrire le mouvement de caisse: %w", err)
	}
	return id, occurred, nil
}

type serviceState struct {
	ID        string
	Reference string
	ClientID  *string
	Total     int64
	Paid      int64
	Currency  string
	Status    string
}

func lockService(ctx context.Context, tx pgx.Tx, id string) (*serviceState, error) {
	var (
		st       serviceState
		clientID pgtype.Text
	)
	err := tx.QueryRow(ctx, `
		SELECT id::text, reference, client_id::text, total_amount, paid_amount, currency, status
		FROM service_records
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&st.ID, &st.Reference, &clientID, &st.Total, &st.Paid, &st.Currency, &st.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la prestation: %w", err)
	}
	if clientID.Valid {
		st.ClientID = &clientID.String
	}
	return &st, nil
}

func settleService(ctx context.Context, tx pgx.Tx, serviceID string, debtAmount int64) error {
	_, err := tx.Exec(ctx, `
		UPDATE service_records
		SET paid_amount = paid_amount + $2,
		    status = CASE
		        WHEN paid_amount + $2 >= total_amount THEN 'PAID'
		        WHEN paid_amount + $2 > 0 THEN 'PARTIAL'
		        ELSE 'UNPAID'
		    END,
		    updated_at = NOW()
		WHERE id = $1::uuid`, serviceID, debtAmount)
	if err != nil {
		return fmt.Errorf("mettre à jour la prestation: %w", err)
	}
	return nil
}

type advanceState struct {
	ID              string
	ClientID        string
	SourcePaymentID string
	Initial         int64
	Remaining       int64
	Currency        string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func lockAdvance(ctx context.Context, tx pgx.Tx, id string) (*advanceState, error) {
	var a advanceState
	err := tx.QueryRow(ctx, `
		SELECT id::text, client_id::text, source_payment_id::text, initial_amount, remaining_amount, currency, created_at, updated_at
		FROM advances
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&a.ID, &a.ClientID, &a.SourcePaymentID, &a.Initial, &a.Remaining, &a.Currency, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAdvanceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger l'avance: %w", err)
	}
	return &a, nil
}

func writeAudit(
	ctx context.Context,
	tx pgx.Tx,
	actor Actor,
	action, entityType, entityID string,
	before, after any,
	reason *string,
) error {
	beforeJSON, err := marshalOptional(before)
	if err != nil {
		return err
	}
	afterJSON, err := marshalOptional(after)
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO audit_logs
		    (user_id, device_id, action, entity_type, entity_id, before_data, after_data, reason)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid, $6::jsonb, $7::jsonb, $8)`,
		actor.UserID, actor.DeviceID, action, entityType, entityID, beforeJSON, afterJSON, reason,
	)
	if err != nil {
		return fmt.Errorf("écrire le journal d'audit: %w", err)
	}
	return nil
}

func marshalOptional(v any) (*string, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("sérialiser l'audit: %w", err)
	}
	s := string(b)
	return &s, nil
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			hex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !hex {
				return false
			}
		}
	}
	return true
}

func validCurrency(c string) bool {
	return c == "USD" || c == "CDF"
}
