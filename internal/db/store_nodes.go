package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// --- Nodes (Mihomo node YAML templates + required Inbound dependencies) ---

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

func (s *Store) ListNodes(ctx context.Context, enabledOnly bool) ([]Node, error) {
	q := `
		SELECT id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at
		FROM nodes
	`
	if enabledOnly {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY sort_order ASC, id ASC`

	rows, err := s.readDB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Node
	for rows.Next() {
		var n Node
		var enabled int
		var createdAt, updatedAt string
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder, &enabled, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		n.Enabled = enabled != 0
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

// ListAccessibleNodesForUser returns enabled Mihomo node templates that have >= 1 bound inbound
// and for which EVERY dependent inbound is enabled, belongs to an enabled server, and is bound to userID (logical ALL).
func (s *Store) ListAccessibleNodesForUser(ctx context.Context, userID int64) ([]Node, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT n.id, n.name, n.protocol, n.mihomo_yaml_template, n.sort_order, n.enabled, n.created_at, n.updated_at
		FROM nodes n
		WHERE n.enabled = 1
		  AND EXISTS (SELECT 1 FROM node_inbounds ni WHERE ni.node_id = n.id)
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni
		    JOIN server_inbounds si ON si.id = ni.inbound_id
		    JOIN servers sv ON sv.id = si.server_id
		    LEFT JOIN user_inbounds ui ON ui.inbound_id = si.id AND ui.user_id = ?
		    WHERE ni.node_id = n.id
		      AND (sv.enabled = 0 OR si.enabled = 0 OR ui.user_id IS NULL)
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
		var enabled int
		var createdAt, updatedAt string
		if err := rows.Scan(
			&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder, &enabled, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		n.Enabled = enabled != 0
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
	var enabled int
	var createdAt, updatedAt string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at
		FROM nodes
		WHERE id = ?
	`, id).Scan(
		&n.ID, &n.Name, &n.Protocol, &n.MihomoYAMLTemplate, &n.SortOrder, &enabled, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return n, ErrNotFound
	}
	if err != nil {
		return n, err
	}
	n.Enabled = enabled != 0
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
		INSERT INTO nodes (name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, strings.TrimSpace(n.Name), strings.ToLower(strings.TrimSpace(n.Protocol)),
		n.MihomoYAMLTemplate, n.SortOrder, boolToInt(n.Enabled), now, now)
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

func (s *Store) UpdateNode(ctx context.Context, n Node) (Node, error) {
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
		UPDATE nodes
		SET name = ?, protocol = ?, mihomo_yaml_template = ?, sort_order = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(n.Name), strings.ToLower(strings.TrimSpace(n.Protocol)),
		n.MihomoYAMLTemplate, n.SortOrder, boolToInt(n.Enabled), now, n.ID)
	if err != nil {
		return Node{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return Node{}, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM node_inbounds WHERE node_id = ?`, n.ID); err != nil {
		return Node{}, err
	}
	for _, ibID := range inboundIDs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_inbounds (node_id, inbound_id) VALUES (?, ?)`, n.ID, ibID); err != nil {
			return Node{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Node{}, err
	}
	return s.GetNode(ctx, n.ID)
}

func (s *Store) DeleteNode(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrNotFound
	}
	return nil
}
