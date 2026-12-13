-- Clean up unused per-device fetch token columns and index introduced in 003.
DROP INDEX IF EXISTS idx_user_public_keys_fetch_hash;
ALTER TABLE user_public_keys DROP COLUMN fetch_token_hash;
ALTER TABLE user_public_keys DROP COLUMN fetch_token_prefix;
ALTER TABLE user_public_keys DROP COLUMN last_fetch_at;
