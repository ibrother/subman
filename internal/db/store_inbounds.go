package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// --- Server Inbounds & User Bindings ---

func verifyInboundsExistTx(ctx context.Context, tx *sql.Tx, inboundIDs []int64) error {
	for _, id := range inboundIDs {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM server_inbounds WHERE id = ?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: inbound %d", ErrNotFound, id)
		}
	}
	return nil
}

const serverInboundSelectSQL = `
	SELECT
		si.id, si.server_id, sv.name, sv.enabled,
		si.inbound_tag, si.protocol, si.flow,
		si.enabled, si.auto_bind_new_users, si.present_in_xray,
		COALESCE((SELECT COUNT(1) FROM user_inbounds ui WHERE ui.inbound_id = si.id), 0) AS bound_users,
		COALESCE((SELECT COUNT(1) FROM node_inbounds ni WHERE ni.inbound_id = si.id), 0) AS dep_nodes,
		si.last_seen_at, si.created_at, si.updated_at
	FROM server_inbounds si
	JOIN servers sv ON sv.id = si.server_id
`

func scanServerInbound(scanner interface{ Scan(...any) error }) (ServerInbound, error) {
	var ib ServerInbound
	var svEnabled, enabled, autoBind, present int
	var lastSeen sql.NullString
	var createdAt, updatedAt string
	err := scanner.Scan(
		&ib.ID, &ib.ServerID, &ib.ServerName, &svEnabled,
		&ib.InboundTag, &ib.Protocol, &ib.Flow,
		&enabled, &autoBind, &present,
		&ib.BoundUserCount, &ib.DependentNodeCount,
		&lastSeen, &createdAt, &updatedAt,
	)
	if err != nil {
		return ib, err
	}
	ib.ServerEnabled = svEnabled != 0
	ib.Enabled = enabled != 0
	ib.AutoBindNewUsers = autoBind != 0
	ib.PresentInXray = present != 0
	ib.LastSeenAt = parseTimePtr(lastSeen)
	ib.CreatedAt = parseTime(createdAt)
	ib.UpdatedAt = parseTime(updatedAt)
	return ib, nil
}

func (s *Store) ListServerInbounds(ctx context.Context) ([]ServerInbound, error) {
	rows, err := s.readDB.QueryContext(ctx, serverInboundSelectSQL+` ORDER BY si.server_id ASC, si.inbound_tag ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ServerInbound
	for rows.Next() {
		ib, err := scanServerInbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ib)
	}
	return out, rows.Err()
}

func (s *Store) ListServerInboundsByServer(ctx context.Context, serverID int64) ([]ServerInbound, error) {
	rows, err := s.readDB.QueryContext(ctx, serverInboundSelectSQL+` WHERE si.server_id = ? ORDER BY si.inbound_tag ASC`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ServerInbound
	for rows.Next() {
		ib, err := scanServerInbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ib)
	}
	return out, rows.Err()
}

func (s *Store) GetServerInbound(ctx context.Context, id int64) (ServerInbound, error) {
	ib, err := scanServerInbound(s.readDB.QueryRowContext(ctx, serverInboundSelectSQL+` WHERE si.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ib, ErrNotFound
	}
	return ib, err
}

