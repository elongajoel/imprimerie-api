package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

var validRequestTypes = map[string]bool{
	"REGULAR_CREDIT_OVERRIDE": true,
	"BUSINESS_LIMIT_OVERRIDE": true,
	"ADVANCE_REFUND":          true,
}

const approvalSelect = `
	SELECT ar.id::text, ar.request_type, ar.client_id::text, c.full_name,
	       ar.service_record_id::text, sr.reference,
	       ar.advance_id::text, ar.requested_amount, ar.currency, ar.reason, ar.status,
	       ar.requested_by::text, ru.username,
	       ar.reviewed_by::text, vu.username,
	       ar.review_note, ar.reviewed_at, ar.created_at
	FROM approval_requests ar
	JOIN clients c ON c.id = ar.client_id
	JOIN users ru ON ru.id = ar.requested_by
	LEFT JOIN users vu ON vu.id = ar.reviewed_by
	LEFT JOIN service_records sr ON sr.id = ar.service_record_id`

func scanApproval(row pgx.Row) (*ApprovalRequest, error) {
	var (
		a         ApprovalRequest
		serviceID pgtype.Text
		serviceRef pgtype.Text
		advanceID pgtype.Text
		reviewedBy pgtype.Text
		reviewedName pgtype.Text
		reviewNote pgtype.Text
		reviewedAt pgtype.Timestamptz
	)
	err := row.Scan(&a.ID, &a.RequestType, &a.ClientID, &a.ClientName,
		&serviceID, &serviceRef, &advanceID, &a.RequestedAmount, &a.Currency, &a.Reason, &a.Status,
		&a.RequestedBy, &a.RequestedByName, &reviewedBy, &reviewedName,
		&reviewNote, &reviewedAt, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	if serviceID.Valid {
		a.ServiceRecordID = &serviceID.String
	}
	if serviceRef.Valid {
		a.ServiceReference = &serviceRef.String
	}
	if advanceID.Valid {
		a.AdvanceID = &advanceID.String
	}
	if reviewedBy.Valid {
		a.ReviewedBy = &reviewedBy.String
	}
	if reviewedName.Valid {
		a.ReviewedByName = &reviewedName.String
	}
	if reviewNote.Valid {
		a.ReviewNote = &reviewNote.String
	}
	if reviewedAt.Valid {
		a.ReviewedAt = &reviewedAt.Time
	}
	return &a, nil
}

func (s *Service) CreateApproval(ctx context.Context, in CreateApprovalInput, actor Actor) (*ApprovalRequest, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	a, err := s.CreateApprovalTx(ctx, tx, in, actor)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la demande: %w", err)
	}
	return a, nil
}

