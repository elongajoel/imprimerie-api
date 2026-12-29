package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound     = errors.New("ressource introuvable")
	ErrInvalidInput = errors.New("données invalides")
	ErrNameTaken    = errors.New("ce nom de caisse est déjà utilisé")
)

var (
	validCurrencies   = map[string]bool{"USD": true, "CDF": true}
	validAccountTypes = map[string]bool{"CASH": true, "MOBILE_MONEY": true, "BANK": true}
)

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

type ExchangeRate struct {
	ID            string    `json:"id"`
	CDFPerUSD     int64     `json:"cdf_per_usd"`
	EffectiveDate string    `json:"effective_date"`
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
}

type BusinessSettings struct {
	RegularDueDays              int       `json:"regular_due_days"`
	BusinessDueDays             int       `json:"business_due_days"`
	BusinessCreditLimitUSDCents int64     `json:"business_credit_limit_usd_cents"`
	UpdatedAt                   time.Time `json:"updated_at"`
}

type CashAccount struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	AccountType   string    `json:"account_type"`
	Currency      string    `json:"currency"`
	BalanceCached int64     `json:"balance_cached"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Today renvoie la date du jour dans le fuseau métier (Africa/Lubumbashi).
func (s *Service) Today() string {
	return time.Now().In(s.Location).Format("2006-01-02")
}

// ---- Taux de change ----

func (s *Service) CreateExchangeRate(ctx context.Context, cdfPerUSD int64, effectiveDate, createdBy string) (*ExchangeRate, error) {
	if cdfPerUSD <= 0 || cdfPerUSD > 2147483647 {
		return nil, fmt.Errorf("%w: le taux CDF/USD doit être un entier positif", ErrInvalidInput)
	}

	if strings.TrimSpace(effectiveDate) == "" {
		effectiveDate = s.Today()
	} else {
		parsed, err := time.Parse("2006-01-02", effectiveDate)
		if err != nil {
			return nil, fmt.Errorf("%w: date d'effet invalide (format AAAA-MM-JJ attendu)", ErrInvalidInput)
		}
		if parsed.Format("2006-01-02") > s.Today() {
			return nil, fmt.Errorf("%w: la date d'effet ne peut pas être dans le futur", ErrInvalidInput)
		}
	}

	var (
		r      ExchangeRate
		effDay time.Time
	)
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO exchange_rates (cdf_per_usd, effective_date, created_by)
		VALUES ($1, $2::date, $3::uuid)
		RETURNING id::text, cdf_per_usd, effective_date, created_by::text, created_at`,
		cdfPerUSD, effectiveDate, createdBy,
	).Scan(&r.ID, &r.CDFPerUSD, &effDay, &r.CreatedBy, &r.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("créer le taux de change: %w", err)
	}
	r.EffectiveDate = effDay.Format("2006-01-02")

	return &r, nil
}

