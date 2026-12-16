package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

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

func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListUsersAdminView(ctx context.Context, monthPrefix string, tzOffsetMinutes int) ([]UserAdminView, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			u.id, u.email, u.role, u.enabled, u.xray_uuid, u.uuid_reset_at,
			u.sub_token, u.created_at, u.updated_at, u.last_login_at,
			COALESCE((SELECT COUNT(1) FROM user_public_keys k WHERE k.user_id = u.id), 0) AS pk_count,
			COALESCE((SELECT SUM(uplink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id), 0) + COALESCE((SELECT SUM(uplink_bytes) FROM user_traffic_archive a WHERE a.user_id = u.id), 0) AS tot_up,
			COALESCE((SELECT SUM(downlink_bytes) FROM user_traffic_hourly t WHERE t.user_id = u.id), 0) + COALESCE((SELECT SUM(downlink_bytes) FROM user_traffic_archive a WHERE a.user_id = u.id), 0) AS tot_down,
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
		v.InboundIDs = []int64{}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ibMap, err := s.ListAllUserInboundIDs(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if ids, ok := ibMap[out[i].ID]; ok {
			out[i].InboundIDs = ids
		}
		accNodes, err := s.ListAccessibleNodesForUser(ctx, out[i].ID)
		if err == nil {
			out[i].AccessibleNodeCount = len(accNodes)
		}
	}
	return out, nil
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
