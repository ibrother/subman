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

// --- Nodes (Mihomo node YAML templates + required Inbound dependencies + User Bindings) ---

func verifyNodesExistTx(ctx context.Context, tx *sql.Tx, nodeIDs []int64) error {
	for _, id := range nodeIDs {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: node %d", ErrNotFound, id)
		}
	}
	return nil
}

func activeInboundSetForUserTx(ctx context.Context, tx *sql.Tx, userID int64) (map[int64]struct{}, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT ni.inbound_id
		FROM user_nodes un
		JOIN nodes n ON n.id = un.node_id
		JOIN node_inbounds ni ON ni.node_id = n.id
		WHERE un.user_id = ?
		  AND n.enabled = 1
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni2
		    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
		    JOIN servers sv2 ON sv2.id = si2.server_id
		    WHERE ni2.node_id = n.id
		      AND (sv2.enabled = 0 OR si2.enabled = 0)
		  )
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]struct{})
	for rows.Next() {
		var ibID int64
		if err := rows.Scan(&ibID); err != nil {
			return nil, err
		}
		out[ibID] = struct{}{}
	}
	return out, rows.Err()
}

func activeInboundSetForNodeTx(ctx context.Context, tx *sql.Tx, nodeID int64) (map[int64]struct{}, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT ni.inbound_id
		FROM nodes n
		JOIN node_inbounds ni ON ni.node_id = n.id
		WHERE n.id = ?
		  AND n.enabled = 1
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni2
		    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
		    JOIN servers sv2 ON sv2.id = si2.server_id
		    WHERE ni2.node_id = n.id
		      AND (sv2.enabled = 0 OR si2.enabled = 0)
		  )
	`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64]struct{})
	for rows.Next() {
		var ibID int64
		if err := rows.Scan(&ibID); err != nil {
			return nil, err
		}
		out[ibID] = struct{}{}
	}
	return out, rows.Err()
}

func clearGraceForUserInboundsTx(ctx context.Context, tx *sql.Tx, userID int64, inboundSet map[int64]struct{}) error {
	for ibID := range inboundSet {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE user_id = ? AND inbound_id = ?`, userID, ibID); err != nil {
			return err
		}
	}
	return nil
}

func sortedMapKeys(m map[int64]struct{}) []int64 {
	if len(m) == 0 {
		return []int64{}
	}
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func (s *Store) listNodeInboundIDMap(ctx context.Context) (map[int64][]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT node_id, inbound_id FROM node_inbounds ORDER BY node_id ASC, inbound_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64][]int64)
	for rows.Next() {
		var nodeID, inboundID int64
		if err := rows.Scan(&nodeID, &inboundID); err != nil {
			return nil, err
		}
		out[nodeID] = append(out[nodeID], inboundID)
	}
	return out, rows.Err()
}

