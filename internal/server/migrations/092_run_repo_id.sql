-- The ID of the repository a run used (the "id" in its config) as the
-- agent reports it (api.RunResult.RepoID). Access packages carry it, so
-- the recovery tells that repository from another one at the same place
-- (rotating USB disks, a repository made anew). Runs of older agents keep
-- '': their packages are made without an ID, as before.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS repo_id TEXT NOT NULL DEFAULT '';
