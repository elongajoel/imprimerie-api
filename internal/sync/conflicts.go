package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrConflictNotFound  = errors.New("conflit de synchronisation introuvable")
	ErrConflictHandled   = errors.New("ce conflit a déjà été traité")
	ErrConflictValidation = errors.New("données invalides")
)

type Conflict struct {
	ID             string         `json:"id"`
	OperationID    string         `json:"sync_operation_id"`
	OperationType  string         `json:"operation_type"`
	EntityType     string         `json:"entity_type"`
	EntityID       string         `json:"entity_id"`
	ConflictReason string         `json:"conflict_reason"`
	ClientSnapshot map[string]any `json:"client_snapshot"`
	ServerSnapshot map[string]any `json:"server_snapshot"`
	Status         string         `json:"status"`
	ResolvedBy     *string        `json:"resolved_by"`
	ResolutionNote *string        `json:"resolution_note"`
	CreatedAt      time.Time      `json:"created_at"`
	ResolvedAt     *time.Time     `json:"resolved_at"`
}

type ResolveConflictInput struct {
	Status string `json:"status"`
	Note   string `json:"note"`
}

func (s *Service) ListConflicts(ctx context.Context, status string, limit int) ([]Conflict, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != "" && status != "OPEN" && status != "RESOLVED" && status != "DISMISSED" {
		return nil, fmt.Errorf("%w: status doit être OPEN, RESOLVED ou DISMISSED", ErrConflictValidation)
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT c.id::text, c.sync_operation_id::text, o.operation_type, c.entity_type, c.entity_id::text,
		       c.conflict_reason, c.client_snapshot, c.server_snapshot, c.status,
		       c.resolved_by::text, c.resolution_note, c.created_at, c.resolved_at
		FROM sync_conflicts c
		JOIN sync_operations o ON o.operation_id = c.sync_operation_id
		WHERE ($1 = '' OR c.status = $1)
		ORDER BY c.created_at DESC
		LIMIT $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les conflits: %w", err)
	}
	defer rows.Close()

	list := make([]Conflict, 0)
	for rows.Next() {
		c, err := scanConflict(rows)
		if err != nil {
			return nil, fmt.Errorf("lire un conflit: %w", err)
		}
		list = append(list, *c)
	}
	return list, rows.Err()
}

func scanConflict(row pgx.Row) (*Conflict, error) {
	var (
		c          Conflict
		clientRaw  []byte
		serverRaw  []byte
		resolvedBy *string
		note       *string
		resolvedAt *time.Time
	)
	err := row.Scan(&c.ID, &c.OperationID, &c.OperationType, &c.EntityType, &c.EntityID,
		&c.ConflictReason, &clientRaw, &serverRaw, &c.Status,
		&resolvedBy, &note, &c.CreatedAt, &resolvedAt)
	if err != nil {
		return nil, err
	}
	if len(clientRaw) > 0 {
		_ = json.Unmarshal(clientRaw, &c.ClientSnapshot)
	}
	if len(serverRaw) > 0 {
		_ = json.Unmarshal(serverRaw, &c.ServerSnapshot)
	}
	c.ResolvedBy = resolvedBy
	c.ResolutionNote = note
	c.ResolvedAt = resolvedAt
	return &c, nil
}

func (s *Service) ResolveConflict(ctx context.Context, id, userID string, in ResolveConflictInput) (*Conflict, error) {
	status := strings.ToUpper(strings.TrimSpace(in.Status))
	if status != "RESOLVED" && status != "DISMISSED" {
		return nil, fmt.Errorf("%w: status doit être RESOLVED ou DISMISSED", ErrConflictValidation)
	}
	note := strings.TrimSpace(in.Note)
	if note == "" || len(note) > 500 {
		return nil, fmt.Errorf("%w: une note de résolution est obligatoire (500 caractères max)", ErrConflictValidation)
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var current string
	err = tx.QueryRow(ctx, `SELECT status FROM sync_conflicts WHERE id = $1::uuid FOR UPDATE`, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConflictNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger le conflit: %w", err)
	}
	if current != "OPEN" {
		return nil, ErrConflictHandled
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sync_conflicts
		SET status = $2, resolved_by = $3::uuid, resolution_note = $4, resolved_at = NOW()
		WHERE id = $1::uuid`, id, status, userID, note,
	); err != nil {
		return nil, fmt.Errorf("résoudre le conflit: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE notifications
		SET status = 'PROCESSED', processed_at = NOW()
		WHERE reference_type = 'sync_conflict' AND reference_id = $1::uuid AND status <> 'PROCESSED'`, id,
	); err != nil {
		return nil, fmt.Errorf("traiter les notifications: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (user_id, action, entity_type, entity_id, before_data, after_data, reason)
		VALUES ($1::uuid, 'SYNC_CONFLICT_RESOLVED', 'sync_conflicts', $2::uuid, $3, $4, $5)`,
		userID, id,
		map[string]any{"status": "OPEN"},
		map[string]any{"status": status},
		note,
	); err != nil {
		return nil, fmt.Errorf("écrire le journal d'audit: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la résolution: %w", err)
	}

	c, err := scanConflict(s.Pool.QueryRow(ctx, `
		SELECT c.id::text, c.sync_operation_id::text, o.operation_type, c.entity_type, c.entity_id::text,
		       c.conflict_reason, c.client_snapshot, c.server_snapshot, c.status,
		       c.resolved_by::text, c.resolution_note, c.created_at, c.resolved_at
		FROM sync_conflicts c
		JOIN sync_operations o ON o.operation_id = c.sync_operation_id
		WHERE c.id = $1::uuid`, id))
	if err != nil {
		return nil, fmt.Errorf("recharger le conflit: %w", err)
	}
	return c, nil
}