func (s *Service) CreateApprovalTx(ctx context.Context, tx pgx.Tx, in CreateApprovalInput, actor Actor) (*ApprovalRequest, error) {
	requestType := strings.ToUpper(strings.TrimSpace(in.RequestType))
	if !validRequestTypes[requestType] {
		return nil, validationError("request_type doit être REGULAR_CREDIT_OVERRIDE, BUSINESS_LIMIT_OVERRIDE ou ADVANCE_REFUND")
	}
	if !isUUID(in.ClientID) {
		return nil, validationError("client_id invalide")
	}
	if in.RequestedAmount <= 0 {
		return nil, validationError("requested_amount doit être un entier strictement positif")
	}
	if !validCurrency(in.Currency) {
		return nil, validationError("currency doit être USD ou CDF")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" || len(reason) > 500 {
		return nil, validationError("le motif est obligatoire (500 caractères max)")
	}
	if in.ServiceRecordID != "" && !isUUID(in.ServiceRecordID) {
		return nil, validationError("service_record_id invalide")
	}
	if in.AdvanceID != "" && !isUUID(in.AdvanceID) {
		return nil, validationError("advance_id invalide")
	}

	var clientExists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM clients WHERE id = $1::uuid)`, in.ClientID).Scan(&clientExists)
	if err != nil {
		return nil, fmt.Errorf("vérifier le client: %w", err)
	}
	if !clientExists {
		return nil, ErrClientNotFound
	}

	serviceID := pgtype.Text{}
	advanceID := pgtype.Text{}

	switch requestType {
	case "REGULAR_CREDIT_OVERRIDE", "BUSINESS_LIMIT_OVERRIDE":
		if in.AdvanceID != "" {
			return nil, validationError("advance_id ne s'applique pas à une dérogation de crédit")
		}
		if in.ServiceRecordID != "" {
			var (
				svcClient  string
				svcCurrency string
				svcStatus  string
			)
			err := tx.QueryRow(ctx, `
				SELECT client_id::text, currency, status
				FROM service_records WHERE id = $1::uuid`, in.ServiceRecordID,
			).Scan(&svcClient, &svcCurrency, &svcStatus)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrServiceNotFound
			}
			if err != nil {
				return nil, fmt.Errorf("charger la prestation: %w", err)
			}
			if svcClient != in.ClientID {
				return nil, validationError("la prestation n'appartient pas à ce client")
			}
			if svcStatus == "CANCELLED" {
				return nil, validationError("la prestation est annulée")
			}
			if svcCurrency != in.Currency {
				return nil, validationError("la devise ne correspond pas à celle de la prestation")
			}
			serviceID = pgtype.Text{String: in.ServiceRecordID, Valid: true}
		}

		var duplicate bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM approval_requests
				WHERE request_type = $1 AND status = 'PENDING' AND client_id = $2::uuid
				  AND (($3::uuid IS NOT NULL AND service_record_id = $3::uuid)
				       OR ($3::uuid IS NULL AND service_record_id IS NULL))
			)`, requestType, in.ClientID, serviceID,
		).Scan(&duplicate); err != nil {
			return nil, fmt.Errorf("vérifier les demandes en attente: %w", err)
		}
		if duplicate {
			return nil, ErrDuplicatePending
		}

	case "ADVANCE_REFUND":
		if in.ServiceRecordID != "" {
			return nil, validationError("service_record_id ne s'applique pas à un remboursement d'avance")
		}
		if in.AdvanceID == "" {
			return nil, validationError("advance_id est obligatoire pour un remboursement d'avance")
		}
		var (
			advClient    string
			advCurrency  string
			advRemaining int64
		)
		err := tx.QueryRow(ctx, `
			SELECT client_id::text, currency, remaining_amount
			FROM advances WHERE id = $1::uuid`, in.AdvanceID,
		).Scan(&advClient, &advCurrency, &advRemaining)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdvanceNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("charger l'avance: %w", err)
		}
		if advClient != in.ClientID {
			return nil, validationError("l'avance n'appartient pas à ce client")
		}
		if advCurrency != in.Currency {
			return nil, validationError("la devise ne correspond pas à celle de l'avance")
		}
		if in.RequestedAmount > advRemaining {
			return nil, validationError("le montant demandé dépasse le solde de l'avance")
		}
		advanceID = pgtype.Text{String: in.AdvanceID, Valid: true}

		var duplicate bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM approval_requests
				WHERE request_type = 'ADVANCE_REFUND' AND status = 'PENDING' AND advance_id = $1::uuid
			)`, in.AdvanceID,
		).Scan(&duplicate); err != nil {
			return nil, fmt.Errorf("vérifier les demandes en attente: %w", err)
		}
		if duplicate {
			return nil, ErrDuplicatePending
		}
	}

	var approvalID string
	err = tx.QueryRow(ctx, `
		INSERT INTO approval_requests
		    (request_type, client_id, service_record_id, advance_id, requested_amount, currency, reason, requested_by)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8::uuid)
		RETURNING id::text`,
		requestType, in.ClientID, serviceID, advanceID, in.RequestedAmount, in.Currency, reason, actor.UserID,
	).Scan(&approvalID)
	if err != nil {
		return nil, fmt.Errorf("enregistrer la demande: %w", err)
	}

	refType := "approval_request"
	if err := s.notifyAdmins(ctx, tx, actor.UserID, "APPROVAL_REQUESTED",
		"Nouvelle demande d'approbation",
		fmt.Sprintf("%s — %s %d %s : %s", requestType, in.Currency, in.RequestedAmount, "", reason),
		&refType, &approvalID); err != nil {
		return nil, err
	}

	if err := s.writeAudit(ctx, tx, actor, "APPROVAL_REQUESTED", "approval_requests", approvalID,
		nil, map[string]any{"request_type": requestType, "status": "PENDING", "requested_amount": in.RequestedAmount},
		&reason, &approvalID); err != nil {
		return nil, err
	}

	return s.getApproval(ctx, tx, approvalID)
}

func (s *Service) notifyAdmins(ctx context.Context, tx pgx.Tx, exceptUserID, notifType, title, body string,
	refType, refID *string) error {
	rows, err := tx.Query(ctx, `
		SELECT id::text FROM users
		WHERE role = 'ADMIN' AND is_active AND id <> $1::uuid`, exceptUserID)
	if err != nil {
		return fmt.Errorf("lister les administrateurs: %w", err)
	}
	var admins []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("lire un administrateur: %w", err)
		}
		admins = append(admins, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("lister les administrateurs: %w", err)
	}

	for _, adminID := range admins {
		if err := s.notify(ctx, tx, adminID, notifType, title, body, refType, refID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ReviewApproval(ctx context.Context, id string, in ReviewApprovalInput, actor Actor) (*ApprovalRequest, error) {
	decision := strings.ToUpper(strings.TrimSpace(in.Decision))
	if decision != "APPROVED" && decision != "REJECTED" {
		return nil, validationError("decision doit être APPROVED ou REJECTED")
	}
	note := strings.TrimSpace(in.Note)
	if decision == "REJECTED" && note == "" {
		return nil, validationError("un motif est obligatoire pour un refus")
	}
	if len(note) > 500 {
		return nil, validationError("la note est limitée à 500 caractères")
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		requestedBy string
		status      string
	)
	err = tx.QueryRow(ctx, `
		SELECT requested_by::text, status
		FROM approval_requests
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&requestedBy, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrApprovalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la demande: %w", err)
	}
	if status != "PENDING" {
		return nil, ErrNotPending
	}
	if requestedBy == actor.UserID {
		return nil, ErrSelfReview
	}

	var noteTx pgtype.Text
	if note != "" {
		noteTx = pgtype.Text{String: note, Valid: true}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE approval_requests
		SET status = $2, reviewed_by = $3::uuid, review_note = $4, reviewed_at = NOW()
		WHERE id = $1::uuid`, id, decision, actor.UserID, noteTx,
	); err != nil {
		return nil, fmt.Errorf("enregistrer la décision: %w", err)
	}

	action := "APPROVAL_APPROVED"
	title := "Demande approuvée"
	if decision == "REJECTED" {
		action = "APPROVAL_REJECTED"
		title = "Demande refusée"
	}
	body := note
	if body == "" {
		body = "Votre demande a été " + map[string]string{"APPROVED": "approuvée", "REJECTED": "refusée"}[decision] + "."
	}
	refType := "approval_request"
	if err := s.notify(ctx, tx, requestedBy, "APPROVAL_DECIDED", title, body, &refType, &id); err != nil {
		return nil, err
	}

	var reasonPtr *string
	if note != "" {
		reasonPtr = &note
	}
	if err := s.writeAudit(ctx, tx, actor, action, "approval_requests", id,
		map[string]any{"status": "PENDING"}, map[string]any{"status": decision}, reasonPtr, &id); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la décision: %w", err)
	}

	return s.GetApproval(ctx, id)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) GetApproval(ctx context.Context, id string) (*ApprovalRequest, error) {
	return s.getApproval(ctx, s.Pool, id)
}

func (s *Service) getApproval(ctx context.Context, q querier, id string) (*ApprovalRequest, error) {
	a, err := scanApproval(q.QueryRow(ctx, approvalSelect+` WHERE ar.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrApprovalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la demande: %w", err)
	}
	return a, nil
}

