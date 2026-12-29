package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"imprimerie-api/internal/clients"
)

type CreateInvoiceItem struct {
	Description string     `json:"description"`
	Quantity    int        `json:"quantity"`
	UnitPrice   int64      `json:"unit_price"`
	DeliveredAt *time.Time `json:"delivered_at"`
}

type CreateInvoiceInput struct {
	ClientID *string             `json:"client_id"`
	Currency string              `json:"currency"`
	Notes    string              `json:"notes"`
	Items    []CreateInvoiceItem `json:"items"`
}

func (s *Service) CreateInvoice(ctx context.Context, in CreateInvoiceInput, createdBy string) (*Invoice, error) {
	if in.ClientID == nil || !isUUID(*in.ClientID) {
		return nil, fmt.Errorf("%w: client_id est obligatoire pour une facture", ErrInvalidInput)
	}
	if !validCurrency(in.Currency) {
		return nil, fmt.Errorf("%w: currency doit être USD ou CDF", ErrInvalidInput)
	}
	if len(in.Items) == 0 || len(in.Items) > 100 {
		return nil, fmt.Errorf("%w: une facture doit contenir entre 1 et 100 prestations", ErrInvalidInput)
	}
	notes := strings.TrimSpace(in.Notes)
	if len(notes) > 2000 {
		return nil, fmt.Errorf("%w: notes limitées à 2000 caractères", ErrInvalidInput)
	}

	totals := make([]int64, len(in.Items))
	var invoiceTotal int64
	for i, item := range in.Items {
		if strings.TrimSpace(item.Description) == "" || len(item.Description) > 500 {
			return nil, fmt.Errorf("%w: item %d: description obligatoire (500 caractères max)", ErrInvalidInput, i+1)
		}
		total, err := validateAmounts(item.Quantity, item.UnitPrice)
		if err != nil {
			return nil, fmt.Errorf("item %d: %w", i+1, err)
		}
		if item.DeliveredAt != nil && item.DeliveredAt.After(time.Now().Add(time.Minute)) {
			return nil, fmt.Errorf("%w: item %d: delivered_at ne peut pas être dans le futur", ErrInvalidInput, i+1)
		}
		if invoiceTotal > (1<<62)-total {
			return nil, fmt.Errorf("%w: montant total de la facture trop élevé", ErrInvalidInput)
		}
		invoiceTotal += total
		totals[i] = total
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		category   clients.Category
		clientName string
	)
	err = tx.QueryRow(ctx, `
		SELECT category, full_name FROM clients
		WHERE id = $1::uuid
		FOR UPDATE`, *in.ClientID,
	).Scan(&category, &clientName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrClientNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le client: %w", err)
	}

	credit, rules, err := s.evaluateCredit(ctx, tx, *in.ClientID, category, invoiceTotal, in.Currency, nil)
	if err != nil {
		return nil, err
	}

	var seq int64
	if err := tx.QueryRow(ctx, `SELECT nextval('invoice_number_seq')`).Scan(&seq); err != nil {
		return nil, fmt.Errorf("générer le numéro de facture: %w", err)
	}
	invoiceNumber := fmt.Sprintf("FAC-%d-%04d", time.Now().In(s.Location).Year(), seq)

	notesTx := pgtype.Text{}
	if notes != "" {
		notesTx = pgtype.Text{String: notes, Valid: true}
	}

	var inv Invoice
	err = tx.QueryRow(ctx, `
		INSERT INTO invoices (invoice_number, client_id, client_name_snapshot, currency, notes, created_by)
		VALUES ($1, $2::uuid, $3, $4, $5, $6::uuid)
		RETURNING id::text, invoice_number, client_id::text, client_name_snapshot, currency, notes, issued_at, created_by::text`,
		invoiceNumber, *in.ClientID, clientName, in.Currency, notesTx, createdBy,
	).Scan(&inv.ID, &inv.InvoiceNumber, &inv.ClientID, &inv.ClientNameSnapshot, &inv.Currency, &notesTx, &inv.IssuedAt, &inv.CreatedBy)
	if err != nil {
		return nil, fmt.Errorf("créer la facture: %w", err)
	}
	if notesTx.Valid {
		inv.Notes = &notesTx.String
	}

	services := make([]ServiceRecord, 0, len(in.Items))
	for i, item := range in.Items {
		dueDate := s.computeDueDate(item.DeliveredAt, category, rules)
		reference, err := nextReference(ctx, tx, s.Location)
		if err != nil {
			return nil, err
		}

		var dueTx pgtype.Date
		if dueDate != nil {
			parsed, _ := time.Parse("2006-01-02", *dueDate)
			dueTx = pgtype.Date{Time: parsed, Valid: true}
		}
		var deliveredTx pgtype.Timestamptz
		if item.DeliveredAt != nil {
			deliveredTx = pgtype.Timestamptz{Time: *item.DeliveredAt, Valid: true}
		}

		var sr ServiceRecord
		err = tx.QueryRow(ctx, `
			INSERT INTO service_records
			    (reference, client_id, invoice_id, description, quantity, unit_price, total_amount, currency,
			     status, delivered_at, due_date, sync_status, created_by)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, 'UNPAID', $9, $10, 'CONFIRMED', $11::uuid)
			RETURNING id::text, created_at`,
			reference, *in.ClientID, inv.ID, strings.TrimSpace(item.Description), item.Quantity, item.UnitPrice,
			totals[i], in.Currency, deliveredTx, dueTx, createdBy,
		).Scan(&sr.ID, &sr.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("créer la prestation de la facture: %w", err)
		}

		sr.Reference = reference
		sr.ClientID = in.ClientID
		sr.ClientName = &clientName
		sr.InvoiceID = &inv.ID
		sr.Description = strings.TrimSpace(item.Description)
		sr.Quantity = item.Quantity
		sr.UnitPrice = item.UnitPrice
		sr.TotalAmount = totals[i]
		sr.Balance = totals[i]
		sr.Currency = in.Currency
		sr.Status = StatusUnpaid
		sr.DeliveredAt = item.DeliveredAt
		sr.DueDate = dueDate
		sr.SyncStatus = SyncConfirmed
		s.applyOverdue(&sr)
		services = append(services, sr)

		if i == 0 && credit.OverrideUsed && credit.Approval != nil {
			if category == clients.CategoryBusiness {
				if err := s.recordCreditException(ctx, tx, credit.Approval, *in.ClientID, &sr.ID,
					credit.ExistingDebtUSDCents, credit.TotalDebtUSDCents-credit.LimitUSDCents, credit.RateUsed); err != nil {
					return nil, err
				}
			}
			if err := linkApprovalToService(ctx, tx, credit.Approval, sr.ID); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la facture: %w", err)
	}

	inv.TotalAmount = invoiceTotal
	inv.Services = services

	return &inv, nil
}

func (s *Service) ListInvoices(ctx context.Context, clientID string, limit int) ([]Invoice, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT i.id::text, i.invoice_number, i.client_id::text, i.client_name_snapshot, i.currency, i.notes, i.issued_at,
		       COALESCE((SELECT SUM(sr.total_amount) FROM service_records sr
		                 WHERE sr.invoice_id = i.id AND sr.status <> 'CANCELLED'), 0)::bigint,
		       i.created_by::text
		FROM invoices i
		WHERE ($1 = '' OR i.client_id::text = $1)
		ORDER BY i.issued_at DESC
		LIMIT $2`,
		clientID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les factures: %w", err)
	}
	defer rows.Close()

	list := make([]Invoice, 0)
	for rows.Next() {
		var (
			inv   Invoice
			notes pgtype.Text
		)
		if err := rows.Scan(&inv.ID, &inv.InvoiceNumber, &inv.ClientID, &inv.ClientNameSnapshot,
			&inv.Currency, &notes, &inv.IssuedAt, &inv.TotalAmount, &inv.CreatedBy); err != nil {
			return nil, fmt.Errorf("lire une facture: %w", err)
		}
		if notes.Valid {
			inv.Notes = &notes.String
		}
		list = append(list, inv)
	}
	return list, rows.Err()
}

func (s *Service) GetInvoice(ctx context.Context, id string) (*Invoice, error) {
	var (
		inv   Invoice
		notes pgtype.Text
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT i.id::text, i.invoice_number, i.client_id::text, i.client_name_snapshot, i.currency, i.notes, i.issued_at,
		       i.created_by::text
		FROM invoices i
		WHERE i.id = $1::uuid`, id,
	).Scan(&inv.ID, &inv.InvoiceNumber, &inv.ClientID, &inv.ClientNameSnapshot, &inv.Currency, &notes, &inv.IssuedAt, &inv.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvoiceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la facture: %w", err)
	}
	if notes.Valid {
		inv.Notes = &notes.String
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT `+serviceSelectColumns+`
		FROM service_records sr
		LEFT JOIN clients c ON c.id = sr.client_id
		WHERE sr.invoice_id = $2::uuid
		ORDER BY sr.created_at`,
		s.Today(), id)
	if err != nil {
		return nil, fmt.Errorf("lister les prestations de la facture: %w", err)
	}
	defer rows.Close()

	inv.Services = make([]ServiceRecord, 0)
	for rows.Next() {
		sr, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		if sr.Status != StatusCancelled {
			inv.TotalAmount += sr.TotalAmount
		}
		inv.Services = append(inv.Services, *sr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &inv, nil
}
