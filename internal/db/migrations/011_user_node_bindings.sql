-- Invert access binding model from User <-> Inbound to User <-> Node Template -> Inbound.
-- Adds node-level auto_bind_new_users, user_nodes bindings, and persistent user_inbound_grace
-- for delayed inbound revocation when unbinding node templates.

ALTER TABLE nodes ADD COLUMN auto_bind_new_users INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS user_nodes (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_user_nodes_node ON user_nodes(node_id, user_id);

CREATE TABLE IF NOT EXISTS user_inbound_grace (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    inbound_id INTEGER NOT NULL REFERENCES server_inbounds(id) ON DELETE CASCADE,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (user_id, inbound_id)
);

CREATE INDEX IF NOT EXISTS idx_user_inbound_grace_expires ON user_inbound_grace(expires_at);

-- Smoothly backfill user_nodes for every user who previously held ALL dependent inbounds of a node template.
INSERT OR IGNORE INTO user_nodes (user_id, node_id, created_at)
SELECT
    u.id,
    n.id,
    COALESCE((
        SELECT MIN(ui.created_at)
        FROM node_inbounds ni
        JOIN user_inbounds ui ON ui.inbound_id = ni.inbound_id AND ui.user_id = u.id
        WHERE ni.node_id = n.id
    ), n.created_at)
FROM users u
CROSS JOIN nodes n
WHERE EXISTS (SELECT 1 FROM node_inbounds ni WHERE ni.node_id = n.id)
  AND NOT EXISTS (
    SELECT 1
    FROM node_inbounds ni
    LEFT JOIN user_inbounds ui ON ui.inbound_id = ni.inbound_id AND ui.user_id = u.id
    WHERE ni.node_id = n.id
      AND ui.user_id IS NULL
  );

-- Backfill nodes.auto_bind_new_users = 1 when all dependent inbounds and parent servers previously had auto_bind_new_users = 1.
UPDATE nodes
SET auto_bind_new_users = 1
WHERE EXISTS (SELECT 1 FROM node_inbounds ni WHERE ni.node_id = nodes.id)
  AND NOT EXISTS (
    SELECT 1
    FROM node_inbounds ni
    JOIN server_inbounds si ON si.id = ni.inbound_id
    JOIN servers sv ON sv.id = si.server_id
    WHERE ni.node_id = nodes.id
      AND (sv.auto_bind_new_users = 0 OR si.auto_bind_new_users = 0)
  );

DROP TABLE IF EXISTS user_inbounds;

ALTER TABLE servers DROP COLUMN auto_bind_new_users;
ALTER TABLE server_inbounds DROP COLUMN auto_bind_new_users;