func (s *Service) ListApprovals(ctx context.Context, status, requestType, clientID string, limit int) ([]ApprovalRequest, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	requestType = strings.ToUpper(strings.TrimSpace(requestType))

	rows, err := s.Pool.Query(ctx, approvalSelect+`
		WHERE ($1 = '' OR ar.status = $1)
		  AND ($2 = '' OR ar.request_type = $2)
		  AND ($3 = '' OR ar.client_id = $3::uuid)
		ORDER BY ar.created_at DESC
		LIMIT $4`, status, requestType, clientID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les demandes: %w", err)
	}
	defer rows.Close()

	list := make([]ApprovalRequest, 0)
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("lire une demande: %w", err)
		}
		list = append(list, *a)
	}
	return list, rows.Err()
}

func (s *Service) ListCreditExceptions(ctx context.Context, clientID string, limit int) ([]CreditException, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT ce.id::text, ce.approval_request_id::text, ce.client_id::text, c.full_name,
		       ce.service_record_id::text, sr.reference,
		       ce.existing_debt_usd_cents, ce.overflow_amount_usd_cents, ce.exchange_rate_used,
		       ce.approved_by::text, u.username, ce.approved_at
		FROM credit_exceptions ce
		JOIN clients c ON c.id = ce.client_id
		JOIN users u ON u.id = ce.approved_by
		LEFT JOIN service_records sr ON sr.id = ce.service_record_id
		WHERE ($1 = '' OR ce.client_id = $1::uuid)
		ORDER BY ce.approved_at DESC
		LIMIT $2`, clientID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les dérogations: %w", err)
	}
	defer rows.Close()

	list := make([]CreditException, 0)
	for rows.Next() {
		var (
			ce       CreditException
			serviceID pgtype.Text
			serviceRef pgtype.Text
		)
		if err := rows.Scan(&ce.ID, &ce.ApprovalRequestID, &ce.ClientID, &ce.ClientName,
			&serviceID, &serviceRef, &ce.ExistingDebtUSDCents, &ce.OverflowAmountUSDCents,
			&ce.ExchangeRateUsed, &ce.ApprovedBy, &ce.ApprovedByName, &ce.ApprovedAt); err != nil {
			return nil, fmt.Errorf("lire une dérogation: %w", err)
		}
		if serviceID.Valid {
			ce.ServiceRecordID = &serviceID.String
		}
		if serviceRef.Valid {
			ce.ServiceReference = &serviceRef.String
		}
		list = append(list, ce)
	}
	return list, rows.Err()
}

func (s *Service) todayRange(date string) (time.Time, time.Time, error) {
	start, err := time.ParseInLocation("2006-01-02", date, s.Location)
	if err != nil {
		return time.Time{}, time.Time{}, validationError("date invalide, format attendu AAAA-MM-JJ")
	}
	return start, start.AddDate(0, 0, 1), nil
}