func (s *Store) ListNodes(ctx context.Context) ([]Node, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT
			n.id, n.name, n.protocol, n.mihomo_yaml_template, n.sort_order,
			n.enabled, n.auto_bind_new_users,
			COALESCE((SELECT COUNT(1) FROM user_nodes un WHERE un.node_id = n.id), 0) AS bound_users,
			n.created_at, n.updated_at
		FROM nodes n
		ORDER BY n.sort_order ASC, n.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Node
	for rows.Next() {
		var n Node
		var enabled, autoBind int
		var createdAt, updatedAt string
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder,
			&enabled, &autoBind, &n.BoundUserCount, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		n.Enabled = enabled != 0
		n.AutoBindNewUsers = autoBind != 0
		n.InboundIDs = []int64{}
		n.CreatedAt = parseTime(createdAt)
		n.UpdatedAt = parseTime(updatedAt)
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	depMap, err := s.listNodeInboundIDMap(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if deps, ok := depMap[out[i].ID]; ok {
			out[i].InboundIDs = deps
		}
	}
	return out, nil
}

// ListAccessibleNodesForUser returns enabled Mihomo node templates bound to userID that have >= 1
// dependent inbound and for which EVERY dependent inbound is enabled and belongs to an enabled server.
func (s *Store) ListAccessibleNodesForUser(ctx context.Context, userID int64) ([]Node, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT
			n.id, n.name, n.protocol, n.mihomo_yaml_template, n.sort_order,
			n.enabled, n.auto_bind_new_users, n.created_at, n.updated_at
		FROM nodes n
		JOIN user_nodes un ON un.node_id = n.id AND un.user_id = ?
		WHERE n.enabled = 1
		  AND EXISTS (SELECT 1 FROM node_inbounds ni WHERE ni.node_id = n.id)
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni
		    JOIN server_inbounds si ON si.id = ni.inbound_id
		    JOIN servers sv ON sv.id = si.server_id
		    WHERE ni.node_id = n.id
		      AND (sv.enabled = 0 OR si.enabled = 0)
		  )
		ORDER BY n.sort_order ASC, n.id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Node
	for rows.Next() {
		var n Node
		var enabled, autoBind int
		var createdAt, updatedAt string
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder,
			&enabled, &autoBind, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		n.Enabled = enabled != 0
		n.AutoBindNewUsers = autoBind != 0
		n.InboundIDs = []int64{}
		n.CreatedAt = parseTime(createdAt)
		n.UpdatedAt = parseTime(updatedAt)
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	depMap, err := s.listNodeInboundIDMap(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if deps, ok := depMap[out[i].ID]; ok {
			out[i].InboundIDs = deps
		}
	}
	return out, nil
}

func (s *Store) GetNode(ctx context.Context, id int64) (Node, error) {
	var n Node
	var enabled, autoBind int
	var createdAt, updatedAt string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT
			n.id, n.name, n.protocol, n.mihomo_yaml_template, n.sort_order,
			n.enabled, n.auto_bind_new_users,
			COALESCE((SELECT COUNT(1) FROM user_nodes un WHERE un.node_id = n.id), 0) AS bound_users,
			n.created_at, n.updated_at
		FROM nodes n
		WHERE n.id = ?
	`, id).Scan(
		&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder,
		&enabled, &autoBind, &n.BoundUserCount, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrNotFound
	}
	if err != nil {
		return n, err
	}
	n.Enabled = enabled != 0
	n.AutoBindNewUsers = autoBind != 0
	n.InboundIDs = []int64{}
	n.CreatedAt = parseTime(createdAt)
	n.UpdatedAt = parseTime(updatedAt)

	rows, err := s.readDB.QueryContext(ctx, `SELECT inbound_id FROM node_inbounds WHERE node_id = ? ORDER BY inbound_id ASC`, id)
	if err != nil {
		return n, err
	}
	defer rows.Close()
	for rows.Next() {
		var ibID int64
		if err := rows.Scan(&ibID); err != nil {
			return n, err
		}
		n.InboundIDs = append(n.InboundIDs, ibID)
	}
	return n, rows.Err()
}

func (s *Store) CreateNode(ctx context.Context, n Node) (Node, error) {
	inboundIDs := DedupePositiveIDs(n.InboundIDs)
	now := nowRFC3339()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Node{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := verifyInboundsExistTx(ctx, tx, inboundIDs); err != nil {
		return Node{}, err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO nodes (name, protocol, mihomo_yaml_template, sort_order, enabled, auto_bind_new_users, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(n.Name), strings.ToLower(strings.TrimSpace(n.Protocol)),
		n.MihomoYAMLTemplate, n.SortOrder, boolToInt(n.Enabled), boolToInt(n.AutoBindNewUsers), now, now)
	if err != nil {
		return Node{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Node{}, err
	}
	for _, ibID := range inboundIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_inbounds (node_id, inbound_id) VALUES (?, ?)`, id, ibID); err != nil {
			return Node{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Node{}, err
	}
	return s.GetNode(ctx, id)
}

func listBoundUsersForNodeTx(ctx context.Context, tx *sql.Tx, nodeID int64) ([]User, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT u.id, u.email, u.role, u.enabled
		FROM user_nodes un
		JOIN users u ON u.id = un.user_id
		WHERE un.node_id = ?
		ORDER BY u.id ASC
	`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		var u User
		var en int
		if err := rows.Scan(&u.ID, &u.Email, &u.Role, &en); err != nil {
			return nil, err
		}
		u.Enabled = en != 0
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateNode(ctx context.Context, n Node, isProtected func(User) bool) (Node, error) {
	inboundIDs := DedupePositiveIDs(n.InboundIDs)
	now := nowRFC3339()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Node{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := verifyInboundsExistTx(ctx, tx, inboundIDs); err != nil {
		return Node{}, err
	}

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, n.ID).Scan(&exists); err != nil {
		return Node{}, err
	}
	if exists == 0 {
		return Node{}, ErrNotFound
	}

	if isProtected != nil {
		boundUsers, err := listBoundUsersForNodeTx(ctx, tx, n.ID)
		if err != nil {
			return Node{}, err
		}
		if slices.ContainsFunc(boundUsers, isProtected) {
			return Node{}, ErrProtectedTarget
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE nodes
		SET name = ?, protocol = ?, mihomo_yaml_template = ?, sort_order = ?, enabled = ?, auto_bind_new_users = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(n.Name), strings.ToLower(strings.TrimSpace(n.Protocol)),
		n.MihomoYAMLTemplate, n.SortOrder, boolToInt(n.Enabled), boolToInt(n.AutoBindNewUsers), now, n.ID); err != nil {
		return Node{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM node_inbounds WHERE node_id = ?`, n.ID); err != nil {
		return Node{}, err
	}
	for _, ibID := range inboundIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_inbounds (node_id, inbound_id) VALUES (?, ?)`, n.ID, ibID); err != nil {
			return Node{}, err
		}
	}

	// If this node is active and usable, clear any overlapping grace entries for users bound to it.
	activeIBs, err := activeInboundSetForNodeTx(ctx, tx, n.ID)
	if err != nil {
		return Node{}, err
	}
	if len(activeIBs) > 0 {
		for ibID := range activeIBs {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM user_inbound_grace
				WHERE inbound_id = ?
				  AND user_id IN (SELECT user_id FROM user_nodes WHERE node_id = ?)
			`, ibID, n.ID); err != nil {
				return Node{}, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return Node{}, err
	}
	return s.GetNode(ctx, n.ID)
}

