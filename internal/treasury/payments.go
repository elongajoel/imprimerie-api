package treasury

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"imprimerie-api/internal/money"
)

type PaymentAllocationInput struct {
	ServiceRecordID   string `json:"service_record_id"`
	DebtSettledAmount int64  `json:"debt_settled_amount"`
}

type CreatePaymentInput struct {
	ClientID         *string                  `json:"client_id"`
	CashAccountID    string                   `json:"cash_account_id"`
	ReceivedAmount   int64                    `json:"received_amount"`
	ReceivedCurrency string                   `json:"received_currency"`
	ExchangeRate     *int64                   `json:"exchange_rate"`
	Allocations      []PaymentAllocationInput `json:"allocations"`
	PaidAt           *time.Time               `json:"paid_at"`
	SyncStatus       string                   `json:"sync_status"`
}

type computedAllocation struct {
	ServiceID       string
	ServiceRef      string
	DebtSettled     int64
	DebtCurrency    string
	ReceivedPortion int64
}

func (s *Service) CreatePayment(ctx context.Context, in CreatePaymentInput, actor Actor) (*Payment, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	p, err := s.CreatePaymentTx(ctx, tx, in, actor)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider le paiement: %w", err)
	}
	return p, nil
}

func (s *Service) CreatePaymentTx(ctx context.Context, tx pgx.Tx, in CreatePaymentInput, actor Actor) (*Payment, error) {
	if !isUUID(in.CashAccountID) {
		return nil, validationError("cash_account_id invalide")
	}
	if in.ReceivedAmount <= 0 {
		return nil, validationError("received_amount doit être un entier strictement positif")
	}
	if !validCurrency(in.ReceivedCurrency) {
		return nil, validationError("received_currency doit être USD ou CDF")
	}
	if in.ClientID != nil && !isUUID(*in.ClientID) {
		return nil, validationError("client_id invalide")
	}
	if in.ExchangeRate != nil && *in.ExchangeRate <= 0 {
		return nil, validationError("exchange_rate doit être un entier strictement positif")
	}

	syncStatus := in.SyncStatus
	if syncStatus == "" {
		syncStatus = "CONFIRMED"
	}
	if syncStatus != "CONFIRMED" && syncStatus != "PROVISIONAL" {
		return nil, validationError("sync_status doit être CONFIRMED ou PROVISIONAL")
	}

	seen := make(map[string]bool, len(in.Allocations))
	for i, a := range in.Allocations {
		if !isUUID(a.ServiceRecordID) {
			return nil, validationError("allocation %d: service_record_id invalide", i+1)
		}
		if a.DebtSettledAmount <= 0 {
			return nil, validationError("allocation %d: debt_settled_amount doit être strictement positif", i+1)
		}
		if seen[a.ServiceRecordID] {
			return nil, validationError("allocation %d: prestation en double", i+1)
		}
		seen[a.ServiceRecordID] = true
	}

	account, err := lockAccount(ctx, tx, in.CashAccountID)
	if err != nil {
		return nil, err
	}
	if !account.IsActive {
		return nil, ErrAccountInactive
	}
	if account.Currency != in.ReceivedCurrency {
		return nil, ErrCurrencyMismatch
	}

	var clientName *string
	if in.ClientID != nil {
		var name string
		err = tx.QueryRow(ctx, `SELECT full_name FROM clients WHERE id = $1::uuid`, *in.ClientID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrClientNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("charger le client: %w", err)
		}
		clientName = &name
	}

	if len(in.Allocations) > 0 && in.ClientID == nil {
		return nil, validationError("client_id est obligatoire lorsqu'un paiement est affecté à des prestations")
	}

	var rate int64
	computed := make([]computedAllocation, 0, len(in.Allocations))
	var usedReceived int64
	needRate := false

	ids := make([]string, 0, len(in.Allocations))
	for _, a := range in.Allocations {
		ids = append(ids, a.ServiceRecordID)
	}
	sort.Strings(ids)

	for _, serviceID := range ids {
		var input PaymentAllocationInput
		for _, a := range in.Allocations {
			if a.ServiceRecordID == serviceID {
				input = a
				break
			}
		}

		st, err := lockService(ctx, tx, serviceID)
		if err != nil {
			return nil, err
		}
		if st.ClientID == nil || *st.ClientID != *in.ClientID {
			return nil, validationError("la prestation %s n'appartient pas à ce client", st.Reference)
		}
		if st.Status != "UNPAID" && st.Status != "PARTIAL" {
			return nil, validationError("la prestation %s n'est plus payable (statut %s)", st.Reference, st.Status)
		}
		remaining := st.Total - st.Paid
		if input.DebtSettledAmount > remaining {
			return nil, fmt.Errorf("%w: prestation %s, reste dû %d", ErrAllocationExceeds, st.Reference, remaining)
		}

		var portion int64
		if st.Currency == in.ReceivedCurrency {
			portion = input.DebtSettledAmount
		} else {
			needRate = true
			if rate == 0 {
				rate, err = resolveRate(ctx, tx, in.ExchangeRate)
				if err != nil {
					return nil, err
				}
			}
			switch {
			case in.ReceivedCurrency == "USD" && st.Currency == "CDF":
				portion = money.CDFToUSDCentsFloor(input.DebtSettledAmount, rate)
			case in.ReceivedCurrency == "CDF" && st.Currency == "USD":
				portion = money.USDCentsToCDFFloor(input.DebtSettledAmount, rate)
			}
		}
		if portion <= 0 {
			return nil, fmt.Errorf("%w: montant trop faible pour la prestation %s", ErrNothingToSettle, st.Reference)
		}

		usedReceived += portion
		if usedReceived > in.ReceivedAmount {
			return nil, ErrOverAllocated
		}

		computed = append(computed, computedAllocation{
			ServiceID:       st.ID,
			ServiceRef:      st.Reference,
			DebtSettled:     input.DebtSettledAmount,
			DebtCurrency:    st.Currency,
			ReceivedPortion: portion,
		})
	}

	excess := in.ReceivedAmount - usedReceived

	var rateApplied *int64
	if needRate {
		rateApplied = &rate
	}

	var p Payment
	err = tx.QueryRow(ctx, `
		INSERT INTO payments
		    (client_id, cash_account_id, received_amount, received_currency, exchange_rate_applied,
		     status, sync_status, paid_at, created_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'VALID', $6, COALESCE($7, NOW()), $8::uuid)
		RETURNING id::text, paid_at, created_at`,
		in.ClientID, in.CashAccountID, in.ReceivedAmount, in.ReceivedCurrency, rateApplied, syncStatus, in.PaidAt, actor.UserID,
	).Scan(&p.ID, &p.PaidAt, &p.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("enregistrer le paiement: %w", err)
	}

	p.Allocations = make([]PaymentAllocation, 0, len(computed))
	for _, c := range computed {
		var alloc PaymentAllocation
		err = tx.QueryRow(ctx, `
			INSERT INTO payment_allocations
			    (payment_id, service_record_id, debt_settled_amount, debt_currency, received_portion_amount)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5)
			RETURNING id::text`,
			p.ID, c.ServiceID, c.DebtSettled, c.DebtCurrency, c.ReceivedPortion,
		).Scan(&alloc.ID)
		if err != nil {
			return nil, fmt.Errorf("enregistrer l'allocation: %w", err)
		}
		alloc.PaymentID = p.ID
		alloc.ServiceRecordID = c.ServiceID
		alloc.ServiceReference = &c.ServiceRef
		alloc.DebtSettledAmount = c.DebtSettled
		alloc.DebtCurrency = c.DebtCurrency
		alloc.ReceivedPortionAmount = c.ReceivedPortion

		if err := settleService(ctx, tx, c.ServiceID, c.DebtSettled); err != nil {
			return nil, err
		}
		p.Allocations = append(p.Allocations, alloc)
	}

	if _, _, err := insertCashTx(ctx, tx, in.CashAccountID, "IN", in.ReceivedAmount, "PAYMENT", p.ID, nil, in.PaidAt, actor.UserID); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, in.CashAccountID, in.ReceivedAmount); err != nil {
		return nil, err
	}

	var advance *Advance
	if excess > 0 && in.ClientID != nil {
		advance = &Advance{
			ClientID:        *in.ClientID,
			ClientName:      clientName,
			SourcePaymentID: p.ID,
			InitialAmount:   excess,
			RemainingAmount: excess,
			Currency:        in.ReceivedCurrency,
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO advances (client_id, source_payment_id, initial_amount, remaining_amount, currency)
			VALUES ($1::uuid, $2::uuid, $3, $3, $4)
			RETURNING id::text, created_at, updated_at`,
			*in.ClientID, p.ID, excess, in.ReceivedCurrency,
		).Scan(&advance.ID, &advance.CreatedAt, &advance.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("créer l'avance: %w", err)
		}
		p.Advance = advance
	}

	p.ClientID = in.ClientID
	p.ClientName = clientName
	p.CashAccountID = in.CashAccountID
	p.ReceivedAmount = in.ReceivedAmount
	p.ReceivedCurrency = in.ReceivedCurrency
	p.ExchangeRateApplied = rateApplied
	p.Status = "VALID"
	p.SyncStatus = syncStatus
	p.CreatedBy = actor.UserID

	if err := writeAudit(ctx, tx, actor, "PAYMENT_CREATED", "payments", p.ID, nil, p, nil); err != nil {
		return nil, err
	}

	return &p, nil
}

func (s *Service) GetPayment(ctx context.Context, id string) (*Payment, error) {
	var (
		p           Payment
		clientID    pgtype.Text
		clientName  pgtype.Text
		rate        pgtype.Int8
		reversedAt  pgtype.Timestamptz
		reversedBy  pgtype.Text
		reason      pgtype.Text
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT p.id::text, p.client_id::text, c.full_name, p.cash_account_id::text,
		       p.received_amount, p.received_currency, p.exchange_rate_applied,
		       p.status, p.sync_status, p.paid_at, p.created_by::text, p.created_at,
		       p.reversed_at, p.reversed_by::text, p.reversal_reason
		FROM payments p
		LEFT JOIN clients c ON c.id = p.client_id
		WHERE p.id = $1::uuid`, id,
	).Scan(&p.ID, &clientID, &clientName, &p.CashAccountID, &p.ReceivedAmount, &p.ReceivedCurrency, &rate,
		&p.Status, &p.SyncStatus, &p.PaidAt, &p.CreatedBy, &p.CreatedAt, &reversedAt, &reversedBy, &reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPaymentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le paiement: %w", err)
	}
	if clientID.Valid {
		p.ClientID = &clientID.String
	}
	if clientName.Valid {
		p.ClientName = &clientName.String
	}
	if rate.Valid {
		v := rate.Int64
		p.ExchangeRateApplied = &v
	}
	if reversedAt.Valid {
		p.ReversedAt = &reversedAt.Time
	}
	if reversedBy.Valid {
		p.ReversedBy = &reversedBy.String
	}
	if reason.Valid {
		p.ReversalReason = &reason.String
	}

	allocRows, err := s.Pool.Query(ctx, `
		SELECT pa.id::text, pa.payment_id::text, pa.service_record_id::text, sr.reference,
		       pa.debt_settled_amount, pa.debt_currency, pa.received_portion_amount
		FROM payment_allocations pa
		JOIN service_records sr ON sr.id = pa.service_record_id
		WHERE pa.payment_id = $1::uuid
		ORDER BY pa.created_at`, id)
	if err != nil {
		return nil, fmt.Errorf("charger les allocations: %w", err)
	}
	defer allocRows.Close()

	p.Allocations = make([]PaymentAllocation, 0)
	for allocRows.Next() {
		var a PaymentAllocation
		if err := allocRows.Scan(&a.ID, &a.PaymentID, &a.ServiceRecordID, &a.ServiceReference,
			&a.DebtSettledAmount, &a.DebtCurrency, &a.ReceivedPortionAmount); err != nil {
			return nil, fmt.Errorf("lire une allocation: %w", err)
		}
		p.Allocations = append(p.Allocations, a)
	}
	if err := allocRows.Err(); err != nil {
		return nil, err
	}

	adv, err := s.getAdvanceByPayment(ctx, id)
	if err != nil && !errors.Is(err, ErrAdvanceNotFound) {
		return nil, err
	}
	p.Advance = adv

	return &p, nil
}

