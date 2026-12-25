package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	// Embed IANA timezone database so static binaries resolve billing timezones without OS tzdata.
	_ "time/tzdata"
)

const (
	ResetCycleMonthlyDay = "monthly_day"
	ResetCycleRolling30d = "rolling_30d"
	// MaxServerQuotaBytes caps per-server quota/calibration at 1 PB (1,000,000 decimal GB),
	// safely below both multi-server int64 summation limits and JS Number.MAX_SAFE_INTEGER.
	MaxServerQuotaBytes int64 = 1_000_000_000_000_000
)

type ServerQuotaConfig struct {
	MonthlyQuotaBytes int64
	TrafficMultiplier int
	ResetCycleType    string
	ResetDay          int
	ResetAnchorDate   string
	ResetTimezone     string
}

type ServerQuotaStatus struct {
	CycleStartAt         time.Time  `json:"cycle_start_at"`
	NextResetAt          time.Time  `json:"next_reset_at"`
	RawQuotaBytes        int64      `json:"raw_quota_bytes"`
	RawUsedBytes         int64      `json:"raw_used_bytes"`
	RawRemainingBytes    int64      `json:"raw_remaining_bytes"`
	UsableTotalBytes     int64      `json:"usable_total_bytes"`
	UsableUsedBytes      int64      `json:"usable_used_bytes"`
	UsableRemainingBytes int64      `json:"usable_remaining_bytes"`
	Exhausted            bool       `json:"exhausted"`
	Calibrated           bool       `json:"calibrated"`
	CalibratedAt         *time.Time `json:"calibrated_at,omitempty"`
}

type UserAvailableTraffic struct {
	RemainingBytes int64     `json:"remaining_bytes"`
	TotalBytes     int64     `json:"total_bytes"`
	NextResetAt    time.Time `json:"next_reset_at"`
}

// ValidateServerQuotaConfig normalizes and validates a server's monthly quota & reset cycle config.
func ValidateServerQuotaConfig(cfg ServerQuotaConfig) (ServerQuotaConfig, error) {
	if cfg.MonthlyQuotaBytes < 0 {
		return cfg, errors.New("月度流量配额不能为负数")
	}
	if cfg.MonthlyQuotaBytes > MaxServerQuotaBytes {
		return cfg, errors.New("月度流量配额超过允许上限（最大 1000000 GB）")
	}
	if cfg.TrafficMultiplier == 0 {
		cfg.TrafficMultiplier = 2
	}
	if cfg.TrafficMultiplier != 1 && cfg.TrafficMultiplier != 2 {
		return cfg, errors.New("计费倍率仅支持 1（单向）或 2（双向）")
	}
	cfg.ResetCycleType = strings.TrimSpace(cfg.ResetCycleType)
	if cfg.ResetCycleType == "" {
		cfg.ResetCycleType = ResetCycleMonthlyDay
	}
	if cfg.ResetCycleType != ResetCycleMonthlyDay && cfg.ResetCycleType != ResetCycleRolling30d {
		return cfg, errors.New("重置周期类型仅支持按月账单日或固定 30 天")
	}
	if cfg.ResetDay == 0 {
		cfg.ResetDay = 1
	}
	if cfg.ResetDay < 1 || cfg.ResetDay > 31 {
		return cfg, errors.New("账单重置日必须在 1 到 31 之间")
	}
	cfg.ResetAnchorDate = strings.TrimSpace(cfg.ResetAnchorDate)
	if cfg.ResetCycleType == ResetCycleRolling30d {
		if cfg.ResetAnchorDate == "" {
			return cfg, errors.New("固定 30 天周期必须填写起始参考日期（YYYY-MM-DD）")
		}
		parsed, err := time.Parse("2006-01-02", cfg.ResetAnchorDate)
		if err != nil {
			return cfg, errors.New("起始参考日期格式错误，请使用 YYYY-MM-DD")
		}
		if parsed.Year() < 1970 || parsed.Year() > 2100 {
			return cfg, errors.New("起始参考日期年份必须在 1970 到 2100 之间")
		}
	} else if cfg.ResetAnchorDate != "" {
		if parsed, err := time.Parse("2006-01-02", cfg.ResetAnchorDate); err != nil || parsed.Year() < 1970 || parsed.Year() > 2100 {
			cfg.ResetAnchorDate = ""
		}
	}
	cfg.ResetTimezone = strings.TrimSpace(cfg.ResetTimezone)
	if cfg.ResetTimezone == "" {
		cfg.ResetTimezone = "UTC"
	}
	if _, err := time.LoadLocation(cfg.ResetTimezone); err != nil {
		return cfg, fmt.Errorf("无效的时区 %q", cfg.ResetTimezone)
	}
	return cfg, nil
}

func loadQuotaLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func clampedMonthStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	// Normalize month overflow/underflow safely via day=1 first.
	base := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	d := min(max(day, 1), daysInMonth(base.Year(), base.Month()))
	return time.Date(base.Year(), base.Month(), d, 0, 0, 0, 0, loc)
}

func floorDivInt64(a, b int64) int64 {
	q := a / b
	r := a % b
	if r < 0 {
		q--
	}
	return q
}

// ComputeServerCycleWindow returns the active billing cycle [cycleStart, nextResetAt) containing now.
// For monthly_day cycles, month-end dates (e.g. 29/30/31) are safely clamped to the last day of
// shorter months (such as Feb 28 or Feb 29 in leap years) without overflowing into the next month.
func ComputeServerCycleWindow(sv Server, now time.Time) (cycleStart, nextResetAt time.Time) {
	loc := loadQuotaLocation(sv.ResetTimezone)
	localNow := now.In(loc)

	if sv.ResetCycleType == ResetCycleRolling30d {
		var anchorUTC time.Time
		if parsed, err := time.Parse("2006-01-02", strings.TrimSpace(sv.ResetAnchorDate)); err == nil {
			anchorUTC = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
		} else if !sv.CreatedAt.IsZero() {
			c := sv.CreatedAt.In(loc)
			anchorUTC = time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, time.UTC)
		} else {
			anchorUTC = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
		}

		todayUTC := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
		// Use exact Unix-day int64 math instead of time.Duration (which saturates beyond ±292 years).
		diffDays := (todayUTC.Unix() - anchorUTC.Unix()) / 86400
		periods := floorDivInt64(diffDays, 30)
		startUTC := time.Unix(anchorUTC.Unix()+periods*30*86400, 0).UTC()
		nextUTC := time.Unix(startUTC.Unix()+30*86400, 0).UTC()

		cycleStart = time.Date(startUTC.Year(), startUTC.Month(), startUTC.Day(), 0, 0, 0, 0, loc)
		nextResetAt = time.Date(nextUTC.Year(), nextUTC.Month(), nextUTC.Day(), 0, 0, 0, 0, loc)
		return cycleStart, nextResetAt
	}

	day := sv.ResetDay
	if day < 1 || day > 31 {
		day = 1
	}
	cand := clampedMonthStart(localNow.Year(), localNow.Month(), day, loc)
	if !localNow.Before(cand) {
		cycleStart = cand
		nextResetAt = clampedMonthStart(localNow.Year(), localNow.Month()+1, day, loc)
	} else {
		cycleStart = clampedMonthStart(localNow.Year(), localNow.Month()-1, day, loc)
		nextResetAt = cand
	}
	return cycleStart, nextResetAt
}

// ComputeServerQuotaStatus derives raw (VPS/DMIT) and client-usable quota metrics from a server's
// configuration, active cycle window, and Xray inbound traffic recorded since cycleStart.
func ComputeServerQuotaStatus(sv Server, xrayCycleBytes int64, now time.Time) *ServerQuotaStatus {
	if sv.MonthlyQuotaBytes <= 0 {
		return nil
	}
	mult := int64(sv.TrafficMultiplier)
	if mult != 1 && mult != 2 {
		mult = 2
	}
	cycleStart, nextResetAt := ComputeServerCycleWindow(sv, now)
	cycleKey := cycleStart.UTC().Format(time.RFC3339)

	var activeOffset int64
	var calibrated bool
	var calibratedAt *time.Time
	if sv.CalibrationCycleStart == cycleKey && sv.CalibratedAt != nil {
		activeOffset = sv.CalibrationOffsetBytes
		calibrated = true
		calibratedAt = new(*sv.CalibratedAt)
	}

	rawUsed := max(int64(0), xrayCycleBytes*mult+activeOffset)
	rawRemaining := max(int64(0), sv.MonthlyQuotaBytes-rawUsed)
	usableTotal := sv.MonthlyQuotaBytes / mult
	usableRemaining := rawRemaining / mult
	usableUsed := max(int64(0), usableTotal-usableRemaining)

	return &ServerQuotaStatus{
		CycleStartAt:         cycleStart.UTC(),
		NextResetAt:          nextResetAt.UTC(),
		RawQuotaBytes:        sv.MonthlyQuotaBytes,
		RawUsedBytes:         rawUsed,
		RawRemainingBytes:    rawRemaining,
		UsableTotalBytes:     usableTotal,
		UsableUsedBytes:      usableUsed,
		UsableRemainingBytes: usableRemaining,
		Exhausted:            rawRemaining == 0,
		Calibrated:           calibrated,
		CalibratedAt:         calibratedAt,
	}
}

