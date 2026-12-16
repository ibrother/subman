-- Introduce bounded-storage traffic archive tables and drop legacy write-only daily tables.
-- Historical totals equal archive + recent hourly buckets (35-day retention window),
-- guaranteeing zero byte loss while bounding database growth forever.

CREATE TABLE IF NOT EXISTS user_traffic_archive (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (user_id, server_id)
);

CREATE TABLE IF NOT EXISTS inbound_traffic_archive (
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    inbound_tag TEXT NOT NULL,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (server_id, inbound_tag)
);

DROP TABLE IF EXISTS user_traffic_daily;
DROP TABLE IF EXISTS inbound_traffic_daily;
