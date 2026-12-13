-- Hourly UTC traffic buckets allow accurate per-timezone daily/monthly rollups
-- while preserving 100% of historical daily totals via one-time backfill.
CREATE TABLE IF NOT EXISTS user_traffic_hourly (
    hour_utc TEXT NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (hour_utc, user_id, server_id)
);

CREATE INDEX IF NOT EXISTS idx_user_traffic_hourly_user_hour ON user_traffic_hourly(user_id, hour_utc);
CREATE INDEX IF NOT EXISTS idx_user_traffic_hourly_hour ON user_traffic_hourly(hour_utc);

CREATE TABLE IF NOT EXISTS inbound_traffic_hourly (
    hour_utc TEXT NOT NULL,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    inbound_tag TEXT NOT NULL,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (hour_utc, server_id, inbound_tag)
);

CREATE INDEX IF NOT EXISTS idx_inbound_traffic_hourly_server_hour ON inbound_traffic_hourly(server_id, hour_utc);

-- Backfill any pre-existing daily records into T00 UTC hourly buckets.
INSERT OR IGNORE INTO user_traffic_hourly (hour_utc, user_id, server_id, uplink_bytes, downlink_bytes, updated_at)
SELECT date || 'T00', user_id, server_id, uplink_bytes, downlink_bytes, updated_at
FROM user_traffic_daily;

INSERT OR IGNORE INTO inbound_traffic_hourly (hour_utc, server_id, inbound_tag, uplink_bytes, downlink_bytes, updated_at)
SELECT date || 'T00', server_id, inbound_tag, uplink_bytes, downlink_bytes, updated_at
FROM inbound_traffic_daily;
