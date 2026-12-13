package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotFound  = errors.New("record not found")
	ErrDuplicate = errors.New("duplicate record")
)

func isConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed")
}

// --- Servers ---

func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, grpc_addr, enabled, last_seen_at, last_error, created_at, updated_at
		FROM servers ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Server
	for rows.Next() {
		var sv Server
		var enabled int
		var lastSeen sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(&sv.ID, &sv.Name, &sv.GRPCAddr, &enabled, &lastSeen, &sv.LastError, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		sv.Enabled = enabled != 0
		sv.LastSeenAt = parseTimePtr(lastSeen)
		sv.CreatedAt = parseTime(createdAt)
		sv.UpdatedAt = parseTime(updatedAt)
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *Store) GetServer(ctx context.Context, id int64) (Server, error) {
	var sv Server
	var enabled int
	var lastSeen sql.NullString
	var createdAt, updatedAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, grpc_addr, enabled, last_seen_at, last_error, created_at, updated_at
		FROM servers WHERE id = ?
	`, id).Scan(&sv.ID, &sv.Name, &sv.GRPCAddr, &enabled, &lastSeen, &sv.LastError, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return sv, ErrNotFound
	}
	if err != nil {
		return sv, err
	}
	sv.Enabled = enabled != 0
	sv.LastSeenAt = parseTimePtr(lastSeen)
	sv.CreatedAt = parseTime(createdAt)
	sv.UpdatedAt = parseTime(updatedAt)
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

func (s *Store) UpdateServer(ctx context.Context, id int64, name, grpcAddr string, enabled bool) (Server, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE servers SET name = ?, grpc_addr = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(name), strings.TrimSpace(grpcAddr), boolToInt(enabled), now, id)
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

// --- Nodes (pure Mihomo node YAML templates) ---

func (s *Store) ListNodes(ctx context.Context, enabledOnly bool) ([]Node, error) {
	q := `
		SELECT id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at
		FROM nodes
	`
	if enabledOnly {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY sort_order ASC, id ASC`

	rows, err := s.db.QueryContext(ctx, q)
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
		n.CreatedAt = parseTime(createdAt)
		n.UpdatedAt = parseTime(updatedAt)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNode(ctx context.Context, id int64) (Node, error) {
	var n Node
	var enabled int
	var createdAt, updatedAt string
	err := s.db.QueryRowContext(ctx, `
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
	n.CreatedAt = parseTime(createdAt)
	n.UpdatedAt = parseTime(updatedAt)
	return n, nil
}

func (s *Store) CreateNode(ctx context.Context, n Node) (Node, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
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
	return s.GetNode(ctx, id)
}

func (s *Store) UpdateNode(ctx context.Context, n Node) (Node, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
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

// --- Optional explicit Inbound flow overrides ---

func (s *Store) ListInboundSettingsByServer(ctx context.Context, serverID int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT inbound_tag, flow FROM inbound_settings WHERE server_id = ?
	`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var tag, flow string
		if err := rows.Scan(&tag, &flow); err != nil {
			return nil, err
		}
		out[tag] = flow
	}
	return out, rows.Err()
}

func (s *Store) UpsertInboundFlow(ctx context.Context, serverID int64, inboundTag, flow string) error {
	now := nowRFC3339()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO inbound_settings (server_id, inbound_tag, flow, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(server_id, inbound_tag) DO UPDATE SET
			flow = excluded.flow,
			updated_at = excluded.updated_at
	`, serverID, strings.TrimSpace(inboundTag), strings.TrimSpace(flow), now)
	return err
}

// --- Users ---

func scanUser(scanner interface{ Scan(...any) error }) (User, error) {
	var u User
	var enabled int
	var uuidResetAt, lastLoginAt sql.NullString
	var createdAt, updatedAt string
	err := scanner.Scan(
		&u.ID, &u.Email, &u.Role, &enabled, &u.XrayUUID, &uuidResetAt,
		&u.SubToken, &createdAt, &updatedAt, &lastLoginAt,
	)
	if err != nil {
		return u, err
	}
	u.Enabled = enabled != 0
	u.UUIDResetAt = parseTimePtr(uuidResetAt)
	u.CreatedAt = parseTime(createdAt)
	u.UpdatedAt = parseTime(updatedAt)
	u.LastLoginAt = parseTimePtr(lastLoginAt)
	return u, nil
}

const userSelectCols = `id, email, role, enabled, xray_uuid, uuid_reset_at, sub_token, created_at, updated_at, last_login_at`

func (s *Store) GetUserByID(ctx context.Context, id int64) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE email = ?`, strings.ToLower(strings.TrimSpace(email))))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserBySubToken(ctx context.Context, token string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE sub_token = ?`, token))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context, enabledOnly bool) ([]User, error) {
	q := `SELECT ` + userSelectCols + ` FROM users`
	if enabledOnly {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY id ASC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetOrProvisionUser implements JIT provisioning with seed-admin promotion.
// Returns (user, created, error).
func (s *Store) GetOrProvisionUser(ctx context.Context, email string, isSeedAdmin bool, newUUID, newToken string) (User, bool, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	now := nowRFC3339()

	u, err := s.GetUserByEmail(ctx, norm)
	if err == nil {
		// Enforce seed admin role + enabled state; update last_login_at.
		role := u.Role
		enabled := u.Enabled
		if isSeedAdmin {
			role = "admin"
			enabled = true
		}
		if _, err := s.db.ExecContext(ctx, `
			UPDATE users SET role = ?, enabled = ?, last_login_at = ?, updated_at = ?
			WHERE id = ?
		`, role, boolToInt(enabled), now, now, u.ID); err != nil {
			return User{}, false, err
		}
		u, err = s.GetUserByID(ctx, u.ID)
		return u, false, err
	}
	if !errors.Is(err, ErrNotFound) {
		return User{}, false, err
	}

	role := "user"
	if isSeedAdmin {
		role = "admin"
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO users (email, role, enabled, xray_uuid, sub_token, created_at, updated_at, last_login_at)
		VALUES (?, ?, 1, ?, ?, ?, ?, ?)
	`, norm, role, newUUID, newToken, now, now, now)
	if err != nil {
		if isConstraintErr(err) {
			// Concurrent first-login race: re-fetch.
			existing, getErr := s.GetUserByEmail(ctx, norm)
			if getErr == nil {
				return existing, false, nil
			}
		}
		return User{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, false, err
	}
	u, err = s.GetUserByID(ctx, id)
	return u, true, err
}

func (s *Store) UpdateUserUUID(ctx context.Context, userID int64, newUUID string, recordCooldown bool) (User, error) {
	now := nowRFC3339()
	var res sql.Result
	var err error
	if recordCooldown {
		res, err = s.db.ExecContext(ctx, `
			UPDATE users SET xray_uuid = ?, uuid_reset_at = ?, updated_at = ? WHERE id = ?
		`, newUUID, now, now, userID)
	} else {
		res, err = s.db.ExecContext(ctx, `
			UPDATE users SET xray_uuid = ?, updated_at = ? WHERE id = ?
		`, newUUID, now, userID)
	}
	if err != nil {
		return User{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, userID)
}

func (s *Store) UpdateUserSubToken(ctx context.Context, userID int64, newToken string) (User, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET sub_token = ?, updated_at = ? WHERE id = ?
	`, newToken, now, userID)
	if err != nil {
		return User{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, userID)
}

func (s *Store) SetUserEnabled(ctx context.Context, userID int64, enabled bool) (User, error) {
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET enabled = ?, updated_at = ? WHERE id = ?
	`, boolToInt(enabled), now, userID)
	if err != nil {
		return User{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, userID)
}

func (s *Store) SetUserRole(ctx context.Context, userID int64, role string) (User, error) {
	if role != "user" && role != "admin" {
		return User{}, fmt.Errorf("invalid role %q", role)
	}
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		UPDATE users SET role = ?, updated_at = ? WHERE id = ?
	`, role, now, userID)
	if err != nil {
		return User{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return User{}, ErrNotFound
	}
	return s.GetUserByID(ctx, userID)
}

func (s *Store) ListUsersAdminView(ctx context.Context, monthPrefix string, tzOffsetMinutes int) ([]UserAdminView, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			u.id, u.email, u.role, u.enabled, u.xray_uuid, u.uuid_reset_at,
			u.sub_token, u.created_at, u.updated_at, u.last_login_at,
			COALESCE((SELECT COUNT(1) FROM user_public_keys k WHERE k.user_id = u.id), 0) AS pk_count,
			COALESCE((SELECT SUM(uplink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id), 0) AS tot_up,
			COALESCE((SELECT SUM(downlink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id), 0) AS tot_down,
			COALESCE((SELECT SUM(uplink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id AND date(replace(t.hour_utc, 'T', ' ') || ':00:00', ?) LIKE ?), 0) AS mon_up,
			COALESCE((SELECT SUM(downlink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id AND date(replace(t.hour_utc, 'T', ' ') || ':00:00', ?) LIKE ?), 0) AS mon_down
		FROM users u
		ORDER BY u.id ASC
	`, offsetMod, monthPrefix+"%", offsetMod, monthPrefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserAdminView
	for rows.Next() {
		var v UserAdminView
		var enabled int
		var uuidResetAt, lastLoginAt sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(
			&v.ID, &v.Email, &v.Role, &enabled, &v.XrayUUID, &uuidResetAt,
			&v.SubToken, &createdAt, &updatedAt, &lastLoginAt,
			&v.PublicKeyCount, &v.TotalUplink, &v.TotalDownlink, &v.MonthUplink, &v.MonthDownlink,
		); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.UUIDResetAt = parseTimePtr(uuidResetAt)
		v.CreatedAt = parseTime(createdAt)
		v.UpdatedAt = parseTime(updatedAt)
		v.LastLoginAt = parseTimePtr(lastLoginAt)
		// Never expose other users' sub_token in admin list view.
		v.SubToken = ""
		out = append(out, v)
	}
	return out, rows.Err()
}

// --- Public Keys ---

func (s *Store) ListUserPublicKeys(ctx context.Context, userID int64) ([]UserPublicKey, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, label, public_key, created_at
		FROM user_public_keys
		WHERE user_id = ?
		ORDER BY id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []UserPublicKey
	for rows.Next() {
		var k UserPublicKey
		var createdAt string
		if err := rows.Scan(&k.ID, &k.UserID, &k.Label, &k.PublicKey, &createdAt); err != nil {
			return nil, err
		}
		k.CreatedAt = parseTime(createdAt)
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) AddUserPublicKey(ctx context.Context, userID int64, label, pubKey string, maxKeys int) (UserPublicKey, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM user_public_keys WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return UserPublicKey{}, err
	}
	if maxKeys > 0 && count >= maxKeys {
		return UserPublicKey{}, fmt.Errorf("public key limit reached (%d)", maxKeys)
	}
	now := nowRFC3339()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO user_public_keys (user_id, label, public_key, created_at)
		VALUES (?, ?, ?, ?)
	`, userID, strings.TrimSpace(label), strings.TrimSpace(pubKey), now)
	if err != nil {
		if isConstraintErr(err) {
			return UserPublicKey{}, ErrDuplicate
		}
		return UserPublicKey{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return UserPublicKey{}, err
	}
	return UserPublicKey{
		ID:        id,
		UserID:    userID,
		Label:     strings.TrimSpace(label),
		PublicKey: strings.TrimSpace(pubKey),
		CreatedAt: parseTime(now),
	}, nil
}

func (s *Store) DeleteUserPublicKey(ctx context.Context, userID, keyID int64) error {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM user_public_keys WHERE id = ? AND user_id = ?
	`, keyID, userID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Traffic ---

// AddTrafficDeltas accumulates uplink/downlink byte deltas into both UTC hourly buckets
// (used for timezone-accurate rollups) and UTC daily buckets.
// bucketUTC accepts either "YYYY-MM-DDTHH" (hourly) or "YYYY-MM-DD" (treated as T00).
func (s *Store) AddTrafficDeltas(ctx context.Context, serverID int64, bucketUTC string, userDeltas map[int64][2]int64, inboundDeltas map[string][2]int64) error {
	if len(userDeltas) == 0 && len(inboundDeltas) == 0 {
		return nil
	}
	dateUTC, hourUTC := normalizeTrafficBucketUTC(bucketUTC)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := nowRFC3339()
	for uid, pair := range userDeltas {
		if pair[0] == 0 && pair[1] == 0 {
			continue
		}
		// Only record traffic for users that exist in our DB to avoid FK violations on stale Xray stats.
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM users WHERE id = ?`, uid).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_traffic_daily (date, user_id, server_id, uplink_bytes, downlink_bytes, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(date, user_id, server_id) DO UPDATE SET
				uplink_bytes = uplink_bytes + excluded.uplink_bytes,
				downlink_bytes = downlink_bytes + excluded.downlink_bytes,
				updated_at = excluded.updated_at
		`, dateUTC, uid, serverID, pair[0], pair[1], now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO user_traffic_hourly (hour_utc, user_id, server_id, uplink_bytes, downlink_bytes, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(hour_utc, user_id, server_id) DO UPDATE SET
				uplink_bytes = uplink_bytes + excluded.uplink_bytes,
				downlink_bytes = downlink_bytes + excluded.downlink_bytes,
				updated_at = excluded.updated_at
		`, hourUTC, uid, serverID, pair[0], pair[1], now); err != nil {
			return err
		}
	}

	for tag, pair := range inboundDeltas {
		if pair[0] == 0 && pair[1] == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO inbound_traffic_daily (date, server_id, inbound_tag, uplink_bytes, downlink_bytes, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(date, server_id, inbound_tag) DO UPDATE SET
				uplink_bytes = uplink_bytes + excluded.uplink_bytes,
				downlink_bytes = downlink_bytes + excluded.downlink_bytes,
				updated_at = excluded.updated_at
		`, dateUTC, serverID, tag, pair[0], pair[1], now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO inbound_traffic_hourly (hour_utc, server_id, inbound_tag, uplink_bytes, downlink_bytes, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(hour_utc, server_id, inbound_tag) DO UPDATE SET
				uplink_bytes = uplink_bytes + excluded.uplink_bytes,
				downlink_bytes = downlink_bytes + excluded.downlink_bytes,
				updated_at = excluded.updated_at
		`, hourUTC, serverID, tag, pair[0], pair[1], now); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) GetUserTrafficTotals(ctx context.Context, userID int64, today, monthPrefix string, tzOffsetMinutes int) (TrafficTotals, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	var t TrafficTotals
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN local_date = ? THEN uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date = ? THEN downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date LIKE ? THEN uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date LIKE ? THEN downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(uplink_bytes), 0),
			COALESCE(SUM(downlink_bytes), 0)
		FROM (
			SELECT
				date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date,
				uplink_bytes,
				downlink_bytes
			FROM user_traffic_hourly
			WHERE user_id = ?
		)
	`, today, today, monthPrefix+"%", monthPrefix+"%", offsetMod, userID).Scan(
		&t.TodayUplink, &t.TodayDownlink,
		&t.MonthUplink, &t.MonthDownlink,
		&t.TotalUplink, &t.TotalDownlink,
	)
	return t, err
}

func (s *Store) GetUserDailyTraffic(ctx context.Context, userID int64, sinceDate string, tzOffsetMinutes int) ([]DailyTrafficPoint, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT local_date, SUM(uplink_bytes), SUM(downlink_bytes)
		FROM (
			SELECT
				date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date,
				uplink_bytes,
				downlink_bytes
			FROM user_traffic_hourly
			WHERE user_id = ?
		)
		WHERE local_date >= ?
		GROUP BY local_date
		ORDER BY local_date ASC
	`, offsetMod, userID, sinceDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DailyTrafficPoint
	for rows.Next() {
		var p DailyTrafficPoint
		if err := rows.Scan(&p.Date, &p.UplinkBytes, &p.DownlinkBytes); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetGlobalTrafficTotals(ctx context.Context, today, monthPrefix string, tzOffsetMinutes int) (TrafficTotals, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	var t TrafficTotals
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN local_date = ? THEN uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date = ? THEN downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date LIKE ? THEN uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN local_date LIKE ? THEN downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(uplink_bytes), 0),
			COALESCE(SUM(downlink_bytes), 0)
		FROM (
			SELECT
				date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date,
				uplink_bytes,
				downlink_bytes
			FROM user_traffic_hourly
		)
	`, today, today, monthPrefix+"%", monthPrefix+"%", offsetMod).Scan(
		&t.TodayUplink, &t.TodayDownlink,
		&t.MonthUplink, &t.MonthDownlink,
		&t.TotalUplink, &t.TotalDownlink,
	)
	return t, err
}

func (s *Store) GetGlobalDailyTraffic(ctx context.Context, sinceDate string, tzOffsetMinutes int) ([]DailyTrafficPoint, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT local_date, SUM(uplink_bytes), SUM(downlink_bytes)
		FROM (
			SELECT
				date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date,
				uplink_bytes,
				downlink_bytes
			FROM user_traffic_hourly
		)
		WHERE local_date >= ?
		GROUP BY local_date
		ORDER BY local_date ASC
	`, offsetMod, sinceDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DailyTrafficPoint
	for rows.Next() {
		var p DailyTrafficPoint
		if err := rows.Scan(&p.Date, &p.UplinkBytes, &p.DownlinkBytes); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ListInboundTrafficSummary(ctx context.Context, today, monthPrefix string, tzOffsetMinutes int) ([]InboundTrafficSummary, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			t.server_id, sv.name, t.inbound_tag,
			COALESCE(SUM(CASE WHEN t.local_date = ? THEN t.uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN t.local_date = ? THEN t.downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN t.local_date LIKE ? THEN t.uplink_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN t.local_date LIKE ? THEN t.downlink_bytes ELSE 0 END), 0),
			COALESCE(SUM(t.uplink_bytes), 0),
			COALESCE(SUM(t.downlink_bytes), 0)
		FROM (
			SELECT
				server_id,
				inbound_tag,
				date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date,
				uplink_bytes,
				downlink_bytes
			FROM inbound_traffic_hourly
		) t
		JOIN servers sv ON sv.id = t.server_id
		GROUP BY t.server_id, sv.name, t.inbound_tag
		ORDER BY t.server_id ASC, t.inbound_tag ASC
	`, today, today, monthPrefix+"%", monthPrefix+"%", offsetMod)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []InboundTrafficSummary
	for rows.Next() {
		var item InboundTrafficSummary
		if err := rows.Scan(
			&item.ServerID, &item.ServerName, &item.InboundTag,
			&item.TodayUplink, &item.TodayDownlink,
			&item.MonthUplink, &item.MonthDownlink,
			&item.TotalUplink, &item.TotalDownlink,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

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
	rows, err := s.db.QueryContext(ctx, `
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

func CurrentHourUTC() string {
	return time.Now().UTC().Format("2006-01-02T15")
}

func TodayDateUTC() string {
	return time.Now().UTC().Format("2006-01-02")
}

func MonthPrefixUTC() string {
	return time.Now().UTC().Format("2006-01")
}

func DaysAgoUTC(days int) string {
	return time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
}

// ClampTZOffsetMinutes restricts a browser timezone offset (minutes east of UTC) to [-720, +840].
func ClampTZOffsetMinutes(offsetMinutes int) int {
	if offsetMinutes < -720 || offsetMinutes > 840 {
		return 0
	}
	return offsetMinutes
}

// DatesForTZOffset computes (today, monthPrefix, sinceDate) in the fixed timezone offset (minutes east of UTC).
func DatesForTZOffset(offsetMinutes, lookbackDays int) (today, monthPrefix, sinceDate string) {
	offsetMinutes = ClampTZOffsetMinutes(offsetMinutes)
	loc := time.FixedZone("", offsetMinutes*60)
	nowLocal := time.Now().UTC().In(loc)
	return nowLocal.Format("2006-01-02"),
		nowLocal.Format("2006-01"),
		nowLocal.AddDate(0, 0, -lookbackDays).Format("2006-01-02")
}

func sqliteOffsetModifier(offsetMinutes int) string {
	return fmt.Sprintf("%+d minutes", ClampTZOffsetMinutes(offsetMinutes))
}

func normalizeTrafficBucketUTC(bucket string) (dateUTC, hourUTC string) {
	s := strings.TrimSpace(bucket)
	if len(s) >= 13 && (s[10] == 'T' || s[10] == ' ') {
		return s[:10], s[:10] + "T" + s[11:13]
	}
	if len(s) >= 10 {
		return s[:10], s[:10] + "T00"
	}
	now := time.Now().UTC()
	return now.Format("2006-01-02"), now.Format("2006-01-02T15")
}
