package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// --- Servers ---

type rowScanner interface {
	Scan(dest ...any) error
}

func serverSelectColumns(alias string) string {
	p := ""
	if alias != "" {
		p = alias + "."
	}
	return p + `id, ` + p + `name, ` + p + `mode, ` + p + `grpc_addr, ` + p + `enabled, ` +
		p + `agent_id, ` + p + `agent_state, ` + p + `enroll_expires_at, ` + p + `agent_version, ` + p + `agent_connected_at, ` +
		p + `last_seen_at, ` + p + `last_error, ` +
		p + `monthly_quota_bytes, ` + p + `traffic_multiplier, ` + p + `reset_cycle_type, ` +
		p + `reset_day, ` + p + `reset_anchor_date, ` + p + `reset_timezone, ` +
		p + `calibration_cycle_start, ` + p + `calibration_offset_bytes, ` + p + `calibrated_at, ` +
		p + `created_at, ` + p + `updated_at`
}

func scanServer(sc rowScanner) (Server, error) {
	var sv Server
	var enabled int
	var enrollExp, agentConnAt, lastSeen, calibratedAt sql.NullString
	var createdAt, updatedAt string
	if err := sc.Scan(
		&sv.ID, &sv.Name, &sv.Mode, &sv.GRPCAddr, &enabled,
		&sv.AgentID, &sv.AgentState, &enrollExp, &sv.AgentVersion, &agentConnAt,
		&lastSeen, &sv.LastError,
		&sv.MonthlyQuotaBytes, &sv.TrafficMultiplier, &sv.ResetCycleType,
		&sv.ResetDay, &sv.ResetAnchorDate, &sv.ResetTimezone,
		&sv.CalibrationCycleStart, &sv.CalibrationOffsetBytes, &calibratedAt,
		&createdAt, &updatedAt,
	); err != nil {
		return Server{}, err
	}
	if sv.Mode == "" {
		sv.Mode = ServerModeDirect
	}
	sv.Enabled = enabled != 0
	sv.EnrollExpiresAt = parseTimePtr(enrollExp)
	sv.AgentConnectedAt = parseTimePtr(agentConnAt)
	sv.LastSeenAt = parseTimePtr(lastSeen)
	sv.CalibratedAt = parseTimePtr(calibratedAt)
	sv.CreatedAt = parseTime(createdAt)
	sv.UpdatedAt = parseTime(updatedAt)
	if sv.TrafficMultiplier != 1 && sv.TrafficMultiplier != 2 {
		sv.TrafficMultiplier = 2
	}
	if sv.ResetCycleType == "" {
		sv.ResetCycleType = ResetCycleMonthlyDay
	}
	if sv.ResetDay < 1 || sv.ResetDay > 31 {
		sv.ResetDay = 1
	}
	if sv.ResetTimezone == "" {
		sv.ResetTimezone = "UTC"
	}
	return sv, nil
}

func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	//nolint:gosec // serverSelectColumns returns a static constant column list, no user input
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT `+serverSelectColumns("")+`
		FROM servers ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Server
	for rows.Next() {
		sv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *Store) GetServer(ctx context.Context, id int64) (Server, error) {
	sv, err := scanServer(s.readDB.QueryRowContext(ctx, `
		SELECT `+serverSelectColumns("")+`
		FROM servers WHERE id = ?
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sv, ErrNotFound
	}
	if err != nil {
		return sv, err
	}
	return sv, nil
}

func (s *Store) CreateServer(ctx context.Context, name, grpcAddr string, enabled bool) (Server, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO servers (name, grpc_addr, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
	`, strings.TrimSpace(name), strings.TrimSpace(grpcAddr), boolToInt(enabled), now, now)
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

func (s *Store) UpdateServer(ctx context.Context, id int64, name, grpcAddr string, enabled bool, isProtected func(User) bool) (Server, error) {
	now := nowRFC3339()
	trimmedGRPC := strings.TrimSpace(grpcAddr)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Server{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		curMode       string
		curGRPCAddr   string
		curEnabledInt int
	)
	if err := tx.QueryRowContext(ctx, `SELECT mode, grpc_addr, enabled FROM servers WHERE id = ?`, id).Scan(&curMode, &curGRPCAddr, &curEnabledInt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Server{}, ErrNotFound
		}
		return Server{}, err
	}
	if curMode == ServerModeAgent {
		// Agent servers do not use direct gRPC dialing; keep grpc_addr unchanged.
		trimmedGRPC = curGRPCAddr
	} else if isProtected != nil && curGRPCAddr != trimmedGRPC {
		return Server{}, ErrProtectedTarget
	}
	curEnabled := curEnabledInt != 0
	if isProtected != nil && curEnabled != enabled {
		protected, err := hasProtectedUserOnServerTx(ctx, tx, id, now, isProtected)
		if err != nil {
			return Server{}, err
		}
		if protected {
			return Server{}, ErrProtectedTarget
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE servers SET name = ?, grpc_addr = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(name), trimmedGRPC, boolToInt(enabled), now, id); err != nil {
		if isConstraintErr(err) {
			return Server{}, ErrDuplicate
		}
		return Server{}, err
	}
	if enabled {
		if err := pruneCoveredGraceTx(ctx, tx); err != nil {
			return Server{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM user_inbound_grace
			WHERE inbound_id IN (SELECT id FROM server_inbounds WHERE server_id = ?)
		`, id); err != nil {
			return Server{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Server{}, err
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
