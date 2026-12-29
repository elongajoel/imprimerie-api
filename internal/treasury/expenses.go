package treasury

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var validExpenseCategories = map[string]bool{
	"PAPER_CONSUMABLES": true,
	"ELECTRICITY":       true,
	"TRANSPORT":         true,
	"MAINTENANCE":       true,
	"SALARIES":          true,
	"OTHER":             true,
}

type CreateExpenseInput struct {
	Category         string     `json:"category"`
	Description      string     `json:"description"`
	Amount           int64      `json:"amount"`
	Currency         string     `json:"currency"`
	CashAccountID    string     `json:"cash_account_id"`
	ReceiptReference string     `json:"receipt_reference"`
	SpentAt          *time.Time `json:"spent_at"`
	SyncStatus       string     `json:"sync_status"`
}

func (s *Service) CreateExpense(ctx context.Context, in CreateExpenseInput, actor Actor) (*Expense, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	e, err := s.CreateExpenseTx(ctx, tx, in, actor)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la dépense: %w", err)
	}
	return e, nil
}

func (s *Service) CreateExpenseTx(ctx context.Context, tx pgx.Tx, in CreateExpenseInput, actor Actor) (*Expense, error) {
	if !validExpenseCategories[in.Category] {
		return nil, validationError("category doit être PAPER_CONSUMABLES, ELECTRICITY, TRANSPORT, MAINTENANCE, SALARIES ou OTHER")
	}
	description := strings.TrimSpace(in.Description)
	if description == "" || len(description) > 500 {
		return nil, validationError("la description est obligatoire (500 caractères max)")
	}
	if in.Amount <= 0 {
		return nil, validationError("amount doit être un entier strictement positif")
	}
	if !validCurrency(in.Currency) {
		return nil, validationError("currency doit être USD ou CDF")
	}
	if !isUUID(in.CashAccountID) {
		return nil, validationError("cash_account_id invalide")
	}
	if in.SpentAt != nil && in.SpentAt.After(time.Now().Add(time.Minute)) {
		return nil, validationError("spent_at ne peut pas être dans le futur")
	}
	syncStatus := in.SyncStatus
	if syncStatus == "" {
		syncStatus = "CONFIRMED"
	}
	if syncStatus != "CONFIRMED" && syncStatus != "PROVISIONAL" {
		return nil, validationError("sync_status doit être CONFIRMED ou PROVISIONAL")
	}

	account, err := lockAccount(ctx, tx, in.CashAccountID)
	if err != nil {
		return nil, err
	}
	if !account.IsActive {
		return nil, ErrAccountInactive
	}
	if account.Currency != in.Currency {
		return nil, ErrCurrencyMismatch
	}

	receiptTx := pgtype.Text{}
	if receipt := strings.TrimSpace(in.ReceiptReference); receipt != "" {
		receiptTx = pgtype.Text{String: receipt, Valid: true}
	}

	var e Expense
	err = tx.QueryRow(ctx, `
		INSERT INTO expenses
		    (category, description, amount, currency, cash_account_id, receipt_reference, status, sync_status, spent_at, created_by)
		VALUES ($1, $2, $3, $4, $5::uuid, $6, 'VALID', $7, COALESCE($8, NOW()), $9::uuid)
		RETURNING id::text, category, description, amount, currency, cash_account_id::text,
		          receipt_reference, status, sync_status, spent_at, created_by::text, created_at`,
		in.Category, description, in.Amount, in.Currency, in.CashAccountID, receiptTx, syncStatus, in.SpentAt, actor.UserID,
	).Scan(&e.ID, &e.Category, &e.Description, &e.Amount, &e.Currency, &e.CashAccountID,
		&receiptTx, &e.Status, &e.SyncStatus, &e.SpentAt, &e.CreatedBy, &e.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("enregistrer la dépense: %w", err)
	}
	if receiptTx.Valid {
		e.ReceiptReference = &receiptTx.String
	}

	if _, _, err := insertCashTx(ctx, tx, in.CashAccountID, "OUT", in.Amount, "EXPENSE", e.ID, nil, in.SpentAt, actor.UserID); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, in.CashAccountID, -in.Amount); err != nil {
		return nil, err
	}

	if err := writeAudit(ctx, tx, actor, "EXPENSE_CREATED", "expenses", e.ID, nil, e, nil); err != nil {
		return nil, err
	}

	return &e, nil
}

func (s *Service) ListExpenses(ctx context.Context, fromDate, toDate string, limit int) ([]Expense, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	tz := s.Location.String()

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, category, description, amount, currency, cash_account_id::text,
		       receipt_reference, status, sync_status, spent_at, created_by::text, created_at
		FROM expenses
		WHERE ($1 = '' OR (spent_at AT TIME ZONE $3)::date >= $1::date)
		  AND ($2 = '' OR (spent_at AT TIME ZONE $3)::date <= $2::date)
		ORDER BY spent_at DESC
		LIMIT $4`, fromDate, toDate, tz, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les dépenses: %w", err)
	}
	defer rows.Close()

	list := make([]Expense, 0)
	for rows.Next() {
		var (
			e       Expense
			receipt pgtype.Text
		)
		if err := rows.Scan(&e.ID, &e.Category, &e.Description, &e.Amount, &e.Currency, &e.CashAccountID,
			&receipt, &e.Status, &e.SyncStatus, &e.SpentAt, &e.CreatedBy, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("lire une dépense: %w", err)
		}
		if receipt.Valid {
			e.ReceiptReference = &receipt.String
		}
		list = append(list, e)
	}
	return list, rows.Err()
}

func (s *Service) ReverseExpense(ctx context.Context, id, reason string, actor Actor) (*Expense, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, validationError("le motif de contre-passation est obligatoire")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		e       Expense
		receipt pgtype.Text
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, category, description, amount, currency, cash_account_id::text,
		       receipt_reference, status, sync_status, spent_at, created_by::text, created_at
		FROM expenses
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&e.ID, &e.Category, &e.Description, &e.Amount, &e.Currency, &e.CashAccountID,
		&receipt, &e.Status, &e.SyncStatus, &e.SpentAt, &e.CreatedBy, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrExpenseNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la dépense: %w", err)
	}
	if e.Status == "REVERSED" {
		return nil, ErrAlreadyReversed
	}
	if receipt.Valid {
		e.ReceiptReference = &receipt.String
	}

	var originTxID string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM cash_transactions
		WHERE source_type = 'EXPENSE' AND source_id = $1::uuid AND direction = 'OUT'
		  AND reverses_transaction_id IS NULL
		ORDER BY occurred_at
		LIMIT 1
		FOR UPDATE`, id,
	).Scan(&originTxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("transaction de caisse d'origine introuvable pour la dépense %s", id)
	}
	if err != nil {
		return nil, fmt.Errorf("charger la transaction d'origine: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE expenses SET status = 'REVERSED' WHERE id = $1::uuid`, id); err != nil {
		return nil, fmt.Errorf("contre-passer la dépense: %w", err)
	}
	e.Status = "REVERSED"

	if _, _, err := insertCashTx(ctx, tx, e.CashAccountID, "IN", e.Amount, "REVERSAL", e.ID, &originTxID, nil, actor.UserID); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, e.CashAccountID, e.Amount); err != nil {
		return nil, err
	}

	if err := writeAudit(ctx, tx, actor, "EXPENSE_REVERSED", "expenses", e.ID,
		map[string]any{"status": "VALID", "amount": e.Amount},
		map[string]any{"status": "REVERSED", "reason": reason},
		&reason); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la contre-passation: %w", err)
	}

	return &e, nil
}
