package treasury

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"imprimerie-api/internal/money"
)

type CreateTransferInput struct {
	FromAccountID string     `json:"from_account_id"`
	ToAccountID   string     `json:"to_account_id"`
	AmountOut     int64      `json:"amount_out"`
	ExchangeRate  *int64     `json:"exchange_rate"`
	Note          string     `json:"note"`
	TransferredAt *time.Time `json:"transferred_at"`
}

func (s *Service) CreateTransfer(ctx context.Context, in CreateTransferInput, actor Actor) (*Transfer, error) {
	if !isUUID(in.FromAccountID) || !isUUID(in.ToAccountID) {
		return nil, validationError("from_account_id et to_account_id doivent être des UUID valides")
	}
	if in.FromAccountID == in.ToAccountID {
		return nil, ErrSameAccount
	}
	if in.AmountOut <= 0 {
		return nil, validationError("amount_out doit être un entier strictement positif")
	}
	if in.ExchangeRate != nil && *in.ExchangeRate <= 0 {
		return nil, validationError("exchange_rate doit être un entier strictement positif")
	}
	if in.TransferredAt != nil && in.TransferredAt.After(time.Now().Add(time.Minute)) {
		return nil, validationError("transferred_at ne peut pas être dans le futur")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Verrouille les deux comptes dans un ordre stable pour éviter les interblocages.
	ids := []string{in.FromAccountID, in.ToAccountID}
	sort.Strings(ids)
	locked := make(map[string]*cashAccount, 2)
	for _, id := range ids {
		acc, err := lockAccount(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if !acc.IsActive {
			return nil, ErrAccountInactive
		}
		locked[id] = acc
	}
	from := locked[in.FromAccountID]
	to := locked[in.ToAccountID]

	amountIn := in.AmountOut
	var ratePtr *int64

	if from.Currency == to.Currency {
		if in.ExchangeRate != nil {
			return nil, validationError("exchange_rate n'est pas applicable pour un transfert dans la même devise")
		}
	} else {
		rate, err := resolveRate(ctx, tx, in.ExchangeRate)
		if err != nil {
			return nil, err
		}
		ratePtr = &rate

		switch {
		case from.Currency == "USD" && to.Currency == "CDF":
			amountIn = money.USDCentsToCDFCeil(in.AmountOut, rate)
		case from.Currency == "CDF" && to.Currency == "USD":
			amountIn = money.CDFToUSDCentsCeil(in.AmountOut, rate)
		default:
			return nil, validationError("devises non supportées pour un transfert")
		}
	}
	if amountIn <= 0 {
		return nil, validationError("le montant converti est nul : montant ou taux inadapté")
	}

	var noteTx pgtype.Text
	if note := strings.TrimSpace(in.Note); note != "" {
		noteTx = pgtype.Text{String: note, Valid: true}
	}

	var t Transfer
	err = tx.QueryRow(ctx, `
		INSERT INTO cash_transfers
		    (from_account_id, to_account_id, amount_out, amount_in, exchange_rate_applied, note, transferred_at, created_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, COALESCE($7, NOW()), $8::uuid)
		RETURNING id::text, from_account_id::text, to_account_id::text, amount_out, amount_in,
		          exchange_rate_applied, note, transferred_at, created_by::text`,
		in.FromAccountID, in.ToAccountID, in.AmountOut, amountIn, ratePtr, noteTx, in.TransferredAt, actor.UserID,
	).Scan(&t.ID, &t.FromAccountID, &t.ToAccountID, &t.AmountOut, &t.AmountIn,
		&t.ExchangeRateApplied, &noteTx, &t.TransferredAt, &t.CreatedBy)
	if err != nil {
		return nil, fmt.Errorf("enregistrer le transfert: %w", err)
	}
	if noteTx.Valid {
		t.Note = &noteTx.String
	}

	if _, _, err := insertCashTx(ctx, tx, from.ID, "OUT", t.AmountOut, "TRANSFER_OUT", t.ID, nil, in.TransferredAt, actor.UserID); err != nil {
		return nil, err
	}
	if _, _, err := insertCashTx(ctx, tx, to.ID, "IN", t.AmountIn, "TRANSFER_IN", t.ID, nil, in.TransferredAt, actor.UserID); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, from.ID, -t.AmountOut); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, to.ID, t.AmountIn); err != nil {
		return nil, err
	}

	if err := writeAudit(ctx, tx, actor, "TRANSFER_CREATED", "cash_transfers", t.ID, nil, t, nil); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider le transfert: %w", err)
	}

	return &t, nil
}

func (s *Service) ListTransfers(ctx context.Context, limit int) ([]Transfer, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, from_account_id::text, to_account_id::text, amount_out, amount_in,
		       exchange_rate_applied, note, transferred_at, created_by::text
		FROM cash_transfers
		ORDER BY transferred_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les transferts: %w", err)
	}
	defer rows.Close()

	list := make([]Transfer, 0)
	for rows.Next() {
		var (
			t    Transfer
			note pgtype.Text
		)
		if err := rows.Scan(&t.ID, &t.FromAccountID, &t.ToAccountID, &t.AmountOut, &t.AmountIn,
			&t.ExchangeRateApplied, &note, &t.TransferredAt, &t.CreatedBy); err != nil {
			return nil, fmt.Errorf("lire un transfert: %w", err)
		}
		if note.Valid {
			t.Note = &note.String
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Service) ListCashTransactions(ctx context.Context, accountID string, limit int) ([]CashTransaction, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, cash_account_id::text, direction, amount, source_type, source_id::text,
		       reverses_transaction_id::text, occurred_at, created_by::text
		FROM cash_transactions
		WHERE ($1 = '' OR cash_account_id::text = $1)
		ORDER BY occurred_at DESC
		LIMIT $2`, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les mouvements de caisse: %w", err)
	}
	defer rows.Close()

	list := make([]CashTransaction, 0)
	for rows.Next() {
		var (
			ct        CashTransaction
			reverses  pgtype.Text
		)
		if err := rows.Scan(&ct.ID, &ct.CashAccountID, &ct.Direction, &ct.Amount, &ct.SourceType,
			&ct.SourceID, &reverses, &ct.OccurredAt, &ct.CreatedBy); err != nil {
			return nil, fmt.Errorf("lire un mouvement de caisse: %w", err)
		}
		if reverses.Valid {
			ct.ReversesTransactionID = &reverses.String
		}
		list = append(list, ct)
	}
	return list, rows.Err()
}