// DeleteNode atomically checks protection against bound users, captures all bound user IDs,
// and deletes the node template (cascading user_nodes and node_inbounds).
func (s *Store) DeleteNode(ctx context.Context, id int64, isProtected func(User) bool) ([]int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, id).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, ErrNotFound
	}

	boundUsers, err := listBoundUsersForNodeTx(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	boundIDs := make([]int64, 0, len(boundUsers))
	for _, u := range boundUsers {
		if isProtected != nil && isProtected(u) {
			return nil, ErrProtectedTarget
		}
		boundIDs = append(boundIDs, u.ID)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return boundIDs, nil
}

// --- User <-> Node Template Bindings ---

func (s *Store) ListUserNodeIDs(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT node_id FROM user_nodes WHERE user_id = ? ORDER BY node_id ASC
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

func (s *Store) listAllUserNodeIDs(ctx context.Context) (map[int64][]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT user_id, node_id FROM user_nodes ORDER BY user_id ASC, node_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[int64][]int64)
	for rows.Next() {
		var uid, nid int64
		if err := rows.Scan(&uid, &nid); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], nid)
	}
	return out, rows.Err()
}

func (s *Store) ListBoundUserIDsForNode(ctx context.Context, nodeID int64) ([]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT user_id FROM user_nodes WHERE node_id = ? ORDER BY user_id ASC
	`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []int64{}
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// AutoBindNewUserNodes binds a newly provisioned user to all enabled node templates with auto_bind_new_users = 1.
func (s *Store) AutoBindNewUserNodes(ctx context.Context, userID int64) ([]int64, error) {
	now := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO user_nodes (user_id, node_id, created_at)
		SELECT ?, n.id, ?
		FROM nodes n
		WHERE n.enabled = 1
		  AND n.auto_bind_new_users = 1
	`, userID, now); err != nil {
		return nil, err
	}

	ids, err := func() ([]int64, error) {
		rows, err := tx.QueryContext(ctx, `
			SELECT node_id FROM user_nodes WHERE user_id = ? ORDER BY node_id ASC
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

// SetUserNodes atomically replaces userID's bound node templates, automatically deduplicating
// dependent inbounds across remaining bound templates. Any inbound lost by unbinding is either
// revoked immediately or scheduled into user_inbound_grace until now+delay, while shared inbounds
// still required by other bound usable templates remain untouched.
func (s *Store) SetUserNodes(ctx context.Context, userID int64, nodeIDs []int64, revokeMode string, delay time.Duration, now time.Time, isProtected func(User) bool) (UserNodesUpdateResult, error) {
	ids := DedupePositiveIDs(nodeIDs)
	nowStr := now.UTC().Format(time.RFC3339)
	if revokeMode != RevokeModeDelayed {
		revokeMode = RevokeModeImmediate
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UserNodesUpdateResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		targetUser     User
		userEnabledInt int
	)
	if err := tx.QueryRowContext(ctx, `SELECT id, email, role, enabled FROM users WHERE id = ?`, userID).
		Scan(&targetUser.ID, &targetUser.Email, &targetUser.Role, &userEnabledInt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UserNodesUpdateResult{}, ErrNotFound
		}
		return UserNodesUpdateResult{}, err
	}
	userEnabled := userEnabledInt != 0
	targetUser.Enabled = userEnabled
	if isProtected != nil && isProtected(targetUser) {
		return UserNodesUpdateResult{}, ErrProtectedTarget
	}

	if err := verifyNodesExistTx(ctx, tx, ids); err != nil {
		return UserNodesUpdateResult{}, err
	}

	// Disabled users are never registered in Xray: update user_nodes and clear any residual grace rows
	// without misreporting active inbound additions/revocations or triggering useless Xray syncs.
	if !userEnabled {
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ?`, userID); err != nil {
			return UserNodesUpdateResult{}, err
		}
		for _, nid := range ids {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)
			`, userID, nid, nowStr); err != nil {
				return UserNodesUpdateResult{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE user_id = ?`, userID); err != nil {
			return UserNodesUpdateResult{}, err
		}
		if err := tx.Commit(); err != nil {
			return UserNodesUpdateResult{}, err
		}
		accessible, err := s.ListAccessibleNodesForUser(ctx, userID)
		if err != nil {
			return UserNodesUpdateResult{}, err
		}
		return UserNodesUpdateResult{
			NodeIDs:              ids,
			AccessibleNodeCount:  len(accessible),
			PendingGraceInbounds: []UserInboundGrace{},
			AddedInboundIDs:      []int64{},
			RevokedInboundIDs:    []int64{},
			DelayedInboundIDs:    []int64{},
			KeptSharedInboundIDs: []int64{},
		}, nil
	}

	// Collect previously bound node IDs so we can compute which inbounds belonged to removed templates.
	oldNodeIDs, err := func() ([]int64, error) {
		rows, err := tx.QueryContext(ctx, `SELECT node_id FROM user_nodes WHERE user_id = ?`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []int64
		for rows.Next() {
			var nid int64
			if err := rows.Scan(&nid); err != nil {
				return nil, err
			}
			out = append(out, nid)
		}
		return out, rows.Err()
	}()
	if err != nil {
		return UserNodesUpdateResult{}, err
	}

	newNodeSet := make(map[int64]struct{}, len(ids))
	for _, nid := range ids {
		newNodeSet[nid] = struct{}{}
	}

	oldActive, err := activeInboundSetForUserTx(ctx, tx, userID)
	if err != nil {
		return UserNodesUpdateResult{}, err
	}

	removedNodeInbounds := make(map[int64]struct{})
	for _, oldNID := range oldNodeIDs {
		if _, kept := newNodeSet[oldNID]; kept {
			continue
		}
		ibs, err := activeInboundSetForNodeTx(ctx, tx, oldNID)
		if err != nil {
			return UserNodesUpdateResult{}, err
		}
		for ibID := range ibs {
			removedNodeInbounds[ibID] = struct{}{}
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ?`, userID); err != nil {
		return UserNodesUpdateResult{}, err
	}
	for _, nid := range ids {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)
		`, userID, nid, nowStr); err != nil {
			return UserNodesUpdateResult{}, err
		}
	}

	newActive, err := activeInboundSetForUserTx(ctx, tx, userID)
	if err != nil {
		return UserNodesUpdateResult{}, err
	}

	// Re-binding any template covering an inbound cancels any pending delayed disconnect for it.
	if err := clearGraceForUserInboundsTx(ctx, tx, userID, newActive); err != nil {
		return UserNodesUpdateResult{}, err
	}

	addedSet := make(map[int64]struct{})
	for ibID := range newActive {
		if _, had := oldActive[ibID]; !had {
			addedSet[ibID] = struct{}{}
		}
	}

	keptSharedSet := make(map[int64]struct{})
	for ibID := range removedNodeInbounds {
		if _, stillNeeded := newActive[ibID]; stillNeeded {
			keptSharedSet[ibID] = struct{}{}
		}
	}

	revokedSet := make(map[int64]struct{})
	delayedSet := make(map[int64]struct{})
	expiresStr := now.UTC().Add(delay).Format(time.RFC3339)

	for ibID := range oldActive {
		if _, stillNeeded := newActive[ibID]; stillNeeded {
			continue
		}
		if revokeMode == RevokeModeDelayed && delay > 0 && userEnabled {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO user_inbound_grace (user_id, inbound_id, expires_at, created_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT(user_id, inbound_id) DO UPDATE SET
					expires_at = excluded.expires_at,
					created_at = excluded.created_at
			`, userID, ibID, expiresStr, nowStr); err != nil {
				return UserNodesUpdateResult{}, err
			}
			delayedSet[ibID] = struct{}{}
		} else {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM user_inbound_grace WHERE user_id = ? AND inbound_id = ?
			`, userID, ibID); err != nil {
				return UserNodesUpdateResult{}, err
			}
			revokedSet[ibID] = struct{}{}
		}
	}

	if err := tx.Commit(); err != nil {
		return UserNodesUpdateResult{}, err
	}

	accessible, err := s.ListAccessibleNodesForUser(ctx, userID)
	if err != nil {
		return UserNodesUpdateResult{}, err
	}
	pendingGrace, err := s.ListPendingUserInboundGrace(ctx, userID, now)
	if err != nil {
		return UserNodesUpdateResult{}, err
	}

	return UserNodesUpdateResult{
		NodeIDs:              ids,
		AccessibleNodeCount:  len(accessible),
		PendingGraceInbounds: pendingGrace,
		AddedInboundIDs:      sortedMapKeys(addedSet),
		RevokedInboundIDs:    sortedMapKeys(revokedSet),
		DelayedInboundIDs:    sortedMapKeys(delayedSet),
		KeptSharedInboundIDs: sortedMapKeys(keptSharedSet),
	}, nil
}

