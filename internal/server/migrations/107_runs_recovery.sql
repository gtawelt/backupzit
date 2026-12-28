-- Recovery readiness (dashboard, metrics): the newest backup of a whole
-- machine per agent, storage target and kind without sorting the whole run
-- history. Partial and only ever speeds reads up; an older console ignores
-- it. Migrations run in a transaction, so not CONCURRENTLY (0.2 s at
-- 100 000 runs).
CREATE INDEX IF NOT EXISTS runs_recovery ON runs (agent_id, target_id, kind, finished_at DESC, id DESC)
    WHERE kind IN ('image-backup','vm-backup','system-backup') AND status IN ('success','warning')
      AND snapshot_id<>'' AND repo_url<>'' AND NOT expired AND finished_at IS NOT NULL;