// getServerXrayTrafficSinceHour sums all Xray inbound traffic (uplink + downlink) for a server
// from startHourUTC ("YYYY-MM-DDTHH") onward.
func (s *Store) getServerXrayTrafficSinceHour(ctx context.Context, serverID int64, startHourUTC string) (int64, error) {
	var total int64
	err := s.readDB.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(uplink_bytes + downlink_bytes), 0)
		FROM inbound_traffic_hourly
		WHERE server_id = ? AND hour_utc >= ?
	`, serverID, startHourUTC).Scan(&total)
	return total, err
}

// ComputeServerQuotaStatuses computes live QuotaStatus for each quota-configured server without
// mutating the input slice, making it safe to call concurrently alongside read-only consumers of servers.
func (s *Store) ComputeServerQuotaStatuses(ctx context.Context, servers []Server, now time.Time) (map[int64]*ServerQuotaStatus, error) {
	out := make(map[int64]*ServerQuotaStatus, len(servers))
	for i := range servers {
		if servers[i].MonthlyQuotaBytes <= 0 {
			continue
		}
		cycleStart, _ := ComputeServerCycleWindow(servers[i], now)
		startHourUTC := cycleStart.UTC().Format("2006-01-02T15")
		xrayBytes, err := s.getServerXrayTrafficSinceHour(ctx, servers[i].ID, startHourUTC)
		if err != nil {
			return nil, err
		}
		out[servers[i].ID] = ComputeServerQuotaStatus(servers[i], xrayBytes, now)
	}
	return out, nil
}

// PopulateServerQuotaStatuses computes and attaches live QuotaStatus onto each quota-configured server.
func (s *Store) PopulateServerQuotaStatuses(ctx context.Context, servers []Server, now time.Time) error {
	statuses, err := s.ComputeServerQuotaStatuses(ctx, servers, now)
	if err != nil {
		return err
	}
	for i := range servers {
		servers[i].QuotaStatus = statuses[servers[i].ID]
	}
	return nil
}

// UpdateServerQuota atomically updates a server's monthly quota & reset cycle settings.
// If quota is disabled (0) or the active cycle start / billing multiplier changes, any prior
// manual calibration offset is automatically cleared to avoid skewing the new configuration.
func (s *Store) UpdateServerQuota(ctx context.Context, id int64, cfg ServerQuotaConfig, now time.Time) (Server, error) {
	norm, err := ValidateServerQuotaConfig(cfg)
	if err != nil {
		return Server{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Server{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanServer(tx.QueryRowContext(ctx, `
		SELECT `+serverSelectColumns("")+`
		FROM servers WHERE id = ?
	`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Server{}, ErrNotFound
		}
		return Server{}, err
	}

	calCycleStart := existing.CalibrationCycleStart
	calOffset := existing.CalibrationOffsetBytes
	var calAt any
	if existing.CalibratedAt != nil {
		calAt = existing.CalibratedAt.UTC().Format(time.RFC3339)
	}

	if norm.MonthlyQuotaBytes == 0 {
		calCycleStart = ""
		calOffset = 0
		calAt = nil
	} else {
		candidate := existing
		candidate.MonthlyQuotaBytes = norm.MonthlyQuotaBytes
		candidate.TrafficMultiplier = norm.TrafficMultiplier
		candidate.ResetCycleType = norm.ResetCycleType
		candidate.ResetDay = norm.ResetDay
		candidate.ResetAnchorDate = norm.ResetAnchorDate
		candidate.ResetTimezone = norm.ResetTimezone

		newStart, _ := ComputeServerCycleWindow(candidate, now)
		newKey := newStart.UTC().Format(time.RFC3339)
		if existing.CalibrationCycleStart != newKey || existing.TrafficMultiplier != norm.TrafficMultiplier {
			calCycleStart = ""
			calOffset = 0
			calAt = nil
		}
	}

	nowStr := now.UTC().Format(time.RFC3339)
	res, err := tx.ExecContext(ctx, `
		UPDATE servers
		SET monthly_quota_bytes = ?,
		    traffic_multiplier = ?,
		    reset_cycle_type = ?,
		    reset_day = ?,
		    reset_anchor_date = ?,
		    reset_timezone = ?,
		    calibration_cycle_start = ?,
		    calibration_offset_bytes = ?,
		    calibrated_at = ?,
		    updated_at = ?
		WHERE id = ?
	`, norm.MonthlyQuotaBytes, norm.TrafficMultiplier, norm.ResetCycleType, norm.ResetDay,
		norm.ResetAnchorDate, norm.ResetTimezone, calCycleStart, calOffset, calAt, nowStr, id)
	if err != nil {
		return Server{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Server{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return Server{}, err
	}

	updated, err := s.GetServer(ctx, id)
	if err != nil {
		return Server{}, err
	}
	list := []Server{updated}
	if err := s.PopulateServerQuotaStatuses(ctx, list, now); err != nil {
		return Server{}, err
	}
	return list[0], nil
}

// CalibrateServerQuota atomically anchors the current billing cycle to the admin's observed VPS panel value
// (mode="remaining" or mode="used", in raw VPS/DMIT bytes) without double-counting the current UTC hour.
func (s *Store) CalibrateServerQuota(ctx context.Context, id int64, mode string, valueBytes int64, now time.Time) (Server, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "remaining" && mode != "used" {
		return Server{}, errors.New("校准模式仅支持 remaining 或 used")
	}
	if valueBytes < 0 {
		return Server{}, errors.New("校准流量不能为负数")
	}
	if valueBytes > MaxServerQuotaBytes {
		return Server{}, errors.New("校准流量超过允许上限（最大 1000000 GB）")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Server{}, err
	}
	defer func() { _ = tx.Rollback() }()

	sv, err := scanServer(tx.QueryRowContext(ctx, `
		SELECT `+serverSelectColumns("")+`
		FROM servers WHERE id = ?
	`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Server{}, ErrNotFound
		}
		return Server{}, err
	}
	if sv.MonthlyQuotaBytes <= 0 {
		return Server{}, errors.New("请先为该服务器设置月度流量配额后再校准")
	}

	var desiredRawUsed int64
	if mode == "remaining" {
		if valueBytes > sv.MonthlyQuotaBytes {
			return Server{}, errors.New("校准剩余流量不能大于该服务器的月度总配额")
		}
		desiredRawUsed = sv.MonthlyQuotaBytes - valueBytes
	} else {
		desiredRawUsed = valueBytes
	}

	mult := int64(sv.TrafficMultiplier)
	if mult != 1 && mult != 2 {
		mult = 2
	}
	cycleStart, _ := ComputeServerCycleWindow(sv, now)
	cycleKey := cycleStart.UTC().Format(time.RFC3339)
	startHourUTC := cycleStart.UTC().Format("2006-01-02T15")

	var xrayBytes int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(uplink_bytes + downlink_bytes), 0)
		FROM inbound_traffic_hourly
		WHERE server_id = ? AND hour_utc >= ?
	`, sv.ID, startHourUTC).Scan(&xrayBytes); err != nil {
		return Server{}, err
	}
	offset := desiredRawUsed - xrayBytes*mult
	nowStr := now.UTC().Format(time.RFC3339)

	res, err := tx.ExecContext(ctx, `
		UPDATE servers
		SET calibration_cycle_start = ?,
		    calibration_offset_bytes = ?,
		    calibrated_at = ?,
		    updated_at = ?
		WHERE id = ?
	`, cycleKey, offset, nowStr, nowStr, id)
	if err != nil {
		return Server{}, err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return Server{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return Server{}, err
	}

	updated, err := s.GetServer(ctx, id)
	if err != nil {
		return Server{}, err
	}
	updated.QuotaStatus = ComputeServerQuotaStatus(updated, xrayBytes, now)
	return updated, nil
}

