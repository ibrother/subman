package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const loginTouchInterval = 5 * time.Minute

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
	u, err := scanUser(s.readDB.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	u, err := scanUser(s.readDB.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE email = ?`, strings.ToLower(strings.TrimSpace(email))))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserBySubToken(ctx context.Context, token string) (User, error) {
	u, err := scanUser(s.readDB.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE sub_token = ?`, token))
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
	rows, err := s.readDB.QueryContext(ctx, q)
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
	return s.GetOrProvisionUserWith(ctx, email, isSeedAdmin, func() (string, string, error) {
		return newUUID, newToken, nil
	})
}

// GetOrProvisionUserWith is identical to GetOrProvisionUser except credential generation
// is invoked lazily only when a brand-new user is actually being provisioned.
func (s *Store) GetOrProvisionUserWith(ctx context.Context, email string, isSeedAdmin bool, genCreds func() (uuid, subToken string, err error)) (User, bool, error) {
	norm := strings.ToLower(strings.TrimSpace(email))
	now := nowRFC3339()

	u, err := s.GetUserByEmail(ctx, norm)
	if err == nil {
		// Enforce seed admin role + enabled state; for regular users NEVER overwrite role
		// or enabled during a login touch so concurrent admin disable/demote cannot be reverted.
		needsTouch := u.LastLoginAt == nil || time.Since(*u.LastLoginAt) >= loginTouchInterval
		if isSeedAdmin {
			if u.Role == "admin" && u.Enabled && !needsTouch {
				return u, false, nil
			}
			if _, err := s.db.ExecContext(ctx, `
				UPDATE users SET role = 'admin', enabled = 1, last_login_at = ?, updated_at = ?
				WHERE id = ?
			`, now, now, u.ID); err != nil {
				return User{}, false, err
			}
			u, err = s.GetUserByID(ctx, u.ID)
			return u, false, err
		}
		if !u.Enabled || !needsTouch {
			return u, false, nil
		}
		if _, err := s.db.ExecContext(ctx, `
			UPDATE users SET last_login_at = ?, updated_at = ?
			WHERE id = ?
		`, now, now, u.ID); err != nil {
			return User{}, false, err
		}
		u, err = s.GetUserByID(ctx, u.ID)
		return u, false, err
	}
	if !errors.Is(err, ErrNotFound) {
		return User{}, false, err
	}

	newUUID, newToken, err := genCreds()
	if err != nil {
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

func (s *Store) UpdateUserUUIDWithCooldown(ctx context.Context, userID int64, newUUID string, cooldown time.Duration) (User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var resetAtRaw sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT uuid_reset_at FROM users WHERE id = ?`, userID).Scan(&resetAtRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	if cooldown > 0 {
		if lastReset := parseTimePtr(resetAtRaw); lastReset != nil {
			if rem := cooldown - time.Since(*lastReset); rem > 0 {
				return User{}, &CooldownError{Remaining: rem}
			}
		}
	}

	now := nowRFC3339()
	res, err := tx.ExecContext(ctx, `
		UPDATE users SET xray_uuid = ?, uuid_reset_at = ?, updated_at = ? WHERE id = ?
	`, newUUID, now, now, userID)
	if err != nil {
		return User{}, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return User{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return s.GetUserByID(ctx, userID)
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

func (s *Store) listEligibleNodeInboundReqs(ctx context.Context) ([][]int64, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT n.id, ni.inbound_id, CASE WHEN sv.enabled = 1 AND si.enabled = 1 THEN 1 ELSE 0 END AS ib_active
		FROM nodes n
		JOIN node_inbounds ni ON ni.node_id = n.id
		JOIN server_inbounds si ON si.id = ni.inbound_id
		JOIN servers sv ON sv.id = si.server_id
		WHERE n.enabled = 1
		ORDER BY n.id ASC, ni.inbound_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type nodeReq struct {
		ids     []int64
		blocked bool
	}
	byNode := make(map[int64]*nodeReq)
	for rows.Next() {
		var nodeID, ibID int64
		var active int
		if err := rows.Scan(&nodeID, &ibID, &active); err != nil {
			return nil, err
		}
		nr := byNode[nodeID]
		if nr == nil {
			nr = &nodeReq{}
			byNode[nodeID] = nr
		}
		if active == 0 {
			nr.blocked = true
		} else {
			nr.ids = append(nr.ids, ibID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([][]int64, 0, len(byNode))
	for _, nr := range byNode {
		if !nr.blocked && len(nr.ids) > 0 {
			out = append(out, nr.ids)
		}
	}
	return out, nil
}

func (s *Store) ListUsersAdminView(ctx context.Context, monthPrefix string, tzOffsetMinutes int) ([]UserAdminView, error) {
	offsetMod := sqliteOffsetModifier(tzOffsetMinutes)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT
			u.id, u.email, u.role, u.enabled, u.xray_uuid, u.uuid_reset_at,
			u.created_at, u.updated_at, u.last_login_at,
			COALESCE(pk.cnt, 0) AS pk_count,
			COALESCE(th.tot_up, 0) + COALESCE(ta.arch_up, 0) AS tot_up,
			COALESCE(th.tot_down, 0) + COALESCE(ta.arch_down, 0) AS tot_down,
			COALESCE(th.mon_up, 0) AS mon_up,
			COALESCE(th.mon_down, 0) AS mon_down
		FROM users u
		LEFT JOIN (
			SELECT user_id, COUNT(1) AS cnt
			FROM user_public_keys
			GROUP BY user_id
		) pk ON pk.user_id = u.id
		LEFT JOIN (
			SELECT
				user_id,
				SUM(uplink_bytes) AS tot_up,
				SUM(downlink_bytes) AS tot_down,
				SUM(CASE WHEN local_date LIKE ? THEN uplink_bytes ELSE 0 END) AS mon_up,
				SUM(CASE WHEN local_date LIKE ? THEN downlink_bytes ELSE 0 END) AS mon_down
			FROM (
				SELECT
					user_id,
					uplink_bytes,
					downlink_bytes,
					date(replace(hour_utc, 'T', ' ') || ':00:00', ?) AS local_date
				FROM user_traffic_hourly
			)
			GROUP BY user_id
		) th ON th.user_id = u.id
		LEFT JOIN (
			SELECT user_id, SUM(uplink_bytes) AS arch_up, SUM(downlink_bytes) AS arch_down
			FROM user_traffic_archive
			GROUP BY user_id
		) ta ON ta.user_id = u.id
		ORDER BY u.id ASC
	`, monthPrefix+"%", monthPrefix+"%", offsetMod)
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
			&createdAt, &updatedAt, &lastLoginAt,
			&v.PublicKeyCount, &v.TotalUplink, &v.TotalDownlink, &v.MonthUplink, &v.MonthDownlink,
		); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.UUIDResetAt = parseTimePtr(uuidResetAt)
		v.CreatedAt = parseTime(createdAt)
		v.UpdatedAt = parseTime(updatedAt)
		v.LastLoginAt = parseTimePtr(lastLoginAt)
		v.InboundIDs = []int64{}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}

	ibMap, err := s.listAllUserInboundIDs(ctx)
	if err != nil {
		return nil, err
	}
	nodeReqs, err := s.listEligibleNodeInboundReqs(ctx)
	if err != nil {
		return nil, err
	}

	for i := range out {
		ids := ibMap[out[i].ID]
		if len(ids) > 0 {
			out[i].InboundIDs = ids
		}
		if len(ids) == 0 || len(nodeReqs) == 0 {
			continue
		}
		boundSet := make(map[int64]struct{}, len(ids))
		for _, id := range ids {
			boundSet[id] = struct{}{}
		}
		acc := 0
		for _, reqs := range nodeReqs {
			allBound := true
			for _, reqID := range reqs {
				if _, ok := boundSet[reqID]; !ok {
					allBound = false
					break
				}
			}
			if allBound {
				acc++
			}
		}
		out[i].AccessibleNodeCount = acc
	}
	return out, nil
}

// --- Public Keys ---

func (s *Store) ListUserPublicKeys(ctx context.Context, userID int64) ([]UserPublicKey, error) {
	rows, err := s.readDB.QueryContext(ctx, `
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return UserPublicKey{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM user_public_keys WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return UserPublicKey{}, err
	}
	if maxKeys > 0 && count >= maxKeys {
		return UserPublicKey{}, ErrKeyLimitReached
	}
	cleanLabel := strings.TrimSpace(label)
	cleanKey := strings.TrimSpace(pubKey)
	now := nowRFC3339()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO user_public_keys (user_id, label, public_key, created_at)
		VALUES (?, ?, ?, ?)
	`, userID, cleanLabel, cleanKey, now)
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
	if err := tx.Commit(); err != nil {
		return UserPublicKey{}, err
	}
	return UserPublicKey{
		ID:        id,
		UserID:    userID,
		Label:     cleanLabel,
		PublicKey: cleanKey,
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
