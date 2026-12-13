-- Add per-device subscription fetch credentials (hashed) and last-fetch audit timestamp.
ALTER TABLE user_public_keys ADD COLUMN fetch_token_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE user_public_keys ADD COLUMN fetch_token_prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE user_public_keys ADD COLUMN last_fetch_at TEXT;

CREATE INDEX IF NOT EXISTS idx_user_public_keys_fetch_hash ON user_public_keys(user_id, fetch_token_hash);