// GetUserAvailableTraffic aggregates client-usable remaining/total traffic and the soonest upcoming
// reset timestamp across deduplicated quota-configured enabled servers backing userID's accessible nodes.
// Returns (nil, nil) when no accessible server has a monthly quota configured.
func (s *Store) GetUserAvailableTraffic(ctx context.Context, userID int64, now time.Time) (*UserAvailableTraffic, error) {
	//nolint:gosec // serverSelectColumns returns a static constant column list, no user input
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT DISTINCT `+serverSelectColumns(`sv`)+`
		FROM servers sv
		JOIN server_inbounds si ON si.server_id = sv.id
		JOIN node_inbounds ni ON ni.inbound_id = si.id
		JOIN nodes n ON n.id = ni.node_id
		WHERE sv.enabled = 1
		  AND sv.monthly_quota_bytes > 0
		  AND n.enabled = 1
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni2
		    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
		    JOIN servers sv2 ON sv2.id = si2.server_id
		    LEFT JOIN user_inbounds ui2 ON ui2.inbound_id = si2.id AND ui2.user_id = ?
		    WHERE ni2.node_id = n.id
		      AND (sv2.enabled = 0 OR si2.enabled = 0 OR ui2.user_id IS NULL)
		  )
		ORDER BY sv.id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var servers []Server
	for rows.Next() {
		sv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		servers = append(servers, sv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, nil
	}

	if err := s.PopulateServerQuotaStatuses(ctx, servers, now); err != nil {
		return nil, err
	}

	var agg UserAvailableTraffic
	hasAny := false
	for _, sv := range servers {
		if sv.QuotaStatus == nil {
			continue
		}
		agg.RemainingBytes += sv.QuotaStatus.UsableRemainingBytes
		agg.TotalBytes += sv.QuotaStatus.UsableTotalBytes
		if !hasAny || sv.QuotaStatus.NextResetAt.Before(agg.NextResetAt) {
			agg.NextResetAt = sv.QuotaStatus.NextResetAt
			hasAny = true
		}
	}
	if !hasAny {
		return nil, nil
	}
	return &agg, nil
}

