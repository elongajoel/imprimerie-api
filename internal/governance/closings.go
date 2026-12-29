package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) CreateClosing(ctx context.Context, in CreateClosingInput, actor Actor) (*DailyClosing, error) {
	if !isUUID(in.CashAccountID) {
		return nil, validationError("cash_account_id invalide")
	}
	start, end, err := s.todayRange(in.ClosingDate)
	if err != nil {
		return nil, err
	}
	now := time.Now().In(s.Location)
	if start.After(now) {
		return nil, validationError("la date de clôture ne peut pas être dans le futur")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var isActive bool
	err = tx.QueryRow(ctx, `
		SELECT is_active FROM cash_accounts WHERE id = $1::uuid FOR UPDATE`, in.CashAccountID,
	).Scan(&isActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la caisse: %w", err)
	}
	if !isActive {
		return nil, validationError("cette caisse est désactivée")
	}

	var opening, totalIn, totalOut int64
	err = tx.QueryRow(ctx, `
		SELECT
		    COALESCE(SUM(CASE WHEN direction = 'IN' THEN amount ELSE -amount END) FILTER (WHERE occurred_at < $2), 0),
		    COALESCE(SUM(amount) FILTER (WHERE direction = 'IN' AND occurred_at >= $2 AND occurred_at < $3), 0),
		    COALESCE(SUM(amount) FILTER (WHERE direction = 'OUT' AND occurred_at >= $2 AND occurred_at < $3), 0)
		FROM cash_transactions
		WHERE cash_account_id = $1::uuid`, in.CashAccountID, start, end,
	).Scan(&opening, &totalIn, &totalOut)
	if err != nil {
		return nil, fmt.Errorf("calculer les totaux de caisse: %w", err)
	}

	theoretical := opening + totalIn - totalOut
	discrepancy := in.ActualCountedBalance - theoretical
	note := strings.TrimSpace(in.DiscrepancyNote)
	var noteTx pgtype.Text
	if note != "" {
		noteTx = pgtype.Text{String: note, Valid: true}
	}
	if discrepancy != 0 && note == "" {
		return nil, validationError("un écart constaté exige une note explicative")
	}

	var provisional bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (
		    SELECT 1 FROM payments
		    WHERE cash_account_id = $1::uuid AND paid_at >= $2 AND paid_at < $3 AND sync_status = 'PROVISIONAL'
		) OR EXISTS (
		    SELECT 1 FROM expenses
		    WHERE cash_account_id = $1::uuid AND spent_at >= $2 AND spent_at < $3 AND sync_status = 'PROVISIONAL'
		)`, in.CashAccountID, start, end,
	).Scan(&provisional)
	if err != nil {
		return nil, fmt.Errorf("détecter les opérations en attente: %w", err)
	}
	status := "FINALIZED"
	if provisional {
		status = "PROVISIONAL"
	}

	var closingID string
	err = tx.QueryRow(ctx, `
		INSERT INTO daily_closings
		    (closing_date, cash_account_id, opening_balance, total_in, total_out, theoretical_balance,
		     actual_counted_balance, discrepancy, discrepancy_note, status, closed_by)
		VALUES ($1::date, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::uuid)
		RETURNING id::text`,
		in.ClosingDate, in.CashAccountID, opening, totalIn, totalOut, theoretical,
		in.ActualCountedBalance, discrepancy, noteTx, status, actor.UserID,
	).Scan(&closingID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, ErrClosingExists
	}
	if err != nil {
		return nil, fmt.Errorf("enregistrer la clôture: %w", err)
	}

	if err := s.writeAudit(ctx, tx, actor, "CLOSING_CREATED", "daily_closings", closingID,
		nil, map[string]any{
			"closing_date":           in.ClosingDate,
			"cash_account_id":        in.CashAccountID,
			"theoretical_balance":    theoretical,
			"actual_counted_balance": in.ActualCountedBalance,
			"discrepancy":            discrepancy,
			"status":                 status,
		}, &note, nil); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la clôture: %w", err)
	}

	return s.GetClosing(ctx, closingID)
}

func (s *Service) GetClosing(ctx context.Context, id string) (*DailyClosing, error) {
	c, err := scanClosing(s.Pool.QueryRow(ctx, closingSelect+` WHERE dc.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrClosingNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la clôture: %w", err)
	}
	return c, nil
}

const closingSelect = `
	SELECT dc.id::text, to_char(dc.closing_date, 'YYYY-MM-DD'), dc.cash_account_id::text,
	       ca.name, ca.currency, dc.opening_balance, dc.total_in, dc.total_out,
	       dc.theoretical_balance, dc.actual_counted_balance, dc.discrepancy,
	       dc.discrepancy_note, dc.status, dc.corrects_closing_id::text, u.username, dc.created_at
	FROM daily_closings dc
	JOIN cash_accounts ca ON ca.id = dc.cash_account_id
	JOIN users u ON u.id = dc.closed_by`

func scanClosing(row pgx.Row) (*DailyClosing, error) {
	var (
		c        DailyClosing
		note     pgtype.Text
		corrects pgtype.Text
	)
	err := row.Scan(&c.ID, &c.ClosingDate, &c.CashAccountID, &c.CashAccountName, &c.Currency,
		&c.OpeningBalance, &c.TotalIn, &c.TotalOut, &c.TheoreticalBalance,
		&c.ActualCountedBalance, &c.Discrepancy, &note, &c.Status, &corrects, &c.ClosedByName, &c.CreatedAt)
	if err != nil {
		return nil, err
	}
	if note.Valid {
		c.DiscrepancyNote = &note.String
	}
	if corrects.Valid {
		c.CorrectsClosingID = &corrects.String
	}
	return &c, nil
}

func (s *Service) ListClosings(ctx context.Context, date, accountID string, limit int) ([]DailyClosing, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	rows, err := s.Pool.Query(ctx, closingSelect+`
		WHERE ($1 = '' OR dc.closing_date = $1::date)
		  AND ($2 = '' OR dc.cash_account_id = $2::uuid)
		ORDER BY dc.closing_date DESC, ca.name
		LIMIT $3`, date, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les clôtures: %w", err)
	}
	defer rows.Close()

	list := make([]DailyClosing, 0)
	for rows.Next() {
		c, err := scanClosing(rows)
		if err != nil {
			return nil, fmt.Errorf("lire une clôture: %w", err)
		}
		list = append(list, *c)
	}
	return list, rows.Err()
}
