package services

import (
	"errors"
	"fmt"
)

var (
	ErrClientNotFound  = errors.New("client introuvable")
	ErrServiceNotFound = errors.New("prestation introuvable")
	ErrInvoiceNotFound = errors.New("facture introuvable")
	ErrInvalidInput    = errors.New("données invalides")
	ErrNoExchangeRate  = errors.New("aucun taux de change officiel n'est défini : demandez à l'ADMIN d'en saisir un")
	ErrApprovalInvalid = errors.New("demande d'approbation invalide (absente, non approuvée, mauvais type ou mauvais client)")
	ErrNotCancellable  = errors.New("cette prestation ne peut pas être annulée (déjà payée, partiellement payée ou déjà annulée)")
)

// CreditBlockedError détaille pourquoi un crédit est refusé.
type CreditBlockedError struct {
	Reason               string `json:"reason"`
	ExistingDebtUSDCents int64  `json:"existing_debt_usd_cents"`
	NewDebtUSDCents      int64  `json:"new_debt_usd_cents"`
	TotalDebtUSDCents    int64  `json:"total_debt_usd_cents"`
	LimitUSDCents        int64  `json:"limit_usd_cents"`
}

func (e *CreditBlockedError) Error() string {
	switch e.Reason {
	case ReasonRegularExistingDebt:
		return "ce client REGULAR a déjà une dette non soldée : une approbation ADMIN est requise (REGULAR_CREDIT_OVERRIDE)"
	case ReasonBusinessOverdue:
		return "ce client BUSINESS a au moins une prestation en retard : une approbation ADMIN est requise (BUSINESS_LIMIT_OVERRIDE)"
	default:
		return fmt.Sprintf(
			"plafond de crédit BUSINESS dépassé (%d/%d centimes USD) : une approbation ADMIN est requise (BUSINESS_LIMIT_OVERRIDE)",
			e.TotalDebtUSDCents, e.LimitUSDCents,
		)
	}
}

const (
	ReasonRegularExistingDebt = "REGULAR_EXISTING_DEBT"
	ReasonBusinessOverdue     = "BUSINESS_OVERDUE"
	ReasonBusinessLimit       = "BUSINESS_LIMIT_EXCEEDED"

	ApprovalRegularOverride  = "REGULAR_CREDIT_OVERRIDE"
	ApprovalBusinessOverride = "BUSINESS_LIMIT_OVERRIDE"
	ApprovalAdvanceRefund    = "ADVANCE_REFUND"
)
