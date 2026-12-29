package governance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ErrValidation struct {
	Message string
}

func (e *ErrValidation) Error() string { return e.Message }

func validationError(msg string) error { return &ErrValidation{Message: msg} }

var (
	ErrApprovalNotFound = errors.New("demande d'approbation introuvable")
	ErrClientNotFound   = errors.New("client introuvable")
	ErrServiceNotFound  = errors.New("prestation introuvable")
	ErrAdvanceNotFound  = errors.New("avance introuvable")
	ErrAccountNotFound  = errors.New("compte de caisse introuvable")
	ErrNotificationNotFound = errors.New("notification introuvable")
	ErrClosingNotFound  = errors.New("clôture introuvable")
	ErrNotPending       = errors.New("cette demande a déjà été traitée")
	ErrSelfReview       = errors.New("un utilisateur ne peut pas approuver sa propre demande")
	ErrDuplicatePending = errors.New("une demande en attente existe déjà pour cette cible")
	ErrClosingExists    = errors.New("une clôture existe déjà pour cette date et cette caisse")
)

type Actor struct {
	UserID   string
	DeviceID *string
}

type Service struct {
	Pool     *pgxpool.Pool
	Location *time.Location
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

func validCurrency(c string) bool { return c == "USD" || c == "CDF" }

func (s *Service) writeAudit(ctx context.Context, tx pgx.Tx, actor Actor, action, entityType, entityID string,
	before, after map[string]any, reason, approvalID *string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_logs
		    (user_id, device_id, action, entity_type, entity_id, before_data, after_data, reason, approval_request_id)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid, $6, $7, $8, $9::uuid)`,
		actor.UserID, actor.DeviceID, action, entityType, entityID, before, after, reason, approvalID,
	)
	if err != nil {
		return fmt.Errorf("écrire le journal d'audit: %w", err)
	}
	return nil
}

func (s *Service) notify(ctx context.Context, tx pgx.Tx, recipientID, notifType, title, body string,
	referenceType *string, referenceID *string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications
		    (recipient_user_id, notification_type, title, body, reference_type, reference_id)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::uuid)`,
		recipientID, notifType, title, body, referenceType, referenceID,
	)
	if err != nil {
		return fmt.Errorf("créer la notification: %w", err)
	}
	return nil
}
