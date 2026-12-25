package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// --- Server Inbounds & Effective Xray User Resolution ---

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
		si.enabled, si.present_in_xray,
		COALESCE((SELECT COUNT(1) FROM node_inbounds ni WHERE ni.inbound_id = si.id), 0) AS dep_nodes,
		si.last_seen_at, si.created_at, si.updated_at
	FROM server_inbounds si
	JOIN servers sv ON sv.id = si.server_id
`

func scanServerInbound(scanner interface{ Scan(...any) error }) (ServerInbound, error) {
	var ib ServerInbound
	var svEnabled, enabled, present int
	var lastSeen sql.NullString
	var createdAt, updatedAt string
	err := scanner.Scan(
		&ib.ID, &ib.ServerID, &ib.ServerName, &svEnabled,
		&ib.InboundTag, &ib.Protocol, &ib.Flow,
		&enabled, &present,
		&ib.DependentNodeCount,
		&lastSeen, &createdAt, &updatedAt,
	)
	if err != nil {
		return ib, err
	}
	ib.ServerEnabled = svEnabled != 0
	ib.Enabled = enabled != 0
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
// Brand-new inbounds default to enabled=false.
// Previously known inbounds missing from live are soft-marked present_in_xray=0 (preserving dependencies).
func (s *Store) SyncDiscoveredInbounds(ctx context.Context, serverID int64, live []DiscoveredInboundInput) ([]ServerInbound, error) {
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
				server_id, inbound_tag, protocol, flow, enabled, present_in_xray, last_seen_at, created_at, updated_at
			)
			VALUES (?, ?, ?, '', 0, 1, ?, ?, ?)
			ON CONFLICT(server_id, inbound_tag) DO UPDATE SET
				protocol = excluded.protocol,
				present_in_xray = 1,
				last_seen_at = excluded.last_seen_at,
				updated_at = excluded.updated_at
		`, serverID, tag, proto, now, now, now); err != nil {
			return nil, err
		}
	}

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

// pruneCoveredGraceTx removes any pending delayed-revocation grace rows whose (user_id, inbound_id)
// is now actively covered by an enabled usable node template bound to that user.
func pruneCoveredGraceTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		DELETE FROM user_inbound_grace
		WHERE EXISTS (
			SELECT 1
			FROM user_nodes un
			JOIN nodes n ON n.id = un.node_id
			JOIN node_inbounds ni ON ni.node_id = n.id
			WHERE un.user_id = user_inbound_grace.user_id
			  AND ni.inbound_id = user_inbound_grace.inbound_id
			  AND n.enabled = 1
			  AND NOT EXISTS (
			    SELECT 1
			    FROM node_inbounds ni2
			    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
			    JOIN servers sv2 ON sv2.id = si2.server_id
			    WHERE ni2.node_id = n.id
			      AND (sv2.enabled = 0 OR si2.enabled = 0)
			  )
		)
	`)
	return err
}

func hasProtectedUserOnInboundTx(ctx context.Context, tx *sql.Tx, inboundID int64, nowStr string, isProtected func(User) bool) (bool, error) {
	if isProtected == nil {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT u.id, u.email, u.role, u.enabled
		FROM users u
		WHERE u.id IN (
			SELECT un.user_id
			FROM user_nodes un
			JOIN node_inbounds ni ON ni.node_id = un.node_id
			WHERE ni.inbound_id = ?
			UNION
			SELECT g.user_id
			FROM user_inbound_grace g
			WHERE g.inbound_id = ? AND g.expires_at > ?
		)
	`, inboundID, inboundID, nowStr)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var users []User
	for rows.Next() {
		var (
			u          User
			enabledInt int
		)
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &enabledInt); err != nil {
			return false, err
		}
		u.Enabled = enabledInt != 0
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return slices.ContainsFunc(users, isProtected), nil
}

