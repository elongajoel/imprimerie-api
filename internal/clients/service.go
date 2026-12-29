package clients

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Category string

const (
	CategoryRegular  Category = "REGULAR"
	CategoryBusiness Category = "BUSINESS"
)

var (
	ErrNotFound        = errors.New("client introuvable")
	ErrInvalidInput    = errors.New("données invalides")
	ErrPhoneTaken      = errors.New("ce numéro de téléphone est déjà utilisé par un autre client")
	ErrInvalidCategory = errors.New("catégorie invalide (REGULAR ou BUSINESS attendue)")
)

type Client struct {
	ID              string    `json:"id"`
	Category        Category  `json:"category"`
	FullName        string    `json:"full_name"`
	PhoneNormalized *string   `json:"phone_normalized"`
	ContactDetails  *string   `json:"contact_details"`
	Notes           *string   `json:"notes"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Balances expose les dettes et avances d'un client, séparées par devise.
type Balances struct {
	DebtUSDCents     int64 `json:"debt_usd_cents"`
	DebtCDF          int64 `json:"debt_cdf"`
	AdvancesUSDCents int64 `json:"advances_usd_cents"`
	AdvancesCDF      int64 `json:"advances_cdf"`
	OverdueCount     int64 `json:"overdue_count"`
	HasUnsettledDebt bool  `json:"has_unsettled_debt"`
}

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

func (s *Service) Today() string {
	return time.Now().In(s.Location).Format("2006-01-02")
}

type CreateClientInput struct {
	Category       Category `json:"category"`
	FullName       string   `json:"full_name"`
	Phone          string   `json:"phone"`
	ContactDetails string   `json:"contact_details"`
	Notes          string   `json:"notes"`
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Service) Create(ctx context.Context, in CreateClientInput, createdBy string) (*Client, error) {
	return s.CreateTx(ctx, s.Pool, in, createdBy)
}

func (s *Service) CreateTx(ctx context.Context, q queryRower, in CreateClientInput, createdBy string) (*Client, error) {
	if in.Category != CategoryRegular && in.Category != CategoryBusiness {
		return nil, ErrInvalidCategory
	}

	fullName := strings.TrimSpace(in.FullName)
	if fullName == "" || len(fullName) > 200 {
		return nil, fmt.Errorf("%w: le nom complet est obligatoire (200 caractères max)", ErrInvalidInput)
	}

	phone, err := NormalizePhone(in.Phone)
	if err != nil {
		return nil, err
	}

	phoneTx := pgtype.Text{}
	if phone != "" {
		phoneTx = pgtype.Text{String: phone, Valid: true}
	}

	var c Client
	var phoneOut, contactOut, notesOut pgtype.Text
	err = q.QueryRow(ctx, `
		INSERT INTO clients (category, full_name, phone_normalized, contact_details, notes, created_by)
		VALUES ($1, $2, $3, $4, $5, $6::uuid)
		RETURNING id::text, category, full_name, phone_normalized, contact_details, notes, created_at, updated_at`,
		in.Category, fullName, phoneTx, optionalText(in.ContactDetails), optionalText(in.Notes), createdBy,
	).Scan(&c.ID, &c.Category, &c.FullName, &phoneOut, &contactOut, &notesOut, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, mapClientWriteError(err)
	}
	c.PhoneNormalized = textPtr(phoneOut)
	c.ContactDetails = textPtr(contactOut)
	c.Notes = textPtr(notesOut)

	return &c, nil
}

func (s *Service) List(ctx context.Context, search string, limit int) ([]Client, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	search = strings.TrimSpace(search)
	digits := onlyDigits(search)
	canonical := ""
	if normalized, err := NormalizePhone(search); err == nil {
		canonical = normalized
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, category, full_name, phone_normalized, contact_details, notes, created_at, updated_at
		FROM clients
		WHERE $1 = ''
		   OR full_name ILIKE '%' || $1 || '%'
		   OR ($2 <> '' AND COALESCE(phone_normalized, '') LIKE '%' || $2 || '%')
		   OR ($3 <> '' AND phone_normalized = $3)
		ORDER BY full_name
		LIMIT $4`,
		search, digits, canonical, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les clients: %w", err)
	}
	defer rows.Close()

	list := make([]Client, 0)
	for rows.Next() {
		var (
			c          Client
			phone      pgtype.Text
			contact    pgtype.Text
			notes      pgtype.Text
		)
		if err := rows.Scan(&c.ID, &c.Category, &c.FullName, &phone, &contact, &notes, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("lire un client: %w", err)
		}
		c.PhoneNormalized = textPtr(phone)
		c.ContactDetails = textPtr(contact)
		c.Notes = textPtr(notes)
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Service) Get(ctx context.Context, id string) (*Client, error) {
	var (
		c       Client
		phone   pgtype.Text
		contact pgtype.Text
		notes   pgtype.Text
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, category, full_name, phone_normalized, contact_details, notes, created_at, updated_at
		FROM clients WHERE id = $1::uuid`, id,
	).Scan(&c.ID, &c.Category, &c.FullName, &phone, &contact, &notes, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le client: %w", err)
	}
	c.PhoneNormalized = textPtr(phone)
	c.ContactDetails = textPtr(contact)
	c.Notes = textPtr(notes)

	return &c, nil
}

type UpdateClientInput struct {
	FullName       *string `json:"full_name"`
	Phone          *string `json:"phone"`
	ContactDetails *string `json:"contact_details"`
	Notes          *string `json:"notes"`
}

func (s *Service) Update(ctx context.Context, id string, in UpdateClientInput) (*Client, error) {
	current, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	fullName := current.FullName
	if in.FullName != nil {
		fullName = strings.TrimSpace(*in.FullName)
		if fullName == "" || len(fullName) > 200 {
			return nil, fmt.Errorf("%w: le nom complet est obligatoire (200 caractères max)", ErrInvalidInput)
		}
	}

	phoneTx := pgtype.Text{}
	if current.PhoneNormalized != nil {
		phoneTx = pgtype.Text{String: *current.PhoneNormalized, Valid: true}
	}
	if in.Phone != nil {
		normalized, err := NormalizePhone(*in.Phone)
		if err != nil {
			return nil, err
		}
		phoneTx = pgtype.Text{}
		if normalized != "" {
			phoneTx = pgtype.Text{String: normalized, Valid: true}
		}
	}

	contact := current.ContactDetails
	if in.ContactDetails != nil {
		contact = normalizeOptional(*in.ContactDetails)
	}
	notes := current.Notes
	if in.Notes != nil {
		notes = normalizeOptional(*in.Notes)
	}

	var c Client
	var phoneOut, contactOut, notesOut pgtype.Text
	err = s.Pool.QueryRow(ctx, `
		UPDATE clients
		SET full_name = $2,
		    phone_normalized = $3,
		    contact_details = $4,
		    notes = $5,
		    updated_at = NOW()
		WHERE id = $1::uuid
		RETURNING id::text, category, full_name, phone_normalized, contact_details, notes, created_at, updated_at`,
		id, fullName, phoneTx, optionalTextPtr(contact), optionalTextPtr(notes),
	).Scan(&c.ID, &c.Category, &c.FullName, &phoneOut, &contactOut, &notesOut, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, mapClientWriteError(err)
	}
	c.PhoneNormalized = textPtr(phoneOut)
	c.ContactDetails = textPtr(contactOut)
	c.Notes = textPtr(notesOut)

	return &c, nil
}

// GetBalances calcule les dettes (prestations UNPAID/PARTIAL), avances et retards.
func (s *Service) GetBalances(ctx context.Context, clientID string) (*Balances, error) {
	var b Balances
	err := s.Pool.QueryRow(ctx, `
		SELECT
		    COALESCE((SELECT SUM(total_amount - paid_amount)
		              FROM service_records
		              WHERE client_id = $1::uuid AND status IN ('UNPAID', 'PARTIAL') AND currency = 'USD'), 0)::bigint,
		    COALESCE((SELECT SUM(total_amount - paid_amount)
		              FROM service_records
		              WHERE client_id = $1::uuid AND status IN ('UNPAID', 'PARTIAL') AND currency = 'CDF'), 0)::bigint,
		    COALESCE((SELECT SUM(remaining_amount)
		              FROM advances
		              WHERE client_id = $1::uuid AND currency = 'USD'), 0)::bigint,
		    COALESCE((SELECT SUM(remaining_amount)
		              FROM advances
		              WHERE client_id = $1::uuid AND currency = 'CDF'), 0)::bigint,
		    (SELECT COUNT(*)
		     FROM service_records
		     WHERE client_id = $1::uuid
		       AND status IN ('UNPAID', 'PARTIAL')
		       AND due_date IS NOT NULL
		       AND due_date < $2::date)`,
		clientID, s.Today(),
	).Scan(&b.DebtUSDCents, &b.DebtCDF, &b.AdvancesUSDCents, &b.AdvancesCDF, &b.OverdueCount)
	if err != nil {
		return nil, fmt.Errorf("calculer les soldes du client: %w", err)
	}
	b.HasUnsettledDebt = b.DebtUSDCents > 0 || b.DebtCDF > 0

	return &b, nil
}

func mapClientWriteError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "clients_phone_normalized_key" {
		return ErrPhoneTaken
	}
	return fmt.Errorf("écriture client: %w", err)
}

func optionalText(s string) pgtype.Text {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: trimmed, Valid: true}
}

func optionalTextPtr(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return optionalText(*s)
}

func normalizeOptional(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
