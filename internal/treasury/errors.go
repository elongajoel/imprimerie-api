package treasury

import (
	"errors"
	"fmt"
)

var (
	ErrInvalidInput      = errors.New("données invalides")
	ErrClientNotFound    = errors.New("client introuvable")
	ErrServiceNotFound   = errors.New("prestation introuvable")
	ErrPaymentNotFound   = errors.New("paiement introuvable")
	ErrExpenseNotFound   = errors.New("dépense introuvable")
	ErrAdvanceNotFound   = errors.New("avance introuvable")
	ErrAccountNotFound   = errors.New("compte de caisse introuvable")
	ErrAccountInactive   = errors.New("ce compte de caisse est désactivé")
	ErrCurrencyMismatch  = errors.New("la devise ne correspond pas à celle du compte de caisse")
	ErrOverAllocated     = errors.New("le total des montants reçus affectés dépasse le montant du paiement")
	ErrAllocationExceeds = errors.New("le montant alloué dépasse le solde restant de la prestation")
	ErrAdvanceExceeds    = errors.New("le montant demandé dépasse le solde disponible de l'avance")
	ErrNoExchangeRate    = errors.New("aucun taux de change officiel n'est défini : demandez à l'ADMIN d'en saisir un")
	ErrAlreadyReversed   = errors.New("cette opération a déjà été contre-passée")
	ErrAdvanceInUse      = errors.New("cette avance a déjà été utilisée ou remboursée : le paiement source ne peut pas être contre-passé")
	ErrApprovalInvalid   = errors.New("demande d'approbation invalide (absente, non approuvée, mauvais type ou déjà utilisée)")
	ErrNothingToSettle   = errors.New("aucun montant ne peut être affecté à cette prestation")
	ErrSameAccount       = errors.New("les comptes source et destination doivent être différents")
)

// ErrValidation aide les handlers à renvoyer un message précis (422).
type ErrValidation struct {
	Message string
}

func (e *ErrValidation) Error() string { return e.Message }
func (e *ErrValidation) Unwrap() error { return ErrInvalidInput }

func validationError(format string, args ...any) error {
	return &ErrValidation{Message: fmt.Sprintf(format, args...)}
}
