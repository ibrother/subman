package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// --- Servers ---

func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, name, grpc_addr, enabled, auto_bind_new_users, last_seen_at, last_error, created_at, updated_at
		FROM servers ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Server
	for rows.Next() {
		var sv Server
		var enabled, autoBind int
		var lastSeen sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(&sv.ID, &sv.Name, &sv.GRPCAddr, &enabled, &autoBind, &lastSeen, &sv.LastError, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		sv.Enabled = enabled != 0
		sv.AutoBindNewUsers = autoBind != 0
		sv.LastSeenAt = parseTimePtr(lastSeen)
		sv.CreatedAt = parseTime(createdAt)
		sv.UpdatedAt = parseTime(updatedAt)
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *Store) GetServer(ctx context.Context, id int64) (Server, error) {
	var sv Server
	var enabled, autoBind int
	var lastSeen sql.NullString
	var createdAt, updatedAt string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, name, grpc_addr, enabled, auto_bind_new_users, last_seen_at, last_error, created_at, updated_at
		FROM servers WHERE id = ?
	`, id).Scan(&sv.ID, &sv.Name, &sv.GRPCAddr, &enabled, &autoBind, &lastSeen, &sv.LastError, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return sv, ErrNotFound
	}
	if err != nil {
		return sv, err
	}
	sv.Enabled = enabled != 0
	sv.AutoBindNewUsers = autoBind != 0
	sv.LastSeenAt = parseTimePtr(lastSeen)
	sv.CreatedAt = parseTime(createdAt)
	sv.UpdatedAt = parseTime(updatedAt)
	return sv, nil
}

func (s *Store) CreateServer(ctx context.Context, name, grpcAddr string, enabled, autoBindNewUsers bool) (Server, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO servers (name, grpc_addr, enabled, auto_bind_new_users, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(name), strings.TrimSpace(grpcAddr), boolToInt(enabled), boolToInt(autoBindNewUsers), now, now)
	if err != nil {
		if isConstraintErr(err) {
			return Server{}, ErrDuplicate
		}
		return Server{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Server{}, err
	}
	return s.GetServer(ctx, id)
}

func (s *Store) UpdateServer(ctx context.Context, id int64, name, grpcAddr string, enabled, autoBindNewUsers bool) (Server, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE servers SET name = ?, grpc_addr = ?, enabled = ?, auto_bind_new_users = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(name), strings.TrimSpace(grpcAddr), boolToInt(enabled), boolToInt(autoBindNewUsers), now, id)
	if err != nil {
		if isConstraintErr(err) {
			return Server{}, ErrDuplicate
		}
		return Server{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Server{}, ErrNotFound
	}
	return s.GetServer(ctx, id)
}

func (s *Store) DeleteServer(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Atomically disable any node templates depending on any inbound of this server BEFORE
	// ON DELETE CASCADE removes server_inbounds/node_inbounds rows.
	now := nowRFC3339()
	if _, err := tx.ExecContext(ctx, `
		UPDATE nodes
		SET enabled = 0, updated_at = ?
		WHERE id IN (
			SELECT ni.node_id
			FROM node_inbounds ni
			JOIN server_inbounds si ON si.id = ni.inbound_id
			WHERE si.server_id = ?
		)
	`, now, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM servers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) UpdateServerHealth(ctx context.Context, id int64, seen bool, lastErr string) error {
	now := nowRFC3339()
	if seen {
		_, err := s.db.ExecContext(ctx, `
			UPDATE servers SET last_seen_at = ?, last_error = ?, updated_at = ? WHERE id = ?
		`, now, lastErr, now, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE servers SET last_error = ?, updated_at = ? WHERE id = ?
	`, lastErr, now, id)
	return err
}
