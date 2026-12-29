package services

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"imprimerie-api/internal/clients"
	"imprimerie-api/internal/money"
)

type businessRules struct {
	RegularDueDays      int
	BusinessDueDays     int
	CreditLimitUSDCents int64
}

type approvalInfo struct {
	ID              string
	Type            string
	ClientID        string
	Status          string
	ReviewedBy      *string
	ServiceRecordID *string
}

type creditResult struct {
	ExistingDebtUSDCents int64
	NewDebtUSDCents      int64
	TotalDebtUSDCents    int64
	LimitUSDCents        int64
	RateUsed             int64
	OverrideUsed         bool
	Approval             *approvalInfo
}

func loadBusinessRules(ctx context.Context, tx pgx.Tx) (*businessRules, error) {
	var r businessRules
	err := tx.QueryRow(ctx, `
		SELECT regular_due_days, business_due_days, business_credit_limit_usd_cents
		FROM business_settings WHERE id = 1`,
	).Scan(&r.RegularDueDays, &r.BusinessDueDays, &r.CreditLimitUSDCents)
	if err != nil {
		return nil, fmt.Errorf("charger les paramètres métier: %w", err)
	}
	return &r, nil
}

func latestExchangeRate(ctx context.Context, tx pgx.Tx) (int64, error) {
	var rate int64
	err := tx.QueryRow(ctx, `
		SELECT cdf_per_usd
		FROM exchange_rates
		ORDER BY effective_date DESC, created_at DESC
		LIMIT 1`,
	).Scan(&rate)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("charger le taux officiel: %w", err)
	}
	return rate, nil
}

