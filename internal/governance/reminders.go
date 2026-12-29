package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (s *Service) CreateReminder(ctx context.Context, in CreateReminderInput, actor Actor) (*Reminder, error) {
	if !isUUID(in.ClientID) {
		return nil, validationError("client_id invalide")
	}
	if in.TotalDueAmount <= 0 {
		return nil, validationError("total_due_amount doit être un entier strictement positif")
	}
	if !validCurrency(in.Currency) {
		return nil, validationError("currency doit être USD ou CDF")
	}
	message := strings.TrimSpace(in.MessageText)
	if message == "" || len(message) > 1000 {
		return nil, validationError("message_text est obligatoire (1000 caractères max)")
	}
	if len(in.ServiceRecordIDs) == 0 {
		return nil, validationError("au moins une prestation est obligatoire")
	}

	seen := make(map[string]bool, len(in.ServiceRecordIDs))
	ids := make([]string, 0, len(in.ServiceRecordIDs))
	for _, id := range in.ServiceRecordIDs {
		if !isUUID(id) {
			return nil, validationError("service_record_ids contient un identifiant invalide")
		}
		if seen[id] {
			return nil, validationError("service_record_ids contient un doublon")
		}
		seen[id] = true
		ids = append(ids, id)
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var clientName string
	err = tx.QueryRow(ctx, `SELECT full_name FROM clients WHERE id = $1::uuid`, in.ClientID).Scan(&clientName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrClientNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le client: %w", err)
	}

	rows, err := tx.Query(ctx, `
		SELECT reference, currency, total_amount - paid_amount AS balance, status
		FROM service_records
		WHERE id = ANY($1::uuid[]) AND client_id = $2::uuid`, ids, in.ClientID)
	if err != nil {
		return nil, fmt.Errorf("charger les prestations: %w", err)
	}
	var (
		references []string
		total      int64
		found      int
	)
	for rows.Next() {
		var (
			ref      string
			currency string
			balance  int64
			status   string
		)
		if err := rows.Scan(&ref, &currency, &balance, &status); err != nil {
			rows.Close()
			return nil, fmt.Errorf("lire une prestation: %w", err)
		}
		if status == "CANCELLED" {
			rows.Close()
			return nil, validationError("la prestation " + ref + " est annulée")
		}
		if currency != in.Currency {
			rows.Close()
			return nil, validationError("toutes les prestations doivent être dans la même devise que le rappel")
		}
		if balance > 0 {
			total += balance
		}
		references = append(references, ref)
		found++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("charger les prestations: %w", err)
	}
	if found != len(ids) {
		return nil, validationError("certaines prestations sont introuvables pour ce client")
	}
	if total != in.TotalDueAmount {
		return nil, validationError(fmt.Sprintf("total_due_amount ne correspond pas au solde calculé (%d)", total))
	}

	var reminderID string
	err = tx.QueryRow(ctx, `
		INSERT INTO reminders
		    (client_id, total_due_amount, currency, service_references, message_text, confirmed_sent, sent_by)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::uuid)
		RETURNING id::text`,
		in.ClientID, in.TotalDueAmount, in.Currency, references, message, in.ConfirmedSent, actor.UserID,
	).Scan(&reminderID)
	if err != nil {
		return nil, fmt.Errorf("enregistrer le rappel: %w", err)
	}

	if err := s.writeAudit(ctx, tx, actor, "REMINDER_CREATED", "reminders", reminderID,
		nil, map[string]any{"client_id": in.ClientID, "total_due_amount": in.TotalDueAmount, "currency": in.Currency},
		nil, nil); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider le rappel: %w", err)
	}

	var r Reminder
	err = s.Pool.QueryRow(ctx, `
		SELECT r.id::text, r.client_id::text, c.full_name, r.total_due_amount, r.currency,
		       r.service_references, r.message_text, r.confirmed_sent, u.username, r.created_at
		FROM reminders r
		JOIN clients c ON c.id = r.client_id
		JOIN users u ON u.id = r.sent_by
		WHERE r.id = $1::uuid`, reminderID,
	).Scan(&r.ID, &r.ClientID, &r.ClientName, &r.TotalDueAmount, &r.Currency,
		&r.ServiceReferences, &r.MessageText, &r.ConfirmedSent, &r.SentByName, &r.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("recharger le rappel: %w", err)
	}
	return &r, nil
}

func (s *Service) ListReminders(ctx context.Context, clientID string, limit int) ([]Reminder, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT r.id::text, r.client_id::text, c.full_name, r.total_due_amount, r.currency,
		       r.service_references, r.message_text, r.confirmed_sent, u.username, r.created_at
		FROM reminders r
		JOIN clients c ON c.id = r.client_id
		JOIN users u ON u.id = r.sent_by
		WHERE ($1 = '' OR r.client_id = $1::uuid)
		ORDER BY r.created_at DESC
		LIMIT $2`, clientID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les rappels: %w", err)
	}
	defer rows.Close()

	list := make([]Reminder, 0)
	for rows.Next() {
		var r Reminder
		if err := rows.Scan(&r.ID, &r.ClientID, &r.ClientName, &r.TotalDueAmount, &r.Currency,
			&r.ServiceReferences, &r.MessageText, &r.ConfirmedSent, &r.SentByName, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("lire un rappel: %w", err)
		}
		list = append(list, r)
	}
	return list, rows.Err()
}