func (s *Service) LatestExchangeRate(ctx context.Context) (*ExchangeRate, error) {
	var (
		r      ExchangeRate
		effDay time.Time
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, cdf_per_usd, effective_date, created_by::text, created_at
		FROM exchange_rates
		ORDER BY effective_date DESC, created_at DESC
		LIMIT 1`,
	).Scan(&r.ID, &r.CDFPerUSD, &effDay, &r.CreatedBy, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le dernier taux: %w", err)
	}
	r.EffectiveDate = effDay.Format("2006-01-02")

	return &r, nil
}

func (s *Service) ListExchangeRates(ctx context.Context, limit int) ([]ExchangeRate, error) {
	if limit <= 0 || limit > 365 {
		limit = 30
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, cdf_per_usd, effective_date, created_by::text, created_at
		FROM exchange_rates
		ORDER BY effective_date DESC, created_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les taux: %w", err)
	}
	defer rows.Close()

	rates := make([]ExchangeRate, 0)
	for rows.Next() {
		var (
			r      ExchangeRate
			effDay time.Time
		)
		if err := rows.Scan(&r.ID, &r.CDFPerUSD, &effDay, &r.CreatedBy, &r.CreatedAt); err != nil {
			return nil, fmt.Errorf("lire un taux: %w", err)
		}
		r.EffectiveDate = effDay.Format("2006-01-02")
		rates = append(rates, r)
	}
	return rates, rows.Err()
}

// ---- Paramètres métier ----

func (s *Service) GetBusinessSettings(ctx context.Context) (*BusinessSettings, error) {
	var b BusinessSettings
	err := s.Pool.QueryRow(ctx, `
		SELECT regular_due_days, business_due_days, business_credit_limit_usd_cents, updated_at
		FROM business_settings
		WHERE id = 1`,
	).Scan(&b.RegularDueDays, &b.BusinessDueDays, &b.BusinessCreditLimitUSDCents, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger les paramètres: %w", err)
	}
	return &b, nil
}

type UpdateBusinessSettingsInput struct {
	RegularDueDays              int   `json:"regular_due_days"`
	BusinessDueDays             int   `json:"business_due_days"`
	BusinessCreditLimitUSDCents int64 `json:"business_credit_limit_usd_cents"`
}

func (s *Service) UpdateBusinessSettings(ctx context.Context, in UpdateBusinessSettingsInput, updatedBy string) (*BusinessSettings, error) {
	if in.RegularDueDays <= 0 {
		return nil, fmt.Errorf("%w: regular_due_days doit être strictement positif", ErrInvalidInput)
	}
	if in.BusinessDueDays <= 0 {
		return nil, fmt.Errorf("%w: business_due_days doit être strictement positif", ErrInvalidInput)
	}
	if in.BusinessCreditLimitUSDCents < 0 {
		return nil, fmt.Errorf("%w: le plafond de crédit ne peut pas être négatif", ErrInvalidInput)
	}

	var b BusinessSettings
	err := s.Pool.QueryRow(ctx, `
		UPDATE business_settings
		SET regular_due_days = $1,
		    business_due_days = $2,
		    business_credit_limit_usd_cents = $3,
		    updated_by = $4::uuid,
		    updated_at = NOW()
		WHERE id = 1
		RETURNING regular_due_days, business_due_days, business_credit_limit_usd_cents, updated_at`,
		in.RegularDueDays, in.BusinessDueDays, in.BusinessCreditLimitUSDCents, updatedBy,
	).Scan(&b.RegularDueDays, &b.BusinessDueDays, &b.BusinessCreditLimitUSDCents, &b.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("mettre à jour les paramètres: %w", err)
	}
	return &b, nil
}

// ---- Comptes de caisse ----

type CreateCashAccountInput struct {
	Name        string `json:"name"`
	AccountType string `json:"account_type"`
	Currency    string `json:"currency"`
}

func (s *Service) CreateCashAccount(ctx context.Context, in CreateCashAccountInput, createdBy string) (*CashAccount, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return nil, fmt.Errorf("%w: le nom de la caisse est obligatoire (100 caractères max)", ErrInvalidInput)
	}
	if !validAccountTypes[in.AccountType] {
		return nil, fmt.Errorf("%w: account_type doit être CASH, MOBILE_MONEY ou BANK", ErrInvalidInput)
	}
	if !validCurrencies[in.Currency] {
		return nil, fmt.Errorf("%w: currency doit être USD ou CDF", ErrInvalidInput)
	}

	var a CashAccount
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO cash_accounts (name, account_type, currency, created_by)
		VALUES ($1, $2, $3, $4::uuid)
		RETURNING id::text, name, account_type, currency, balance_cached, is_active, created_at, updated_at`,
		name, in.AccountType, in.Currency, createdBy,
	).Scan(&a.ID, &a.Name, &a.AccountType, &a.Currency, &a.BalanceCached, &a.IsActive, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, mapCashAccountError(err)
	}

	return &a, nil
}

func (s *Service) ListCashAccounts(ctx context.Context, includeInactive bool) ([]CashAccount, error) {
	query := `
		SELECT id::text, name, account_type, currency, balance_cached, is_active, created_at, updated_at
		FROM cash_accounts`
	if !includeInactive {
		query += ` WHERE is_active = TRUE`
	}
	query += ` ORDER BY name`

	rows, err := s.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("lister les caisses: %w", err)
	}
	defer rows.Close()

	accounts := make([]CashAccount, 0)
	for rows.Next() {
		var a CashAccount
		if err := rows.Scan(&a.ID, &a.Name, &a.AccountType, &a.Currency, &a.BalanceCached, &a.IsActive, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, fmt.Errorf("lire une caisse: %w", err)
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

type UpdateCashAccountInput struct {
	Name     *string `json:"name"`
	IsActive *bool   `json:"is_active"`
}

// UpdateCashAccount ne permet de modifier que le nom et l'activation.
// Type et devise sont immuables pour préserver l'intégrité des soldes.
func (s *Service) UpdateCashAccount(ctx context.Context, id string, in UpdateCashAccountInput) (*CashAccount, error) {
	var a CashAccount
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, name, account_type, currency, balance_cached, is_active, created_at, updated_at
		FROM cash_accounts
		WHERE id = $1::uuid`, id,
	).Scan(&a.ID, &a.Name, &a.AccountType, &a.Currency, &a.BalanceCached, &a.IsActive, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la caisse: %w", err)
	}

	name := a.Name
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if name == "" || len(name) > 100 {
			return nil, fmt.Errorf("%w: le nom de la caisse est obligatoire (100 caractères max)", ErrInvalidInput)
		}
	}

	isActive := a.IsActive
	if in.IsActive != nil {
		isActive = *in.IsActive
	}

	err = s.Pool.QueryRow(ctx, `
		UPDATE cash_accounts
		SET name = $2, is_active = $3, updated_at = NOW()
		WHERE id = $1::uuid
		RETURNING id::text, name, account_type, currency, balance_cached, is_active, created_at, updated_at`,
		id, name, isActive,
	).Scan(&a.ID, &a.Name, &a.AccountType, &a.Currency, &a.BalanceCached, &a.IsActive, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, mapCashAccountError(err)
	}

	return &a, nil
}

func mapCashAccountError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrNameTaken
	}
	return fmt.Errorf("écriture caisse: %w", err)
}
