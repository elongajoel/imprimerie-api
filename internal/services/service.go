package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"imprimerie-api/internal/clients"
)

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

func (s *Service) Today() string {
	return time.Now().In(s.Location).Format("2006-01-02")
}

// serviceSelectColumns expose les colonnes communes ; $1 doit toujours être la date du jour (texte).
const serviceSelectColumns = `
	sr.id::text, sr.reference, sr.client_id::text, c.full_name, sr.invoice_id::text,
	sr.description, sr.quantity, sr.unit_price, sr.total_amount, sr.paid_amount,
	sr.currency, sr.status, sr.delivered_at, sr.due_date, sr.sync_status, sr.created_at,
	(sr.due_date IS NOT NULL AND sr.due_date < $1::date AND sr.status IN ('UNPAID', 'PARTIAL')) AS is_overdue,
	CASE WHEN sr.due_date IS NOT NULL AND sr.due_date < $1::date AND sr.status IN ('UNPAID', 'PARTIAL')
	     THEN ($1::date - sr.due_date) ELSE 0 END AS days_overdue
`

type rowScanner interface {
	Scan(dest ...any) error
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func scanService(row rowScanner) (*ServiceRecord, error) {
	var (
		sr         ServiceRecord
		clientID   pgtype.Text
		clientName pgtype.Text
		invoiceID  pgtype.Text
		delivered  pgtype.Timestamptz
		dueDate    pgtype.Date
	)
	err := row.Scan(
		&sr.ID, &sr.Reference, &clientID, &clientName, &invoiceID,
		&sr.Description, &sr.Quantity, &sr.UnitPrice, &sr.TotalAmount, &sr.PaidAmount,
		&sr.Currency, &sr.Status, &delivered, &dueDate, &sr.SyncStatus, &sr.CreatedAt,
		&sr.IsOverdue, &sr.DaysOverdue,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lire la prestation: %w", err)
	}

	if clientID.Valid {
		sr.ClientID = &clientID.String
	}
	if clientName.Valid {
		sr.ClientName = &clientName.String
	}
	if invoiceID.Valid {
		sr.InvoiceID = &invoiceID.String
	}
	if delivered.Valid {
		sr.DeliveredAt = &delivered.Time
	}
	if dueDate.Valid {
		d := dueDate.Time.Format("2006-01-02")
		sr.DueDate = &d
	}
	sr.Balance = sr.TotalAmount - sr.PaidAmount

	return &sr, nil
}

type CreateServiceInput struct {
	ClientID          *string    `json:"client_id"`
	Description       string     `json:"description"`
	Quantity          int        `json:"quantity"`
	UnitPrice         int64      `json:"unit_price"`
	Currency          string     `json:"currency"`
	DeliveredAt       *time.Time `json:"delivered_at"`
	ApprovalRequestID *string    `json:"approval_request_id"`
}

func (s *Service) Create(ctx context.Context, in CreateServiceInput, createdBy string) (*ServiceRecord, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	sr, err := s.CreateTx(ctx, tx, in, createdBy)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la prestation: %w", err)
	}
	return sr, nil
}

func (s *Service) CreateTx(ctx context.Context, tx pgx.Tx, in CreateServiceInput, createdBy string) (*ServiceRecord, error) {
	if in.ClientID == nil || !isUUID(*in.ClientID) {
		return nil, fmt.Errorf("%w: client_id est obligatoire pour créer une prestation à crédit", ErrInvalidInput)
	}
	description := strings.TrimSpace(in.Description)
	if description == "" || len(description) > 500 {
		return nil, fmt.Errorf("%w: la description est obligatoire (500 caractères max)", ErrInvalidInput)
	}
	total, err := validateAmounts(in.Quantity, in.UnitPrice)
	if err != nil {
		return nil, err
	}
	if !validCurrency(in.Currency) {
		return nil, fmt.Errorf("%w: currency doit être USD ou CDF", ErrInvalidInput)
	}
	if in.DeliveredAt != nil && in.DeliveredAt.After(time.Now().Add(time.Minute)) {
		return nil, fmt.Errorf("%w: delivered_at ne peut pas être dans le futur", ErrInvalidInput)
	}
	if in.ApprovalRequestID != nil && !isUUID(*in.ApprovalRequestID) {
		return nil, fmt.Errorf("%w: approval_request_id invalide", ErrInvalidInput)
	}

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

	credit, rules, err := s.evaluateCredit(ctx, tx, *in.ClientID, category, total, in.Currency, in.ApprovalRequestID)
	if err != nil {
		return nil, err
	}

	dueDate := s.computeDueDate(in.DeliveredAt, category, rules)
	reference, err := nextReference(ctx, tx, s.Location)
	if err != nil {
		return nil, err
	}

	var (
		sr        ServiceRecord
		dueTx     pgtype.Date
		delivered pgtype.Timestamptz
	)
	if dueDate != nil {
		parsed, _ := time.Parse("2006-01-02", *dueDate)
		dueTx = pgtype.Date{Time: parsed, Valid: true}
	}
	if in.DeliveredAt != nil {
		delivered = pgtype.Timestamptz{Time: *in.DeliveredAt, Valid: true}
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO service_records
		    (reference, client_id, description, quantity, unit_price, total_amount, currency,
		     status, delivered_at, due_date, sync_status, created_by)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, 'UNPAID', $8, $9, 'CONFIRMED', $10::uuid)
		RETURNING id::text, created_at`,
		reference, *in.ClientID, description, in.Quantity, in.UnitPrice, total, in.Currency,
		delivered, dueTx, createdBy,
	).Scan(&sr.ID, &sr.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("créer la prestation: %w", err)
	}

	if credit.OverrideUsed && credit.Approval != nil {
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

	sr.Reference = reference
	sr.ClientID = in.ClientID
	sr.ClientName = &clientName
	sr.Description = description
	sr.Quantity = in.Quantity
	sr.UnitPrice = in.UnitPrice
	sr.TotalAmount = total
	sr.PaidAmount = 0
	sr.Balance = total
	sr.Currency = in.Currency
	sr.Status = StatusUnpaid
	sr.DeliveredAt = in.DeliveredAt
	sr.DueDate = dueDate
	sr.SyncStatus = SyncConfirmed
	s.applyOverdue(&sr)

	return &sr, nil
}

type ListServicesFilter struct {
	ClientID    string
	Status      string
	OverdueOnly bool
	Limit       int
}

func (s *Service) List(ctx context.Context, f ListServicesFilter) ([]ServiceRecord, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	status := strings.TrimSpace(f.Status)
	if status != "" &&
		status != StatusUnpaid && status != StatusPartial && status != StatusPaid && status != StatusCancelled {
		return nil, fmt.Errorf("%w: status invalide", ErrInvalidInput)
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT `+serviceSelectColumns+`
		FROM service_records sr
		LEFT JOIN clients c ON c.id = sr.client_id
		WHERE ($2 = '' OR sr.client_id::text = $2)
		  AND ($3 = '' OR sr.status = $3)
		  AND ($4 = FALSE OR (sr.due_date IS NOT NULL AND sr.due_date < $1::date AND sr.status IN ('UNPAID', 'PARTIAL')))
		ORDER BY sr.created_at DESC
		LIMIT $5`,
		s.Today(), f.ClientID, status, f.OverdueOnly, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les prestations: %w", err)
	}
	defer rows.Close()

	list := make([]ServiceRecord, 0)
	for rows.Next() {
		sr, err := scanService(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *sr)
	}
	return list, rows.Err()
}

