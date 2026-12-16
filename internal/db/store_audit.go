package db

import (
	"context"
	"database/sql"
)

// --- Audit Logs ---

func (s *Store) AddAuditLog(ctx context.Context, actorUserID *int64, action, target, detail string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_logs (actor_user_id, action, target, detail, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, actorUserID, action, target, detail, nowRFC3339())
	return err
}

func (s *Store) ListAuditLogs(ctx context.Context, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT a.id, a.actor_user_id, COALESCE(u.email, 'system'), a.action, a.target, a.detail, a.created_at
		FROM audit_logs a
		LEFT JOIN users u ON u.id = a.actor_user_id
		ORDER BY a.id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditLog
	for rows.Next() {
		var l AuditLog
		var actorID sql.NullInt64
		var createdAt string
		if err := rows.Scan(&l.ID, &actorID, &l.ActorEmail, &l.Action, &l.Target, &l.Detail, &createdAt); err != nil {
			return nil, err
		}
		if actorID.Valid {
			v := actorID.Int64
			l.ActorUserID = &v
		}
		l.CreatedAt = parseTime(createdAt)
		out = append(out, l)
	}
	return out, rows.Err()
}
