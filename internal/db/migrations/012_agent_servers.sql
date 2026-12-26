-- Remote Agent servers (active PQ-encrypted WebSocket connections) integrated into servers table.
-- Existing servers default to mode = 'direct' with full backward compatibility.

ALTER TABLE servers ADD COLUMN mode TEXT NOT NULL DEFAULT 'direct';
ALTER TABLE servers ADD COLUMN agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN agent_state TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN agent_psk_enc BLOB;
ALTER TABLE servers ADD COLUMN enroll_token_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN enroll_expires_at TEXT;
ALTER TABLE servers ADD COLUMN agent_version TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN agent_connected_at TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_servers_agent_id
    ON servers(agent_id) WHERE agent_id <> '';
