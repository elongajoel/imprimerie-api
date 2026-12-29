package treasury

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"imprimerie-api/internal/money"
)

type UseAdvanceInput struct {
	ServiceRecordID   string `json:"service_record_id"`
	AdvanceAmountUsed int64  `json:"advance_amount_used"`
	ExchangeRate      *int64 `json:"exchange_rate"`
}

type RefundAdvanceInput struct {
	CashAccountID     string `json:"cash_account_id"`
	Amount            int64  `json:"amount"`
	ApprovalRequestID string `json:"approval_request_id"`
}

func (s *Service) ListAdvances(ctx context.Context, clientID string, availableOnly bool, limit int) ([]Advance, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT a.id::text, a.client_id::text, c.full_name, a.source_payment_id::text,
		       a.initial_amount, a.remaining_amount, a.currency, a.created_at, a.updated_at
		FROM advances a
		JOIN clients c ON c.id = a.client_id
		WHERE ($1 = '' OR a.client_id::text = $1)
		  AND ($2 = FALSE OR a.remaining_amount > 0)
		ORDER BY a.created_at DESC
		LIMIT $3`, clientID, availableOnly, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les avances: %w", err)
	}
	defer rows.Close()

	list := make([]Advance, 0)
	for rows.Next() {
		var (
			a     Advance
			cname pgtype.Text
		)
		if err := rows.Scan(&a.ID, &a.ClientID, &cname, &a.SourcePaymentID, &a.InitialAmount,
			&a.RemainingAmount, &a.Currency, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("lire une avance: %w", err)
		}
		if cname.Valid {
			a.ClientName = &cname.String
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *Service) GetAdvance(ctx context.Context, id string) (*Advance, []AdvanceMovement, error) {
	var (
		a     Advance
		cname pgtype.Text
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT a.id::text, a.client_id::text, c.full_name, a.source_payment_id::text,
		       a.initial_amount, a.remaining_amount, a.currency, a.created_at, a.updated_at
		FROM advances a
		JOIN clients c ON c.id = a.client_id
		WHERE a.id = $1::uuid`, id,
	).Scan(&a.ID, &a.ClientID, &cname, &a.SourcePaymentID, &a.InitialAmount,
		&a.RemainingAmount, &a.Currency, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrAdvanceNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("charger l'avance: %w", err)
	}
	if cname.Valid {
		a.ClientName = &cname.String
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT m.id::text, m.advance_id::text, m.movement_type, m.advance_amount_used,
		       m.service_record_id::text, sr.reference, m.debt_settled_amount, m.debt_currency,
		       m.exchange_rate_applied, m.cash_account_id::text, m.approval_request_id::text,
		       m.created_by::text, m.created_at
		FROM advance_movements m
		LEFT JOIN service_records sr ON sr.id = m.service_record_id
		WHERE m.advance_id = $1::uuid
		ORDER BY m.created_at`, id)
	if err != nil {
		return nil, nil, fmt.Errorf("charger les mouvements d'avance: %w", err)
	}
	defer rows.Close()

	movements := make([]AdvanceMovement, 0)
	for rows.Next() {
		var (
			m          AdvanceMovement
			serviceID  pgtype.Text
			serviceRef pgtype.Text
			debtAmt    pgtype.Int8
			debtCur    pgtype.Text
			rate       pgtype.Int8
			cashID     pgtype.Text
			approvalID pgtype.Text
		)
		if err := rows.Scan(&m.ID, &m.AdvanceID, &m.MovementType, &m.AdvanceAmountUsed,
			&serviceID, &serviceRef, &debtAmt, &debtCur, &rate, &cashID, &approvalID,
			&m.CreatedBy, &m.CreatedAt); err != nil {
			return nil, nil, fmt.Errorf("lire un mouvement d'avance: %w", err)
		}
		if serviceID.Valid {
			m.ServiceRecordID = &serviceID.String
		}
		if serviceRef.Valid {
			m.ServiceReference = &serviceRef.String
		}
		if debtAmt.Valid {
			v := debtAmt.Int64
			m.DebtSettledAmount = &v
		}
		if debtCur.Valid {
			m.DebtCurrency = &debtCur.String
		}
		if rate.Valid {
			v := rate.Int64
			m.ExchangeRateApplied = &v
		}
		if cashID.Valid {
			m.CashAccountID = &cashID.String
		}
		if approvalID.Valid {
			m.ApprovalRequestID = &approvalID.String
		}
		movements = append(movements, m)
	}
	return &a, movements, rows.Err()
}

// UseAdvance consomme une avance sur une prestation. Strictement en ligne,
// verrou SELECT ... FOR UPDATE, aucun mouvement de caisse (l'argent est déjà en caisse).
func (s *Service) UseAdvance(ctx context.Context, advanceID string, in UseAdvanceInput, actor Actor) (*UseAdvanceResult, error) {
	if !isUUID(in.ServiceRecordID) {
		return nil, validationError("service_record_id invalide")
	}
	if in.AdvanceAmountUsed <= 0 {
		return nil, validationError("advance_amount_used doit être un entier strictement positif")
	}
	if in.ExchangeRate != nil && *in.ExchangeRate <= 0 {
		return nil, validationError("exchange_rate doit être un entier strictement positif")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	a, err := lockAdvance(ctx, tx, advanceID)
	if err != nil {
		return nil, err
	}
	if a.Remaining <= 0 {
		return nil, ErrAdvanceExceeds
	}
	if in.AdvanceAmountUsed > a.Remaining {
		return nil, ErrAdvanceExceeds
	}

	st, err := lockService(ctx, tx, in.ServiceRecordID)
	if err != nil {
		return nil, err
	}
	if st.ClientID == nil || *st.ClientID != a.ClientID {
		return nil, validationError("l'avance et la prestation n'appartiennent pas au même client")
	}
	if st.Status != "UNPAID" && st.Status != "PARTIAL" {
		return nil, validationError("la prestation %s n'est plus payable (statut %s)", st.Reference, st.Status)
	}
	debtRemaining := st.Total - st.Paid
	if debtRemaining <= 0 {
		return nil, ErrNothingToSettle
	}

	used := in.AdvanceAmountUsed
	debtSettled := used
	var ratePtr *int64

	if a.Currency != st.Currency {
		rate, err := resolveRate(ctx, tx, in.ExchangeRate)
		if err != nil {
			return nil, err
		}
		ratePtr = &rate

		switch {
		case a.Currency == "USD" && st.Currency == "CDF":
			debtSettled = money.USDCentsToCDFFloor(used, rate)
			if debtSettled > debtRemaining {
				debtSettled = debtRemaining
				used = money.CDFToUSDCentsCeil(debtRemaining, rate)
				if used > in.AdvanceAmountUsed {
					used = in.AdvanceAmountUsed
					debtSettled = money.USDCentsToCDFFloor(used, rate)
				}
			}
		case a.Currency == "CDF" && st.Currency == "USD":
			debtSettled = money.CDFToUSDCentsFloor(used, rate)
			if debtSettled > debtRemaining {
				debtSettled = debtRemaining
				used = money.USDCentsToCDFCeil(debtRemaining, rate)
				if used > in.AdvanceAmountUsed {
					used = in.AdvanceAmountUsed
					debtSettled = money.CDFToUSDCentsFloor(used, rate)
				}
			}
		}
	} else if debtSettled > debtRemaining {
		debtSettled = debtRemaining
		used = debtRemaining
	}

	if used <= 0 || debtSettled <= 0 {
		return nil, ErrNothingToSettle
	}

	remainingAfter := a.Remaining - used
	if _, err := tx.Exec(ctx, `
		UPDATE advances SET remaining_amount = $2, updated_at = NOW()
		WHERE id = $1::uuid`, a.ID, remainingAfter); err != nil {
		return nil, fmt.Errorf("mettre à jour l'avance: %w", err)
	}

	if err := settleService(ctx, tx, st.ID, debtSettled); err != nil {
		return nil, err
	}

	var movement AdvanceMovement
	err = tx.QueryRow(ctx, `
		INSERT INTO advance_movements
		    (advance_id, movement_type, advance_amount_used, service_record_id,
		     debt_settled_amount, debt_currency, exchange_rate_applied, created_by)
		VALUES ($1::uuid, 'USE_ON_SERVICE', $2, $3::uuid, $4, $5, $6, $7::uuid)
		RETURNING id::text, advance_id::text, movement_type, advance_amount_used,
		          service_record_id::text, debt_settled_amount, debt_currency,
		          exchange_rate_applied, cash_account_id::text, approval_request_id::text,
		          created_by::text, created_at`,
		a.ID, used, st.ID, debtSettled, st.Currency, ratePtr, actor.UserID,
	).Scan(&movement.ID, &movement.AdvanceID, &movement.MovementType, &movement.AdvanceAmountUsed,
		&movement.ServiceRecordID, &movement.DebtSettledAmount, &movement.DebtCurrency,
		&movement.ExchangeRateApplied, &movement.CashAccountID, &movement.ApprovalRequestID,
		&movement.CreatedBy, &movement.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("enregistrer le mouvement d'avance: %w", err)
	}
	movement.ServiceReference = &st.Reference

	if err := writeAudit(ctx, tx, actor, "ADVANCE_USED", "advances", a.ID,
		map[string]any{"remaining_amount": a.Remaining},
		map[string]any{
			"remaining_amount":      remainingAfter,
			"service_record_id":     st.ID,
			"advance_amount_used":   used,
			"debt_settled_amount":   debtSettled,
			"debt_currency":         st.Currency,
			"exchange_rate_applied": ratePtr,
		}, nil); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider l'utilisation d'avance: %w", err)
	}

	newPaid := st.Paid + debtSettled
	newStatus := "PARTIAL"
	switch {
	case newPaid >= st.Total:
		newStatus = "PAID"
	case newPaid <= 0:
		newStatus = "UNPAID"
	}

	return &UseAdvanceResult{
		Advance: Advance{
			ID:              a.ID,
			ClientID:        a.ClientID,
			SourcePaymentID: a.SourcePaymentID,
			InitialAmount:   a.Initial,
			RemainingAmount: remainingAfter,
			Currency:        a.Currency,
			CreatedAt:       a.CreatedAt,
			UpdatedAt:       time.Now(),
		},
		Movement: movement,
		Service: AdvanceSettledService{
			ID:          st.ID,
			Reference:   st.Reference,
			PaidAmount:  newPaid,
			TotalAmount: st.Total,
			Status:      newStatus,
		},
	}, nil
}

// RefundAdvance rembourse une avance (en ligne) avec approbation ADVANCE_REFUND approuvée.
func (s *Service) RefundAdvance(ctx context.Context, advanceID string, in RefundAdvanceInput, actor Actor) (*AdvanceMovement, *Advance, error) {
	if !isUUID(in.CashAccountID) {
		return nil, nil, validationError("cash_account_id invalide")
	}
	if !isUUID(in.ApprovalRequestID) {
		return nil, nil, validationError("approval_request_id invalide")
	}
	if in.Amount <= 0 {
		return nil, nil, validationError("amount doit être un entier strictement positif")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		approvalStatus  string
		approvalType    string
		approvalClient  string
		approvalAdvance pgtype.Text
	)
	err = tx.QueryRow(ctx, `
		SELECT status, request_type, client_id::text, advance_id::text
		FROM approval_requests
		WHERE id = $1::uuid
		FOR UPDATE`, in.ApprovalRequestID,
	).Scan(&approvalStatus, &approvalType, &approvalClient, &approvalAdvance)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrApprovalInvalid
	}
	if err != nil {
		return nil, nil, fmt.Errorf("charger l'approbation: %w", err)
	}
	if approvalStatus != "APPROVED" || approvalType != "ADVANCE_REFUND" {
		return nil, nil, ErrApprovalInvalid
	}

	var alreadyUsed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM advance_movements WHERE approval_request_id = $1::uuid)`,
		in.ApprovalRequestID,
	).Scan(&alreadyUsed); err != nil {
		return nil, nil, fmt.Errorf("vérifier l'approbation: %w", err)
	}
	if alreadyUsed {
		return nil, nil, ErrApprovalInvalid
	}

	a, err := lockAdvance(ctx, tx, advanceID)
	if err != nil {
		return nil, nil, err
	}
	if approvalClient != a.ClientID {
		return nil, nil, ErrApprovalInvalid
	}
	if approvalAdvance.Valid && approvalAdvance.String != a.ID {
		return nil, nil, ErrApprovalInvalid
	}

	if in.Amount > a.Remaining {
		return nil, nil, ErrAdvanceExceeds
	}

	account, err := lockAccount(ctx, tx, in.CashAccountID)
	if err != nil {
		return nil, nil, err
	}
	if !account.IsActive {
		return nil, nil, ErrAccountInactive
	}
	if account.Currency != a.Currency {
		return nil, nil, ErrCurrencyMismatch
	}

	remainingAfter := a.Remaining - in.Amount
	if _, err := tx.Exec(ctx, `
		UPDATE advances SET remaining_amount = $2, updated_at = NOW()
		WHERE id = $1::uuid`, a.ID, remainingAfter); err != nil {
		return nil, nil, fmt.Errorf("mettre à jour l'avance: %w", err)
	}

	var movement AdvanceMovement
	err = tx.QueryRow(ctx, `
		INSERT INTO advance_movements
		    (advance_id, movement_type, advance_amount_used, cash_account_id, approval_request_id, created_by)
		VALUES ($1::uuid, 'REFUND', $2, $3::uuid, $4::uuid, $5::uuid)
		RETURNING id::text, advance_id::text, movement_type, advance_amount_used,
		          service_record_id::text, debt_settled_amount, debt_currency,
		          exchange_rate_applied, cash_account_id::text, approval_request_id::text,
		          created_by::text, created_at`,
		a.ID, in.Amount, account.ID, in.ApprovalRequestID, actor.UserID,
	).Scan(&movement.ID, &movement.AdvanceID, &movement.MovementType, &movement.AdvanceAmountUsed,
		&movement.ServiceRecordID, &movement.DebtSettledAmount, &movement.DebtCurrency,
		&movement.ExchangeRateApplied, &movement.CashAccountID, &movement.ApprovalRequestID,
		&movement.CreatedBy, &movement.CreatedAt)
	if err != nil {
		return nil, nil, fmt.Errorf("enregistrer le remboursement d'avance: %w", err)
	}

	if _, _, err := insertCashTx(ctx, tx, account.ID, "OUT", in.Amount, "ADVANCE_REFUND", movement.ID, nil, nil, actor.UserID); err != nil {
		return nil, nil, err
	}
	if err := applyBalance(ctx, tx, account.ID, -in.Amount); err != nil {
		return nil, nil, err
	}

	if err := writeAudit(ctx, tx, actor, "ADVANCE_REFUNDED", "advances", a.ID,
		map[string]any{"remaining_amount": a.Remaining},
		map[string]any{
			"remaining_amount":    remainingAfter,
			"amount_refunded":     in.Amount,
			"cash_account_id":     account.ID,
			"approval_request_id": in.ApprovalRequestID,
		}, nil); err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("valider le remboursement: %w", err)
	}

	return &movement, &Advance{
		ID:              a.ID,
		ClientID:        a.ClientID,
		SourcePaymentID: a.SourcePaymentID,
		InitialAmount:   a.Initial,
		RemainingAmount: remainingAfter,
		Currency:        a.Currency,
		CreatedAt:       a.CreatedAt,
		UpdatedAt:       time.Now(),
	}, nil
}
