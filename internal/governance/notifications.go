package governance

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) ListNotifications(ctx context.Context, userID string, unreadOnly bool, limit int) ([]Notification, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, notification_type, title, body, reference_type, reference_id::text,
		       status, created_at, read_at, processed_at
		FROM notifications
		WHERE recipient_user_id = $1::uuid
		  AND ($2 = FALSE OR status = 'UNREAD')
		ORDER BY created_at DESC
		LIMIT $3`, userID, unreadOnly, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les notifications: %w", err)
	}
	defer rows.Close()

	list := make([]Notification, 0)
	for rows.Next() {
		var (
			n          Notification
			refType    pgtype.Text
			refID      pgtype.Text
			readAt     pgtype.Timestamptz
			processedAt pgtype.Timestamptz
		)
		if err := rows.Scan(&n.ID, &n.NotificationType, &n.Title, &n.Body, &refType, &refID,
			&n.Status, &n.CreatedAt, &readAt, &processedAt); err != nil {
			return nil, fmt.Errorf("lire une notification: %w", err)
		}
		if refType.Valid {
			n.ReferenceType = &refType.String
		}
		if refID.Valid {
			n.ReferenceID = &refID.String
		}
		if readAt.Valid {
			n.ReadAt = &readAt.Time
		}
		if processedAt.Valid {
			n.ProcessedAt = &processedAt.Time
		}
		list = append(list, n)
	}
	return list, rows.Err()
}

func (s *Service) MarkNotificationRead(ctx context.Context, userID, id string) (*Notification, error) {
	var (
		n          Notification
		refType    pgtype.Text
		refID      pgtype.Text
		readAt     pgtype.Timestamptz
		processedAt pgtype.Timestamptz
	)
	err := s.Pool.QueryRow(ctx, `
		UPDATE notifications
		SET status = CASE WHEN status = 'UNREAD' THEN 'READ' ELSE status END,
		    read_at = COALESCE(read_at, NOW())
		WHERE id = $1::uuid AND recipient_user_id = $2::uuid
		RETURNING id::text, notification_type, title, body, reference_type, reference_id::text,
		          status, created_at, read_at, processed_at`, id, userID,
	).Scan(&n.ID, &n.NotificationType, &n.Title, &n.Body, &refType, &refID,
		&n.Status, &n.CreatedAt, &readAt, &processedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotificationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("marquer la notification: %w", err)
	}
	if refType.Valid {
		n.ReferenceType = &refType.String
	}
	if refID.Valid {
		n.ReferenceID = &refID.String
	}
	if readAt.Valid {
		n.ReadAt = &readAt.Time
	}
	if processedAt.Valid {
		n.ProcessedAt = &processedAt.Time
	}
	return &n, nil
}