// SyncDiscoveredInbounds upserts live Xray inbounds for an enabled server.
// Brand-new inbounds default to enabled=false and inherit defaultAutoBind from the parent server.
// Previously known inbounds missing from live are soft-marked present_in_xray=0 (preserving bindings).
func (s *Store) SyncDiscoveredInbounds(ctx context.Context, serverID int64, defaultAutoBind bool, live []DiscoveredInboundInput) ([]ServerInbound, error) {
	now := nowRFC3339()
	liveSet := make(map[string]string, len(live))
	for _, item := range live {
		tag := strings.TrimSpace(item.Tag)
		if tag == "" {
			continue
		}
		liveSet[tag] = strings.ToLower(strings.TrimSpace(item.Protocol))
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	for tag, proto := range liveSet {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO server_inbounds (
				server_id, inbound_tag, protocol, flow, enabled, auto_bind_new_users, present_in_xray, last_seen_at, created_at, updated_at
			)
			VALUES (?, ?, ?, '', 0, ?, 1, ?, ?, ?)
			ON CONFLICT(server_id, inbound_tag) DO UPDATE SET
				protocol = excluded.protocol,
				present_in_xray = 1,
				last_seen_at = excluded.last_seen_at,
				updated_at = excluded.updated_at
		`, serverID, tag, proto, boolToInt(defaultAutoBind), now, now, now); err != nil {
			return nil, err
		}
	}

	// Soft-mark any existing rows on this server that were not returned by Xray ListInbounds.
	absentIDs, err := func() ([]int64, error) {
		existingRows, err := tx.QueryContext(ctx, `SELECT id, inbound_tag FROM server_inbounds WHERE server_id = ?`, serverID)
		if err != nil {
			return nil, err
		}
		defer existingRows.Close()

		var ids []int64
		for existingRows.Next() {
			var id int64
			var tag string
			if err := existingRows.Scan(&id, &tag); err != nil {
				return nil, err
			}
			if _, ok := liveSet[tag]; !ok {
				ids = append(ids, id)
			}
		}
		if err := existingRows.Err(); err != nil {
			return nil, err
		}
		return ids, nil
	}()
	if err != nil {
		return nil, err
	}

	for _, id := range absentIDs {
		if _, err := tx.ExecContext(ctx, `
			UPDATE server_inbounds SET present_in_xray = 0, updated_at = ? WHERE id = ?
		`, now, id); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ListServerInboundsByServer(ctx, serverID)
}

func (s *Store) UpdateServerInbound(ctx context.Context, id int64, flow string, enabled, autoBindNewUsers bool) (ServerInbound, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE server_inbounds
		SET flow = ?, enabled = ?, auto_bind_new_users = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(flow), boolToInt(enabled), boolToInt(autoBindNewUsers), now, id)
	if err != nil {
		return ServerInbound{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ServerInbound{}, ErrNotFound
	}
	return s.GetServerInbound(ctx, id)
}

func (s *Store) DeleteServerInbound(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Atomically disable any node templates depending on this inbound BEFORE ON DELETE CASCADE
	// removes node_inbounds rows, preventing multi-inbound split templates from silently relaxing
	// access requirements and exposing broken configs to partially-bound users.
	now := nowRFC3339()
	if _, err := tx.ExecContext(ctx, `
		UPDATE nodes
		SET enabled = 0, updated_at = ?
		WHERE id IN (SELECT node_id FROM node_inbounds WHERE inbound_id = ?)
	`, now, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM server_inbounds WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) ListUserInboundIDs(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT inbound_id FROM user_inbounds WHERE user_id = ? ORDER BY inbound_id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) listAllUserInboundIDs(ctx context.Context) (map[int64][]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT user_id, inbound_id FROM user_inbounds ORDER BY user_id ASC, inbound_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64][]int64)
	for rows.Next() {
		var uid, ibID int64
		if err := rows.Scan(&uid, &ibID); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], ibID)
	}
	return out, rows.Err()
}

func (s *Store) SetUserInbounds(ctx context.Context, userID int64, inboundIDs []int64) error {
	ids := DedupePositiveIDs(inboundIDs)
	now := nowRFC3339()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var userExists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM users WHERE id = ?`, userID).Scan(&userExists); err != nil {
		return err
	}
	if userExists == 0 {
		return ErrNotFound
	}
	if err := verifyInboundsExistTx(ctx, tx, ids); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_inbounds WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, ibID := range ids {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_inbounds (user_id, inbound_id, created_at) VALUES (?, ?, ?)
		`, userID, ibID, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AutoBindNewUserInbounds atomically binds a newly provisioned user to all inbounds matching the AND gate:
// server.enabled=1 AND server.auto_bind_new_users=1 AND inbound.enabled=1 AND inbound.auto_bind_new_users=1.
func (s *Store) AutoBindNewUserInbounds(ctx context.Context, userID int64) ([]int64, error) {
	now := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO user_inbounds (user_id, inbound_id, created_at)
		SELECT ?, si.id, ?
		FROM server_inbounds si
		JOIN servers sv ON sv.id = si.server_id
		WHERE sv.enabled = 1
		  AND sv.auto_bind_new_users = 1
		  AND si.enabled = 1
		  AND si.auto_bind_new_users = 1
	`, userID, now); err != nil {
		return nil, err
	}

	ids, err := func() ([]int64, error) {
		rows, err := tx.QueryContext(ctx, `
			SELECT inbound_id FROM user_inbounds WHERE user_id = ? ORDER BY inbound_id ASC
		`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		out := []int64{}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return out, nil
	}()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ids, nil
}

// BindAllEnabledUsersToInbound binds every currently enabled user to inboundID (idempotent).
func (s *Store) BindAllEnabledUsersToInbound(ctx context.Context, inboundID int64) (int, error) {
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM server_inbounds WHERE id = ?`, inboundID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO user_inbounds (user_id, inbound_id, created_at)
		SELECT id, ?, ? FROM users WHERE enabled = 1
	`, inboundID, nowRFC3339())
	if err != nil {
		return 0, err
	}
	aff, _ := res.RowsAffected()
	return int(aff), nil
}

// ListEnabledUsersByInbound returns map[inboundID] -> map[xrayEmail]User for all enabled users bound to each inbound.
func (s *Store) ListEnabledUsersByInbound(ctx context.Context) (map[int64]map[string]User, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT ui.inbound_id, u.id, u.email, u.role, u.enabled, u.xray_uuid, u.uuid_reset_at, u.sub_token, u.created_at, u.updated_at, u.last_login_at
		FROM user_inbounds ui
		JOIN users u ON u.id = ui.user_id
		WHERE u.enabled = 1
		ORDER BY ui.inbound_id ASC, u.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]map[string]User)
	for rows.Next() {
		var ibID int64
		var u User
		var enabled int
		var uuidResetAt, lastLoginAt sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(
			&ibID, &u.ID, &u.Email, &u.Role, &enabled, &u.XrayUUID, &uuidResetAt,
			&u.SubToken, &createdAt, &updatedAt, &lastLoginAt,
		); err != nil {
			return nil, err
		}
		u.Enabled = enabled != 0
		u.UUIDResetAt = parseTimePtr(uuidResetAt)
		u.CreatedAt = parseTime(createdAt)
		u.UpdatedAt = parseTime(updatedAt)
		u.LastLoginAt = parseTimePtr(lastLoginAt)

		if out[ibID] == nil {
			out[ibID] = make(map[string]User)
		}
		out[ibID][u.XrayEmail()] = u
	}
	return out, rows.Err()
}