// BindAllEnabledUsersToNode binds every currently enabled non-protected user to nodeID (idempotent)
// and cancels any pending grace entries for inbounds covered by that active node for those users.
func (s *Store) BindAllEnabledUsersToNode(ctx context.Context, nodeID int64, isProtected func(User) bool) (int, []int64, error) {
	now := nowRFC3339()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, nodeID).Scan(&exists); err != nil {
		return 0, nil, err
	}
	if exists == 0 {
		return 0, nil, ErrNotFound
	}

	candidates, err := func() ([]User, error) {
		rows, err := tx.QueryContext(ctx, `
			SELECT u.id, u.email, u.role, u.enabled
			FROM users u
			WHERE u.enabled = 1
			  AND NOT EXISTS (SELECT 1 FROM user_nodes un WHERE un.user_id = u.id AND un.node_id = ?)
			ORDER BY u.id ASC
		`, nodeID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []User
		for rows.Next() {
			var u User
			var en int
			if err := rows.Scan(&u.ID, &u.Email, &u.Role, &en); err != nil {
				return nil, err
			}
			u.Enabled = en != 0
			out = append(out, u)
		}
		return out, rows.Err()
	}()
	if err != nil {
		return 0, nil, err
	}

	newUserIDs := make([]int64, 0, len(candidates))
	for _, u := range candidates {
		if isProtected != nil && isProtected(u) {
			continue
		}
		res, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO user_nodes (user_id, node_id, created_at) VALUES (?, ?, ?)
		`, u.ID, nodeID, now)
		if err != nil {
			return 0, nil, err
		}
		if aff, _ := res.RowsAffected(); aff > 0 {
			newUserIDs = append(newUserIDs, u.ID)
		}
	}

	if len(newUserIDs) > 0 {
		activeIBs, err := activeInboundSetForNodeTx(ctx, tx, nodeID)
		if err != nil {
			return 0, nil, err
		}
		for _, uid := range newUserIDs {
			if err := clearGraceForUserInboundsTx(ctx, tx, uid, activeIBs); err != nil {
				return 0, nil, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	return len(newUserIDs), newUserIDs, nil
}

// UnbindUsersFromNode atomically verifies RBAC protection, removes nodeID from either all bound
// users (unbindAll=true) or the specified subset userIDs, protects shared inbounds still used by
// each user's other bound usable node templates, and applies immediate or delayed revocation to
// exclusively-lost inbounds.
func (s *Store) UnbindUsersFromNode(ctx context.Context, nodeID int64, userIDs []int64, unbindAll bool, revokeMode string, delay time.Duration, now time.Time, isProtected func(User) bool) (BatchNodeUnbindResult, error) {
	if revokeMode != RevokeModeDelayed {
		revokeMode = RevokeModeImmediate
	}
	nowStr := now.UTC().Format(time.RFC3339)
	expiresStr := now.UTC().Add(delay).Format(time.RFC3339)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return BatchNodeUnbindResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, nodeID).Scan(&exists); err != nil {
		return BatchNodeUnbindResult{}, err
	}
	if exists == 0 {
		return BatchNodeUnbindResult{}, ErrNotFound
	}

	nodeActiveIBs, err := activeInboundSetForNodeTx(ctx, tx, nodeID)
	if err != nil {
		return BatchNodeUnbindResult{}, err
	}

	wantedSet := make(map[int64]struct{})
	if !unbindAll {
		for _, uid := range DedupePositiveIDs(userIDs) {
			wantedSet[uid] = struct{}{}
		}
		if len(wantedSet) == 0 {
			return BatchNodeUnbindResult{AffectedUserIDs: []int64{}}, nil
		}
	}

	boundUsers, err := listBoundUsersForNodeTx(ctx, tx, nodeID)
	if err != nil {
		return BatchNodeUnbindResult{}, err
	}

	targets := make([]User, 0, len(boundUsers))
	for _, u := range boundUsers {
		if !unbindAll {
			if _, ok := wantedSet[u.ID]; !ok {
				continue
			}
		}
		if isProtected != nil && isProtected(u) {
			return BatchNodeUnbindResult{}, ErrProtectedTarget
		}
		targets = append(targets, u)
	}

	result := BatchNodeUnbindResult{
		AffectedUserIDs: make([]int64, 0, len(targets)),
	}

	for _, tu := range targets {
		if !tu.Enabled {
			res, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ? AND node_id = ?`, tu.ID, nodeID)
			if err != nil {
				return BatchNodeUnbindResult{}, err
			}
			aff, _ := res.RowsAffected()
			if aff == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_inbound_grace WHERE user_id = ?`, tu.ID); err != nil {
				return BatchNodeUnbindResult{}, err
			}
			result.RemovedBindings += int(aff)
			result.AffectedUserIDs = append(result.AffectedUserIDs, tu.ID)
			continue
		}

		oldActive, err := activeInboundSetForUserTx(ctx, tx, tu.ID)
		if err != nil {
			return BatchNodeUnbindResult{}, err
		}

		res, err := tx.ExecContext(ctx, `DELETE FROM user_nodes WHERE user_id = ? AND node_id = ?`, tu.ID, nodeID)
		if err != nil {
			return BatchNodeUnbindResult{}, err
		}
		aff, _ := res.RowsAffected()
		if aff == 0 {
			continue
		}
		result.RemovedBindings += int(aff)
		result.AffectedUserIDs = append(result.AffectedUserIDs, tu.ID)

		newActive, err := activeInboundSetForUserTx(ctx, tx, tu.ID)
		if err != nil {
			return BatchNodeUnbindResult{}, err
		}

		for ibID := range nodeActiveIBs {
			if _, stillNeeded := newActive[ibID]; stillNeeded {
				result.KeptSharedCount++
			}
		}

		for ibID := range oldActive {
			if _, stillNeeded := newActive[ibID]; stillNeeded {
				continue
			}
			if revokeMode == RevokeModeDelayed && delay > 0 {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO user_inbound_grace (user_id, inbound_id, expires_at, created_at)
					VALUES (?, ?, ?, ?)
					ON CONFLICT(user_id, inbound_id) DO UPDATE SET
						expires_at = excluded.expires_at,
						created_at = excluded.created_at
				`, tu.ID, ibID, expiresStr, nowStr); err != nil {
					return BatchNodeUnbindResult{}, err
				}
				result.DelayedInboundCount++
			} else {
				if _, err := tx.ExecContext(ctx, `
					DELETE FROM user_inbound_grace WHERE user_id = ? AND inbound_id = ?
				`, tu.ID, ibID); err != nil {
					return BatchNodeUnbindResult{}, err
				}
				result.RevokedInboundCount++
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return BatchNodeUnbindResult{}, err
	}
	return result, nil
}