func (s *Service) Get(ctx context.Context, id string) (*ServiceRecord, error) {
	row := s.Pool.QueryRow(ctx, `
		SELECT `+serviceSelectColumns+`
		FROM service_records sr
		LEFT JOIN clients c ON c.id = sr.client_id
		WHERE sr.id = $2::uuid`,
		s.Today(), id)
	return scanService(row)
}

// Cancel annule une prestation non payée. Aucune suppression physique.
func (s *Service) Cancel(ctx context.Context, id string) (*ServiceRecord, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		status string
		paid   int64
	)
	err = tx.QueryRow(ctx, `
		SELECT status, paid_amount FROM service_records
		WHERE id = $1::uuid
		FOR UPDATE`, id,
	).Scan(&status, &paid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrServiceNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la prestation: %w", err)
	}

	if (status != StatusUnpaid && status != StatusPartial) || paid != 0 {
		return nil, ErrNotCancellable
	}

	_, err = tx.Exec(ctx, `
		UPDATE service_records SET status = 'CANCELLED', updated_at = NOW()
		WHERE id = $1::uuid`, id)
	if err != nil {
		return nil, fmt.Errorf("annuler la prestation: %w", err)
	}

	row := tx.QueryRow(ctx, `
		SELECT `+serviceSelectColumns+`
		FROM service_records sr
		LEFT JOIN clients c ON c.id = sr.client_id
		WHERE sr.id = $2::uuid`,
		s.Today(), id)
	sr, err := scanService(row)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider l'annulation: %w", err)
	}

	return sr, nil
}

func (s *Service) computeDueDate(deliveredAt *time.Time, category clients.Category, rules *businessRules) *string {
	if deliveredAt == nil {
		return nil
	}
	days := rules.BusinessDueDays
	if category == clients.CategoryRegular {
		days = rules.RegularDueDays
	}
	d := deliveredAt.In(s.Location).AddDate(0, 0, days).Format("2006-01-02")
	return &d
}

func (s *Service) applyOverdue(sr *ServiceRecord) {
	if sr.DueDate == nil || (sr.Status != StatusUnpaid && sr.Status != StatusPartial) {
		return
	}
	today := s.Today()
	if *sr.DueDate < today {
		sr.IsOverdue = true
		due, errDue := time.Parse("2006-01-02", *sr.DueDate)
		now, errNow := time.Parse("2006-01-02", today)
		if errDue == nil && errNow == nil {
			sr.DaysOverdue = int(now.Sub(due).Hours() / 24)
		}
	}
}

func nextReference(ctx context.Context, tx pgx.Tx, loc *time.Location) (string, error) {
	var seq int64
	if err := tx.QueryRow(ctx, `SELECT nextval('service_reference_seq')`).Scan(&seq); err != nil {
		return "", fmt.Errorf("générer la référence prestation: %w", err)
	}
	return fmt.Sprintf("SRV-%d-%04d", time.Now().In(loc).Year(), seq), nil
}

func validateAmounts(quantity int, unitPrice int64) (int64, error) {
	if quantity <= 0 || quantity > 1_000_000 {
		return 0, fmt.Errorf("%w: quantity doit être un entier strictement positif (max 1 000 000)", ErrInvalidInput)
	}
	if unitPrice <= 0 {
		return 0, fmt.Errorf("%w: unit_price doit être un entier strictement positif (USD en centimes, CDF en francs)", ErrInvalidInput)
	}
	total := int64(quantity) * unitPrice
	if total <= 0 || total/int64(quantity) != unitPrice {
		return 0, fmt.Errorf("%w: montant total invalide (dépassement)", ErrInvalidInput)
	}
	return total, nil
}

func validCurrency(c string) bool {
	return c == CurrencyUSD || c == CurrencyCDF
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
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}
