ALTER TABLE servers ADD COLUMN monthly_quota_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE servers ADD COLUMN traffic_multiplier INTEGER NOT NULL DEFAULT 2;
ALTER TABLE servers ADD COLUMN reset_cycle_type TEXT NOT NULL DEFAULT 'monthly_day';
ALTER TABLE servers ADD COLUMN reset_day INTEGER NOT NULL DEFAULT 1;
ALTER TABLE servers ADD COLUMN reset_anchor_date TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN reset_timezone TEXT NOT NULL DEFAULT 'UTC';
ALTER TABLE servers ADD COLUMN calibration_cycle_start TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN calibration_offset_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE servers ADD COLUMN calibrated_at TEXT;
