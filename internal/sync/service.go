package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"imprimerie-api/internal/clients"
	"imprimerie-api/internal/governance"
	"imprimerie-api/internal/services"
	"imprimerie-api/internal/treasury"
)

var (
	ErrDeviceRequired = errors.New("un appareil authentifié est requis pour la synchronisation")
	ErrInvalidPush    = errors.New("lot de synchronisation invalide")
)

type Service struct {
	Pool       *pgxpool.Pool
	Clients    *clients.Service
	Services   *services.Service
	Treasury   *treasury.Service
	Governance *governance.Service
}

type Operation struct {
	OperationID string          `json:"operation_id"`
	Type        string          `json:"type"`
	Payload     json.RawMessage `json:"payload"`
}

type PushRequest struct {
	Operations []Operation `json:"operations"`
}

type OperationResult struct {
	OperationID string          `json:"operation_id"`
	Status      string          `json:"status"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       *string         `json:"error,omitempty"`
	ConflictID  *string         `json:"conflict_id,omitempty"`
}

type PushResponse struct {
	Results []OperationResult `json:"results"`
}

type PullResponse struct {
	Cursor           time.Time       `json:"cursor"`
	Clients          json.RawMessage `json:"clients"`
	ServiceRecords   json.RawMessage `json:"service_records"`
	Payments         json.RawMessage `json:"payments"`
	Advances         json.RawMessage `json:"advances"`
	Expenses         json.RawMessage `json:"expenses"`
	CashAccounts     json.RawMessage `json:"cash_accounts"`
	ExchangeRates    json.RawMessage `json:"exchange_rates"`
	ApprovalRequests json.RawMessage `json:"approval_requests"`
	Notifications    json.RawMessage `json:"notifications"`
	DailyClosings    json.RawMessage `json:"daily_closings"`
	Reminders        json.RawMessage `json:"reminders"`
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

var supportedTypes = map[string]string{
	"CLIENT_CREATE":   "clients",
	"SERVICE_CREATE":  "service_records",
	"PAYMENT_CREATE":  "payments",
	"EXPENSE_CREATE":  "expenses",
	"APPROVAL_CREATE": "approval_requests",
}

func (s *Service) Push(ctx context.Context, deviceID, userID string, ops []Operation) (*PushResponse, error) {
	if deviceID == "" {
		return nil, ErrDeviceRequired
	}
	if len(ops) == 0 || len(ops) > 100 {
		return nil, ErrInvalidPush
	}

	seen := make(map[string]bool, len(ops))
	for _, op := range ops {
		if !isUUID(op.OperationID) {
			return nil, fmt.Errorf("%w: operation_id invalide", ErrInvalidPush)
		}
		if seen[op.OperationID] {
			return nil, fmt.Errorf("%w: operation_id en double dans le lot", ErrInvalidPush)
		}
		seen[op.OperationID] = true
		if _, ok := supportedTypes[op.Type]; !ok {
			return nil, fmt.Errorf("%w: type d'opération non supporté (%s)", ErrInvalidPush, op.Type)
		}
		if len(op.Payload) == 0 {
			return nil, fmt.Errorf("%w: payload manquant pour %s", ErrInvalidPush, op.OperationID)
		}
	}

	results := make([]OperationResult, 0, len(ops))
	for _, op := range ops {
		res, err := s.pushOne(ctx, deviceID, userID, op)
		if err != nil {
			return nil, err
		}
		results = append(results, *res)
	}
	return &PushResponse{Results: results}, nil
}

func (s *Service) pushOne(ctx context.Context, deviceID, userID string, op Operation) (*OperationResult, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var inserted string
	err = tx.QueryRow(ctx, `
		INSERT INTO sync_operations
		    (operation_id, device_id, user_id, operation_type, payload, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::jsonb, 'APPLIED')
		ON CONFLICT (operation_id) DO NOTHING
		RETURNING operation_id::text`,
		op.OperationID, deviceID, userID, op.Type, string(op.Payload),
	).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return s.existingResult(ctx, op.OperationID)
	}
	if err != nil {
		return nil, fmt.Errorf("enregistrer l'opération de synchronisation: %w", err)
	}

	if _, err := tx.Exec(ctx, `SAVEPOINT apply_op`); err != nil {
		return nil, fmt.Errorf("créer le point de sauvegarde: %w", err)
	}

	entity, applyErr := s.apply(ctx, tx, op.Type, op.Payload, Actor{UserID: userID, DeviceID: deviceID})
	if applyErr != nil {
		if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT apply_op`); err != nil {
			return nil, fmt.Errorf("rollback du point de sauvegarde: %w", err)
		}

		msg := applyErr.Error()
		if isConflict(applyErr) {
			conflictID, err := s.recordConflict(ctx, tx, op, applyErr, userID)
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE sync_operations SET status = 'CONFLICT', server_error = $2, processed_at = NOW()
				WHERE operation_id = $1::uuid`, op.OperationID, msg,
			); err != nil {
				return nil, fmt.Errorf("marquer le conflit: %w", err)
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, fmt.Errorf("valider le conflit: %w", err)
			}
			return &OperationResult{OperationID: op.OperationID, Status: "CONFLICT", Error: &msg, ConflictID: &conflictID}, nil
		}

		if isBusinessError(applyErr) {
			if _, err := tx.Exec(ctx, `
				UPDATE sync_operations SET status = 'REJECTED', server_error = $2, processed_at = NOW()
				WHERE operation_id = $1::uuid`, op.OperationID, msg,
			); err != nil {
				return nil, fmt.Errorf("marquer le rejet: %w", err)
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, fmt.Errorf("valider le rejet: %w", err)
			}
			return &OperationResult{OperationID: op.OperationID, Status: "REJECTED", Error: &msg}, nil
		}

		return nil, applyErr
	}

	if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT apply_op`); err != nil {
		return nil, fmt.Errorf("libérer le point de sauvegarde: %w", err)
	}

	raw, err := json.Marshal(entity)
	if err != nil {
		return nil, fmt.Errorf("sérialiser le résultat: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE sync_operations SET result_data = $2::jsonb, processed_at = NOW()
		WHERE operation_id = $1::uuid`, op.OperationID, string(raw),
	); err != nil {
		return nil, fmt.Errorf("enregistrer le résultat: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider l'opération: %w", err)
	}

	return &OperationResult{OperationID: op.OperationID, Status: "APPLIED", Result: raw}, nil
}

type Actor struct {
	UserID   string
	DeviceID string
}

func (s *Service) apply(ctx context.Context, tx pgx.Tx, opType string, payload json.RawMessage, actor Actor) (any, error) {
	switch opType {
	case "CLIENT_CREATE":
		var in clients.CreateClientInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("%w: payload client invalide: %v", clients.ErrInvalidInput, err)
		}
		return s.Clients.CreateTx(ctx, tx, in, actor.UserID)

	case "SERVICE_CREATE":
		var in services.CreateServiceInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("%w: payload prestation invalide: %v", services.ErrInvalidInput, err)
		}
		return s.Services.CreateTx(ctx, tx, in, actor.UserID)

	case "PAYMENT_CREATE":
		var in treasury.CreatePaymentInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("%w: payload paiement invalide: %v", treasury.ErrInvalidInput, err)
		}
		device := actor.DeviceID
		return s.Treasury.CreatePaymentTx(ctx, tx, in, treasury.Actor{UserID: actor.UserID, DeviceID: &device})

	case "EXPENSE_CREATE":
		var in treasury.CreateExpenseInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("%w: payload dépense invalide: %v", treasury.ErrInvalidInput, err)
		}
		device := actor.DeviceID
		return s.Treasury.CreateExpenseTx(ctx, tx, in, treasury.Actor{UserID: actor.UserID, DeviceID: &device})

	case "APPROVAL_CREATE":
		var in governance.CreateApprovalInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &governance.ErrValidation{Message: "payload approbation invalide: " + err.Error()}
		}
		device := actor.DeviceID
		return s.Governance.CreateApprovalTx(ctx, tx, in, governance.Actor{UserID: actor.UserID, DeviceID: &device})
	}
	return nil, fmt.Errorf("type d'opération non supporté: %s", opType)
}

func (s *Service) existingResult(ctx context.Context, operationID string) (*OperationResult, error) {
	var (
		status     string
		serverErr  *string
		resultRaw  []byte
	)
	err := s.Pool.QueryRow(ctx, `
		SELECT status, server_error, result_data
		FROM sync_operations
		WHERE operation_id = $1::uuid`, operationID,
	).Scan(&status, &serverErr, &resultRaw)
	if err != nil {
		return nil, fmt.Errorf("charger l'opération existante: %w", err)
	}

	res := &OperationResult{OperationID: operationID, Status: status, Error: serverErr}
	if len(resultRaw) > 0 {
		res.Result = json.RawMessage(resultRaw)
	}
	if status == "CONFLICT" {
		var conflictID string
		err := s.Pool.QueryRow(ctx, `
			SELECT id::text FROM sync_conflicts
			WHERE sync_operation_id = $1::uuid
			ORDER BY created_at DESC LIMIT 1`, operationID,
		).Scan(&conflictID)
		if err == nil {
			res.ConflictID = &conflictID
		}
	}
	return res, nil
}

func (s *Service) recordConflict(ctx context.Context, tx pgx.Tx, op Operation, applyErr error, userID string) (string, error) {
	payloadSnap := string(op.Payload)
	serverSnap, _ := json.Marshal(map[string]any{
		"error":      applyErr.Error(),
		"at":         time.Now().UTC().Format(time.RFC3339),
		"operation":  op.Type,
	})
	if snap, err := json.Marshal(applyErr); err == nil {
		serverSnap = snap
	}

	entityID := op.OperationID
	var keys map[string]any
	if err := json.Unmarshal(op.Payload, &keys); err == nil {
		for _, k := range []string{"client_id", "service_record_id", "advance_id"} {
			if v, ok := keys[k].(string); ok && isUUID(v) {
				entityID = v
				break
			}
		}
	}

	var conflictID string
	err := tx.QueryRow(ctx, `
		INSERT INTO sync_conflicts
		    (sync_operation_id, entity_type, entity_id, conflict_reason, client_snapshot, server_snapshot)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5::jsonb, $6::jsonb)
		RETURNING id::text`,
		op.OperationID, supportedTypes[op.Type], entityID, applyErr.Error(), payloadSnap, string(serverSnap),
	).Scan(&conflictID)
	if err != nil {
		return "", fmt.Errorf("enregistrer le conflit: %w", err)
	}

	rows, err := tx.Query(ctx, `SELECT id::text FROM users WHERE role = 'ADMIN' AND is_active`)
	if err != nil {
		return "", fmt.Errorf("lister les administrateurs: %w", err)
	}
	var admins []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return "", fmt.Errorf("lire un administrateur: %w", err)
		}
		admins = append(admins, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("lister les administrateurs: %w", err)
	}

	refType := "sync_conflict"
	for _, adminID := range admins {
		if _, err := tx.Exec(ctx, `
			INSERT INTO notifications
			    (recipient_user_id, notification_type, title, body, reference_type, reference_id)
			VALUES ($1::uuid, 'SYNC_CONFLICT', 'Conflit de synchronisation',
			        $2, $3, $4::uuid)`,
			adminID, fmt.Sprintf("Opération %s (%s) en conflit : %s", op.OperationID, op.Type, applyErr.Error()),
			refType, conflictID,
		); err != nil {
			return "", fmt.Errorf("notifier le conflit: %w", err)
		}
	}
	return conflictID, nil
}

func isConflict(err error) bool {
	var credit *services.CreditBlockedError
	if errors.As(err, &credit) {
		return true
	}
	switch {
	case errors.Is(err, treasury.ErrAllocationExceeds),
		errors.Is(err, treasury.ErrOverAllocated),
		errors.Is(err, treasury.ErrAdvanceExceeds),
		errors.Is(err, treasury.ErrNothingToSettle),
		errors.Is(err, governance.ErrDuplicatePending):
		return true
	}
	return false
}

func isBusinessError(err error) bool {
	var treasuryValidation *treasury.ErrValidation
	if errors.As(err, &treasuryValidation) {
		return true
	}
	var governanceValidation *governance.ErrValidation
	if errors.As(err, &governanceValidation) {
		return true
	}
	for _, sentinel := range []error{
		clients.ErrNotFound, clients.ErrInvalidInput, clients.ErrPhoneTaken,
		clients.ErrInvalidCategory, clients.ErrInvalidPhone,
		services.ErrClientNotFound, services.ErrServiceNotFound, services.ErrInvoiceNotFound,
		services.ErrInvalidInput, services.ErrNoExchangeRate, services.ErrApprovalInvalid,
		services.ErrNotCancellable,
		treasury.ErrInvalidInput, treasury.ErrClientNotFound, treasury.ErrServiceNotFound,
		treasury.ErrPaymentNotFound, treasury.ErrExpenseNotFound, treasury.ErrAdvanceNotFound,
		treasury.ErrAccountNotFound, treasury.ErrAccountInactive, treasury.ErrCurrencyMismatch,
		treasury.ErrOverAllocated, treasury.ErrAllocationExceeds, treasury.ErrAdvanceExceeds,
		treasury.ErrNoExchangeRate, treasury.ErrAlreadyReversed, treasury.ErrAdvanceInUse,
		treasury.ErrApprovalInvalid, treasury.ErrNothingToSettle, treasury.ErrSameAccount,
		governance.ErrApprovalNotFound, governance.ErrClientNotFound, governance.ErrServiceNotFound,
		governance.ErrAdvanceNotFound, governance.ErrAccountNotFound, governance.ErrNotPending,
		governance.ErrSelfReview, governance.ErrDuplicatePending,
	} {
		if errors.Is(err, sentinel) {
			return true
		}
	}
	return false
}
