-- The disks a Linux agent reports (0.71.3): the console offers them as the
-- targets of a system restore instead of a typed device path.
ALTER TABLE agents ADD COLUMN block_disks JSONB;
ALTER TABLE agents ADD COLUMN block_disks_at TIMESTAMPTZ;
