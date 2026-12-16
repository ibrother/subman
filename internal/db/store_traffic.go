package db

import (
	"context"
	"fmt"
	"strings"
	"time"
)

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