// evaluateCredit applique le moteur de règles REGULAR / BUSINESS.
// Le client doit déjà être verrouillé (SELECT ... FOR UPDATE) dans la même transaction.
func (s *Service) evaluateCredit(
	ctx context.Context,
	tx pgx.Tx,
	clientID string,
	category clients.Category,
	amount int64,
	currency string,
	approvalID *string,
) (*creditResult, *businessRules, error) {
	rules, err := loadBusinessRules(ctx, tx)
	if err != nil {
		return nil, nil, err
	}

	var debtUSD, debtCDF int64
	err = tx.QueryRow(ctx, `
		SELECT
		    COALESCE(SUM(CASE WHEN currency = 'USD' THEN total_amount - paid_amount END), 0)::bigint,
		    COALESCE(SUM(CASE WHEN currency = 'CDF' THEN total_amount - paid_amount END), 0)::bigint
		FROM service_records
		WHERE client_id = $1::uuid AND status IN ('UNPAID', 'PARTIAL')`,
		clientID,
	).Scan(&debtUSD, &debtCDF)
	if err != nil {
		return nil, nil, fmt.Errorf("calculer la dette du client: %w", err)
	}

	var hasOverdue bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM service_records
			WHERE client_id = $1::uuid
			  AND status IN ('UNPAID', 'PARTIAL')
			  AND due_date IS NOT NULL
			  AND due_date < $2::date
		)`, clientID, s.Today(),
	).Scan(&hasOverdue)
	if err != nil {
		return nil, nil, fmt.Errorf("détecter les retards du client: %w", err)
	}

	rate, err := latestExchangeRate(ctx, tx)
	if err != nil {
		return nil, nil, err
	}

	res := &creditResult{
		ExistingDebtUSDCents: debtUSD,
		LimitUSDCents:        rules.CreditLimitUSDCents,
		RateUsed:             rate,
	}
	hasDebt := debtUSD > 0 || debtCDF > 0

	if category == clients.CategoryRegular {
		// Un REGULAR avec une dette non soldée (toutes devises) est bloqué,
		// sauf approbation REGULAR_CREDIT_OVERRIDE.
		if !hasDebt {
			return res, rules, nil
		}
		if approvalID == nil || *approvalID == "" {
			return nil, nil, &CreditBlockedError{
				Reason:               ReasonRegularExistingDebt,
				ExistingDebtUSDCents: debtUSD,
				LimitUSDCents:        rules.CreditLimitUSDCents,
			}
		}
		info, err := validateApproval(ctx, tx, *approvalID, clientID, ApprovalRegularOverride)
		if err != nil {
			return nil, nil, err
		}
		res.OverrideUsed = true
		res.Approval = info
		return res, rules, nil
	}

	// BUSINESS : conversion au taux officiel du jour.
	existingUSD := debtUSD
	if debtCDF > 0 {
		if rate <= 0 {
			return nil, nil, ErrNoExchangeRate
		}
		existingUSD += money.CDFToUSDCentsCeil(debtCDF, rate)
	}

	newUSD := amount
	if currency == CurrencyCDF {
		if rate <= 0 {
			return nil, nil, ErrNoExchangeRate
		}
		newUSD = money.CDFToUSDCentsCeil(amount, rate)
	}

	total := existingUSD + newUSD
	res.ExistingDebtUSDCents = existingUSD
	res.NewDebtUSDCents = newUSD
	res.TotalDebtUSDCents = total

	blockedReason := ""
	switch {
	case hasOverdue:
		blockedReason = ReasonBusinessOverdue
	case total > rules.CreditLimitUSDCents:
		blockedReason = ReasonBusinessLimit
	}

	if blockedReason == "" {
		return res, rules, nil
	}

	if approvalID == nil || *approvalID == "" {
		return nil, nil, &CreditBlockedError{
			Reason:               blockedReason,
			ExistingDebtUSDCents: existingUSD,
			NewDebtUSDCents:      newUSD,
			TotalDebtUSDCents:    total,
			LimitUSDCents:        rules.CreditLimitUSDCents,
		}
	}

	info, err := validateApproval(ctx, tx, *approvalID, clientID, ApprovalBusinessOverride)
	if err != nil {
		return nil, nil, err
	}
	res.OverrideUsed = true
	res.Approval = info

	return res, rules, nil
}

func validateApproval(ctx context.Context, tx pgx.Tx, approvalID, clientID, expectedType string) (*approvalInfo, error) {
	var (
		info       approvalInfo
		reviewedBy pgtype.Text
		serviceID  pgtype.Text
	)
	err := tx.QueryRow(ctx, `
		SELECT id::text, request_type, client_id::text, status, reviewed_by::text, service_record_id::text
		FROM approval_requests
		WHERE id = $1::uuid`, approvalID,
	).Scan(&info.ID, &info.Type, &info.ClientID, &info.Status, &reviewedBy, &serviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: demande introuvable", ErrApprovalInvalid)
	}
	if err != nil {
		return nil, fmt.Errorf("charger la demande d'approbation: %w", err)
	}
	if reviewedBy.Valid {
		info.ReviewedBy = &reviewedBy.String
	}
	if serviceID.Valid {
		info.ServiceRecordID = &serviceID.String
	}

	if info.Status != "APPROVED" || info.Type != expectedType || info.ClientID != clientID {
		return nil, ErrApprovalInvalid
	}

	return &info, nil
}

// recordCreditException journalise une dérogation BUSINESS (table credit_exceptions).
func (s *Service) recordCreditException(
	ctx context.Context,
	tx pgx.Tx,
	approval *approvalInfo,
	clientID string,
	serviceID *string,
	existingDebtUSD int64,
	overflowUSD int64,
	rate int64,
) error {
	if approval == nil || approval.ReviewedBy == nil {
		return ErrApprovalInvalid
	}
	if rate <= 0 {
		rate = 1
	}
	if overflowUSD < 0 {
		overflowUSD = 0
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO credit_exceptions
		    (approval_request_id, client_id, service_record_id,
		     existing_debt_usd_cents, overflow_amount_usd_cents, exchange_rate_used, approved_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid)`,
		approval.ID, clientID, serviceID, existingDebtUSD, overflowUSD, rate, *approval.ReviewedBy,
	)
	if err != nil {
		return fmt.Errorf("enregistrer la dérogation de crédit: %w", err)
	}
	return nil
}

func linkApprovalToService(ctx context.Context, tx pgx.Tx, approval *approvalInfo, serviceID string) error {
	if approval == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `
		UPDATE approval_requests
		SET service_record_id = $2::uuid
		WHERE id = $1::uuid AND service_record_id IS NULL`,
		approval.ID, serviceID,
	)
	if err != nil {
		return fmt.Errorf("lier l'approbation à la prestation: %w", err)
	}
	return nil
}
