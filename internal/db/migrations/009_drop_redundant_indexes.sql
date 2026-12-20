-- Drop redundant indexes already covered by UNIQUE/PRIMARY KEY autoindexes or unused by any query.
DROP INDEX IF EXISTS idx_users_email;
DROP INDEX IF EXISTS idx_users_sub_token;
DROP INDEX IF EXISTS idx_server_inbounds_server;
DROP INDEX IF EXISTS idx_user_traffic_hourly_hour;
DROP INDEX IF EXISTS idx_audit_logs_created;
