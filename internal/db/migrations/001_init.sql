CREATE TABLE IF NOT EXISTS servers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    grpc_addr TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    last_seen_at TEXT,
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS nodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    name TEXT NOT NULL,
    inbound_tag TEXT NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN ('vless', 'vmess')),
    flow TEXT NOT NULL DEFAULT '',
    mihomo_yaml_template TEXT NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_nodes_server_enabled ON nodes(server_id, enabled);
CREATE INDEX IF NOT EXISTS idx_nodes_sort ON nodes(sort_order, id);

CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    email TEXT NOT NULL UNIQUE,
    role TEXT NOT NULL CHECK (role IN ('user', 'admin')) DEFAULT 'user',
    enabled INTEGER NOT NULL DEFAULT 1,
    xray_uuid TEXT NOT NULL UNIQUE,
    uuid_reset_at TEXT,
    sub_token TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    last_login_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_users_sub_token ON users(sub_token);

CREATE TABLE IF NOT EXISTS user_public_keys (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    label TEXT NOT NULL,
    public_key TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE(user_id, public_key)
);

CREATE INDEX IF NOT EXISTS idx_user_public_keys_user ON user_public_keys(user_id, id);

CREATE TABLE IF NOT EXISTS user_traffic_daily (
    date TEXT NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (date, user_id, server_id)
);

CREATE INDEX IF NOT EXISTS idx_user_traffic_daily_user_date ON user_traffic_daily(user_id, date);

CREATE TABLE IF NOT EXISTS inbound_traffic_daily (
    date TEXT NOT NULL,
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    inbound_tag TEXT NOT NULL,
    uplink_bytes INTEGER NOT NULL DEFAULT 0,
    downlink_bytes INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (date, server_id, inbound_tag)
);

CREATE INDEX IF NOT EXISTS idx_inbound_traffic_daily_server_date ON inbound_traffic_daily(server_id, date);

CREATE TABLE IF NOT EXISTS audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    action TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at DESC, id DESC);
