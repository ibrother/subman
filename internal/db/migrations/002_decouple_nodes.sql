-- Decouple Mihomo node templates from Xray server/inbound bindings,
-- and add optional explicit per-inbound flow settings (never auto-guessed).
PRAGMA foreign_keys=OFF;

CREATE TABLE nodes_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL DEFAULT '',
    mihomo_yaml_template TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

INSERT INTO nodes_new (id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at)
SELECT id, name, protocol, mihomo_yaml_template, sort_order, enabled, created_at, updated_at
FROM nodes;

DROP TABLE nodes;
ALTER TABLE nodes_new RENAME TO nodes;

CREATE INDEX IF NOT EXISTS idx_nodes_enabled_sort ON nodes(enabled, sort_order, id);

CREATE TABLE IF NOT EXISTS inbound_settings (
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    inbound_tag TEXT NOT NULL,
    flow TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    PRIMARY KEY (server_id, inbound_tag)
);

PRAGMA foreign_keys=ON;