func (s *Service) ListPayments(ctx context.Context, clientID, accountID string, limit int) ([]Payment, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT p.id::text, p.client_id::text, c.full_name, p.cash_account_id::text,
		       p.received_amount, p.received_currency, p.exchange_rate_applied,
		       p.status, p.sync_status, p.paid_at, p.created_by::text, p.created_at,
		       p.reversed_at, p.reversed_by::text, p.reversal_reason
		FROM payments p
		LEFT JOIN clients c ON c.id = p.client_id
		WHERE ($1 = '' OR p.client_id::text = $1)
		  AND ($2 = '' OR p.cash_account_id::text = $2)
		ORDER BY p.paid_at DESC
		LIMIT $3`, clientID, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les paiements: %w", err)
	}
	defer rows.Close()

	list := make([]Payment, 0)
	for rows.Next() {
		var (
			p          Payment
			cid        pgtype.Text
			cname      pgtype.Text
			rate       pgtype.Int8
			reversedAt pgtype.Timestamptz
			reversedBy pgtype.Text
			reason     pgtype.Text
		)
		if err := rows.Scan(&p.ID, &cid, &cname, &p.CashAccountID, &p.ReceivedAmount, &p.ReceivedCurrency, &rate,
			&p.Status, &p.SyncStatus, &p.PaidAt, &p.CreatedBy, &p.CreatedAt, &reversedAt, &reversedBy, &reason); err != nil {
			return nil, fmt.Errorf("lire un paiement: %w", err)
		}
		if cid.Valid {
			p.ClientID = &cid.String
		}
		if cname.Valid {
			p.ClientName = &cname.String
		}
		if rate.Valid {
			v := rate.Int64
			p.ExchangeRateApplied = &v
		}
		if reversedAt.Valid {
			p.ReversedAt = &reversedAt.Time
		}
		if reversedBy.Valid {
			p.ReversedBy = &reversedBy.String
		}
		if reason.Valid {
			p.ReversalReason = &reason.String
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// ReversePayment contre-passe un paiement (ADMIN). Aucune suppression physique.
func (s *Service) ReversePayment(ctx context.Context, id, reason string, actor Actor) (*Payment, error) {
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
		p          Payment
		clientID   pgtype.Text
		reversedBy pgtype.Text
		reasonOut  pgtype.Text
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, client_id::text, cash_account_id::text, received_amount, received_currency,
		       status, sync_status, paid_at, created_by::text, created_at
		FROM payments
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&p.ID, &clientID, &p.CashAccountID, &p.ReceivedAmount, &p.ReceivedCurrency,
		&p.Status, &p.SyncStatus, &p.PaidAt, &p.CreatedBy, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPaymentNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le paiement: %w", err)
	}
	if clientID.Valid {
		p.ClientID = &clientID.String
	}
	if p.Status == "REVERSED" {
		return nil, ErrAlreadyReversed
	}

	// Bloque la contre-passation si une avance liée a déjà été consommée.
	var (
		advID        string
		advInitial   int64
		advRemaining int64
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, initial_amount, remaining_amount
		FROM advances
		WHERE source_payment_id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&advID, &advInitial, &advRemaining)
	switch {
	case err == nil:
		if advRemaining != advInitial {
			return nil, ErrAdvanceInUse
		}
		if _, err := tx.Exec(ctx, `UPDATE advances SET remaining_amount = 0, updated_at = NOW() WHERE id = $1::uuid`, advID); err != nil {
			return nil, fmt.Errorf("annuler l'avance: %w", err)
		}
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return nil, fmt.Errorf("charger l'avance du paiement: %w", err)
	}

	type allocRow struct {
		ID          string
		ServiceID   string
		DebtSettled int64
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, service_record_id::text, debt_settled_amount
		FROM payment_allocations
		WHERE payment_id = $1::uuid`, id)
	if err != nil {
		return nil, fmt.Errorf("charger les allocations: %w", err)
	}
	allocs := make([]allocRow, 0)
	for rows.Next() {
		var a allocRow
		if err := rows.Scan(&a.ID, &a.ServiceID, &a.DebtSettled); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire une allocation: %w", err)
		}
		allocs = append(allocs, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(allocs, func(i, j int) bool { return allocs[i].ServiceID < allocs[j].ServiceID })

	for _, a := range allocs {
		st, err := lockService(ctx, tx, a.ServiceID)
		if err != nil {
			return nil, err
		}
		newPaid := st.Paid - a.DebtSettled
		if newPaid < 0 {
			return nil, fmt.Errorf("incohérence de solde sur la prestation %s", st.Reference)
		}
		newStatus := "UNPAID"
		switch {
		case newPaid == st.Total:
			newStatus = "PAID"
		case newPaid > 0:
			newStatus = "PARTIAL"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE service_records SET paid_amount = $2, status = $3, updated_at = NOW()
			WHERE id = $1::uuid`, a.ServiceID, newPaid, newStatus); err != nil {
			return nil, fmt.Errorf("contre-passer l'allocation: %w", err)
		}
	}

	err = tx.QueryRow(ctx, `
		UPDATE payments
		SET status = 'REVERSED', reversed_at = NOW(), reversed_by = $2::uuid, reversal_reason = $3
		WHERE id = $1::uuid
		RETURNING reversed_at, reversed_by::text, reversal_reason`,
		id, actor.UserID, reason,
	).Scan(&p.ReversedAt, &reversedBy, &reasonOut)
	if err != nil {
		return nil, fmt.Errorf("contre-passer le paiement: %w", err)
	}
	p.Status = "REVERSED"
	if reversedBy.Valid {
		p.ReversedBy = &reversedBy.String
	}
	if reasonOut.Valid {
		p.ReversalReason = &reasonOut.String
	}

	var originTxID string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM cash_transactions
		WHERE source_type = 'PAYMENT' AND source_id = $1::uuid AND direction = 'IN'
		  AND reverses_transaction_id IS NULL
		ORDER BY occurred_at
		LIMIT 1
		FOR UPDATE`, id,
	).Scan(&originTxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("transaction de caisse d'origine introuvable pour le paiement %s", id)
	}
	if err != nil {
		return nil, fmt.Errorf("charger la transaction d'origine: %w", err)
	}

	if _, _, err := insertCashTx(ctx, tx, p.CashAccountID, "OUT", p.ReceivedAmount, "REVERSAL", p.ID, &originTxID, nil, actor.UserID); err != nil {
		return nil, err
	}
	if err := applyBalance(ctx, tx, p.CashAccountID, -p.ReceivedAmount); err != nil {
		return nil, err
	}

	if err := writeAudit(ctx, tx, actor, "PAYMENT_REVERSED", "payments", p.ID,
		map[string]any{"status": "VALID", "received_amount": p.ReceivedAmount},
		map[string]any{"status": "REVERSED", "reason": reason},
		&reason); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la contre-passation: %w", err)
	}

	reloaded, err := s.GetPayment(ctx, id)
	if err != nil {
		return nil, err
	}
	return reloaded, nil
}

func (s *Service) getAdvanceByPayment(ctx context.Context, paymentID string) (*Advance, error) {
	var (
		a     Advance
		cname pgtype.Text
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT a.id::text, a.client_id::text, c.full_name, a.source_payment_id::text,
		       a.initial_amount, a.remaining_amount, a.currency, a.created_at, a.updated_at
		FROM advances a
		JOIN clients c ON c.id = a.client_id
		WHERE a.source_payment_id = $1::uuid`, paymentID,
	).Scan(&a.ID, &a.ClientID, &cname, &a.SourcePaymentID, &a.InitialAmount, &a.RemainingAmount,
		&a.Currency, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAdvanceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger l'avance: %w", err)
	}
	if cname.Valid {
		a.ClientName = &cname.String
	}
	return &a, nil
}
