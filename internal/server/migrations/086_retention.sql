-- 086: retention for the run history and the audit log (phase 7).
-- One row (id = 1) holds the setting and the audit chain anchor: when
-- old audit entries are trimmed, the last removed entry's ID, hash and
-- time stay here, so the chain check starts there and stays valid.
-- days = 0 (the default) means unlimited: nothing is deleted.
-- IF NOT EXISTS everywhere: the migration is safe on existing databases.

CREATE TABLE IF NOT EXISTS history_retention (
    id                SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    days              INTEGER NOT NULL DEFAULT 0 CHECK (days >= 0),
    audit_anchor_id   BIGINT NOT NULL DEFAULT 0,
    audit_anchor_hash TEXT NOT NULL DEFAULT '',
    audit_anchor_at   TIMESTAMPTZ,
    audit_anchor_sig  TEXT NOT NULL DEFAULT ''
);

-- No row is seeded: no row means the default (days = 0, unlimited, no
-- anchor), and the row is created by the first change of the setting. A
-- seeded row would collide when a console backup (schema as of the backup,
-- then COPY of every table) is restored, because the migration runs before
-- the data is loaded.

-- finished runs older than the cutoff are deleted by the retention pass
CREATE INDEX IF NOT EXISTS runs_finished_at ON runs (finished_at) WHERE finished_at IS NOT NULL;
