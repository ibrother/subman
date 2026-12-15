-- Introduce Server/Inbound access control, auto-bind policies, user-inbound bindings,
-- and node-template -> multi-inbound dependencies (supporting split uplink/downlink templates).

ALTER TABLE servers ADD COLUMN auto_bind_new_users INTEGER NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS server_inbounds (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    inbound_tag TEXT NOT NULL,
    protocol TEXT NOT NULL DEFAULT '',
    flow TEXT NOT NULL DEFAULT '',
    enabled INTEGER NOT NULL DEFAULT 0,
    auto_bind_new_users INTEGER NOT NULL DEFAULT 0,
    present_in_xray INTEGER NOT NULL DEFAULT 1,
    last_seen_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(server_id, inbound_tag)
);

CREATE INDEX IF NOT EXISTS idx_server_inbounds_server ON server_inbounds(server_id, inbound_tag);

-- Preserve any pre-existing flow overrides from inbound_settings.
INSERT OR IGNORE INTO server_inbounds (
    server_id, inbound_tag, protocol, flow, enabled, auto_bind_new_users, present_in_xray, created_at, updated_at
)
SELECT
    s.server_id,
    s.inbound_tag,
    'vless',
    s.flow,
    1,
    COALESCE((SELECT sv.auto_bind_new_users FROM servers sv WHERE sv.id = s.server_id), 1),
    1,
    s.updated_at,
    s.updated_at
FROM inbound_settings s;

DROP TABLE IF EXISTS inbound_settings;

CREATE TABLE IF NOT EXISTS user_inbounds (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    inbound_id INTEGER NOT NULL REFERENCES server_inbounds(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, inbound_id)
);

CREATE INDEX IF NOT EXISTS idx_user_inbounds_inbound ON user_inbounds(inbound_id, user_id);

CREATE TABLE IF NOT EXISTS node_inbounds (
    node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    inbound_id INTEGER NOT NULL REFERENCES server_inbounds(id) ON DELETE CASCADE,
    PRIMARY KEY (node_id, inbound_id)
);

CREATE INDEX IF NOT EXISTS idx_node_inbounds_inbound ON node_inbounds(inbound_id, node_id);