// ListUserIDsAccessingQuotaServers returns the subset of candidateUserIDs that are enabled and can
// access at least one enabled node backed by an enabled quota-configured server in serverIDs.
func (s *Store) ListUserIDsAccessingQuotaServers(ctx context.Context, serverIDs, candidateUserIDs []int64) ([]int64, error) {
	srvIDs := DedupePositiveIDs(serverIDs)
	usrIDs := DedupePositiveIDs(candidateUserIDs)
	if len(srvIDs) == 0 || len(usrIDs) == 0 {
		return nil, nil
	}

	args := make([]any, 0, len(usrIDs)+len(srvIDs))
	userPH := make([]string, len(usrIDs))
	for i, uid := range usrIDs {
		userPH[i] = "?"
		args = append(args, uid)
	}
	serverPH := make([]string, len(srvIDs))
	for i, sid := range srvIDs {
		serverPH[i] = "?"
		args = append(args, sid)
	}

	//nolint:gosec // userPH and serverPH contain literal "?" placeholders only, values are bound via args
	query := `
		SELECT DISTINCT u.id
		FROM users u
		JOIN user_inbounds ui ON ui.user_id = u.id
		JOIN server_inbounds si ON si.id = ui.inbound_id
		JOIN servers sv ON sv.id = si.server_id
		JOIN node_inbounds ni ON ni.inbound_id = si.id
		JOIN nodes n ON n.id = ni.node_id
		WHERE u.enabled = 1
		  AND u.id IN (` + strings.Join(userPH, ",") + `)
		  AND sv.enabled = 1
		  AND sv.monthly_quota_bytes > 0
		  AND sv.id IN (` + strings.Join(serverPH, ",") + `)
		  AND n.enabled = 1
		  AND NOT EXISTS (
		    SELECT 1
		    FROM node_inbounds ni2
		    JOIN server_inbounds si2 ON si2.id = ni2.inbound_id
		    JOIN servers sv2 ON sv2.id = si2.server_id
		    LEFT JOIN user_inbounds ui2 ON ui2.inbound_id = si2.id AND ui2.user_id = u.id
		    WHERE ni2.node_id = n.id
		      AND (sv2.enabled = 0 OR si2.enabled = 0 OR ui2.user_id IS NULL)
		  )
		ORDER BY u.id ASC
	`

	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []int64
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}
