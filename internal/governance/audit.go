package governance

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) ListAuditLogs(ctx context.Context, action, entityType, entityID string, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT al.id::text, al.user_id::text, u.username, al.device_id::text, al.action,
		       al.entity_type, al.entity_id::text, al.before_data, al.after_data,
		       al.reason, al.approval_request_id::text, al.created_at
		FROM audit_logs al
		JOIN users u ON u.id = al.user_id
		WHERE ($1 = '' OR al.action = $1)
		  AND ($2 = '' OR al.entity_type = $2)
		  AND ($3 = '' OR al.entity_id = $3::uuid)
		ORDER BY al.created_at DESC
		LIMIT $4`, action, entityType, entityID, limit)
	if err != nil {
		return nil, fmt.Errorf("lister le journal d'audit: %w", err)
	}
	defer rows.Close()

	list := make([]AuditLog, 0)
	for rows.Next() {
		var (
			a           AuditLog
			deviceID    pgtype.Text
			beforeRaw   []byte
			afterRaw    []byte
			reason      pgtype.Text
			approvalID  pgtype.Text
		)
		if err := rows.Scan(&a.ID, &a.UserID, &a.Username, &deviceID, &a.Action,
			&a.EntityType, &a.EntityID, &beforeRaw, &afterRaw,
			&reason, &approvalID, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("lire une entrée d'audit: %w", err)
		}
		if deviceID.Valid {
			a.DeviceID = &deviceID.String
		}
		if reason.Valid {
			a.Reason = &reason.String
		}
		if approvalID.Valid {
			a.ApprovalRequestID = &approvalID.String
		}
		if len(beforeRaw) > 0 {
			_ = json.Unmarshal(beforeRaw, &a.BeforeData)
		}
		if len(afterRaw) > 0 {
			_ = json.Unmarshal(afterRaw, &a.AfterData)
		}
		list = append(list, a)
	}
	return list, rows.Err()
}