func hasProtectedUserOnServerTx(ctx context.Context, tx *sql.Tx, serverID int64, nowStr string, isProtected func(User) bool) (bool, error) {
	if isProtected == nil {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT u.id, u.email, u.role, u.enabled
		FROM users u
		WHERE u.id IN (
			SELECT un.user_id
			FROM user_nodes un
			JOIN node_inbounds ni ON ni.node_id = un.node_id
			JOIN server_inbounds si ON si.id = ni.inbound_id
			WHERE si.server_id = ?
			UNION
			SELECT g.user_id
			FROM user_inbound_grace g
			JOIN server_inbounds si ON si.id = g.inbound_id
			WHERE si.server_id = ? AND g.expires_at > ?
		)
	`, serverID, serverID, nowStr)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	var users []User
	for rows.Next() {
		var (
			u          User
			enabledInt int
		)
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &enabledInt); err != nil {
			return false, err
		}
		u.Enabled = enabledInt != 0
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return slices.ContainsFunc(users, isProtected), nil
}

func (s *Store) UpdateServerInbound(ctx context.Context, id int64, flow string, enabled bool, isProtected func(User) bool) (ServerInbound, error) {
	now := nowRFC3339()
	trimmedFlow := strings.TrimSpace(flow)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ServerInbound{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		curFlow       string
		curEnabledInt int
	)
	if err := tx.QueryRowContext(ctx, `SELECT flow, enabled FROM server_inbounds WHERE id = ?`, id).Scan(&curFlow, &curEnabledInt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ServerInbound{}, ErrNotFound
		}
		return ServerInbound{}, err
	}
	curEnabled := curEnabledInt != 0
	if isProtected != nil && (curEnabled != enabled || curFlow != trimmedFlow) {
		protected, err := hasProtectedUserOnInboundTx(ctx, tx, id, now, isProtected)
		if err != nil {
			return ServerInbound{}, err
		}
		if protected {
			return ServerInbound{}, ErrProtectedTarget
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE server_inbounds
		SET flow = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, trimmedFlow, boolToInt(enabled), now, id); err != nil {
		return ServerInbound{}, err
	}
	if enabled {
		if err := pruneCoveredGraceTx(ctx, tx); err != nil {
			return ServerInbound{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE inbound_id = ?`, id); err != nil {
			return ServerInbound{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ServerInbound{}, err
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
	// access requirements and exposing broken configs to bound users.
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

// ListEffectiveInboundIDsForUser returns the deduplicated set of enabled inbound IDs that
// userID should currently be registered on in Xray: the union of all enabled inbounds
// depended on by userID's active usable bound node templates plus any non-expired grace rows.
func (s *Store) ListEffectiveInboundIDsForUser(ctx context.Context, userID int64, now time.Time) ([]int64, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT inbound_id FROM (
			SELECT ni.inbound_id AS inbound_id
			FROM users u
			JOIN user_nodes un ON un.user_id = u.id
			JOIN nodes n ON n.id = un.node_id
			JOIN node_inbounds ni ON ni.node_id = n.id
			WHERE u.id = ?
			  AND u.enabled = 1
			  AND n.enabled = 1
			  AND NOT EXISTS (
			    SELECT 1
			    FROM node_inbounds ni2
			    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
			    JOIN servers sv2 ON sv2.id = si2.server_id
			    WHERE ni2.node_id = n.id
			      AND (sv2.enabled = 0 OR si2.enabled = 0)
			  )
			UNION
			SELECT g.inbound_id AS inbound_id
			FROM users u
			JOIN user_inbound_grace g ON g.user_id = u.id
			JOIN server_inbounds si ON si.id = g.inbound_id
			JOIN servers sv ON sv.id = si.server_id
			WHERE u.id = ?
			  AND u.enabled = 1
			  AND g.expires_at > ?
			  AND si.enabled = 1
			  AND sv.enabled = 1
		)
		ORDER BY inbound_id ASC
	`, userID, userID, nowStr)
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

// ListEnabledUsersByInbound returns map[inboundID] -> map[xrayEmail]User for all enabled users
// that should currently be registered on each enabled inbound (deduplicated union of active usable
// node template dependencies and non-expired delayed-revocation grace entries).
func (s *Store) ListEnabledUsersByInbound(ctx context.Context, now time.Time) (map[int64]map[string]User, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT eff.inbound_id, u.id, u.email, u.role, u.enabled, u.xray_uuid, u.uuid_reset_at, u.sub_token, u.created_at, u.updated_at, u.last_login_at
		FROM (
			SELECT un.user_id AS user_id, ni.inbound_id AS inbound_id
			FROM user_nodes un
			JOIN nodes n ON n.id = un.node_id
			JOIN node_inbounds ni ON ni.node_id = n.id
			WHERE n.enabled = 1
			  AND NOT EXISTS (
			    SELECT 1
			    FROM node_inbounds ni2
			    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
			    JOIN servers sv2 ON sv2.id = si2.server_id
			    WHERE ni2.node_id = n.id
			      AND (sv2.enabled = 0 OR si2.enabled = 0)
			  )
			UNION
			SELECT g.user_id AS user_id, g.inbound_id AS inbound_id
			FROM user_inbound_grace g
			JOIN server_inbounds si ON si.id = g.inbound_id
			JOIN servers sv ON sv.id = si.server_id
			WHERE g.expires_at > ?
			  AND si.enabled = 1
			  AND sv.enabled = 1
		) eff
		JOIN users u ON u.id = eff.user_id
		WHERE u.enabled = 1
		ORDER BY eff.inbound_id ASC, u.id ASC
	`, nowStr)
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

// --- Delayed Inbound Revocation Grace Period ---

const userInboundGraceSelectSQL = `
	SELECT
		g.user_id, g.inbound_id, si.server_id, sv.name, si.inbound_tag, si.protocol, g.expires_at, g.created_at
	FROM user_inbound_grace g
	JOIN users u ON u.id = g.user_id
	JOIN server_inbounds si ON si.id = g.inbound_id
	JOIN servers sv ON sv.id = si.server_id
	WHERE u.enabled = 1
	  AND si.enabled = 1
	  AND sv.enabled = 1
	  AND g.expires_at > ?
	  AND NOT EXISTS (
	    SELECT 1
	    FROM user_nodes un
	    JOIN nodes n ON n.id = un.node_id
	    JOIN node_inbounds ni ON ni.node_id = n.id
	    WHERE un.user_id = g.user_id
	      AND ni.inbound_id = g.inbound_id
	      AND n.enabled = 1
	      AND NOT EXISTS (
	        SELECT 1
	        FROM node_inbounds ni2
	        JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
	        JOIN servers sv2 ON sv2.id = si2.server_id
	        WHERE ni2.node_id = n.id
	          AND (sv2.enabled = 0 OR si2.enabled = 0)
	      )
	  )
`

func scanUserInboundGrace(scanner interface{ Scan(...any) error }) (UserInboundGrace, error) {
	var g UserInboundGrace
	var expiresAt, createdAt string
	if err := scanner.Scan(
		&g.UserID, &g.InboundID, &g.ServerID, &g.ServerName, &g.InboundTag, &g.Protocol, &expiresAt, &createdAt,
	); err != nil {
		return g, err
	}
	g.ExpiresAt = parseTime(expiresAt)
	g.CreatedAt = parseTime(createdAt)
	return g, nil
}

func (s *Store) ListPendingUserInboundGrace(ctx context.Context, userID int64, now time.Time) ([]UserInboundGrace, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	rows, err := s.readDB.QueryContext(ctx,
		userInboundGraceSelectSQL+` AND g.user_id = ? ORDER BY g.expires_at ASC, g.inbound_id ASC`,
		nowStr, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []UserInboundGrace{}
	for rows.Next() {
		g, err := scanUserInboundGrace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) ListAllPendingUserInboundGrace(ctx context.Context, now time.Time) (map[int64][]UserInboundGrace, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	rows, err := s.readDB.QueryContext(ctx,
		userInboundGraceSelectSQL+` ORDER BY g.user_id ASC, g.expires_at ASC, g.inbound_id ASC`,
		nowStr,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64][]UserInboundGrace)
	for rows.Next() {
		g, err := scanUserInboundGrace(rows)
		if err != nil {
			return nil, err
		}
		out[g.UserID] = append(out[g.UserID], g)
	}
	return out, rows.Err()
}

// ClearUserInboundGrace deletes pending delayed-revocation grace entries for userID.
// When inboundID <= 0, all grace entries for userID are removed.
func (s *Store) ClearUserInboundGrace(ctx context.Context, userID, inboundID int64, isProtected func(User) bool) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		u          User
		enabledInt int
	)
	if err := tx.QueryRowContext(ctx, `SELECT id, email, role, enabled FROM users WHERE id = ?`, userID).
		Scan(&u.ID, &u.Email, &u.Role, &enabledInt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	u.Enabled = enabledInt != 0
	if isProtected != nil && isProtected(u) {
		return 0, ErrProtectedTarget
	}

	var res sql.Result
	if inboundID > 0 {
		res, err = tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE user_id = ? AND inbound_id = ?`, userID, inboundID)
	} else {
		res, err = tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE user_id = ?`, userID)
	}
	if err != nil {
		return 0, err
	}
	aff, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(aff), nil
}

// PruneExpiredUserInboundGrace removes all expired grace rows (expires_at <= now) and returns the count removed.
func (s *Store) PruneExpiredUserInboundGrace(ctx context.Context, now time.Time) (int, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE expires_at <= ?`, nowStr)
	if err != nil {
		return 0, err
	}
	aff, _ := res.RowsAffected()
	return int(aff), nil
}
