package server

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/max-zit/backupzit/internal/agentcap"
	"github.com/max-zit/backupzit/internal/api"
)

// Restore points on storage the console cannot reach itself (a disk of an
// agent's computer, storage reachable by agents only, SFTP with key
// sign-in) are deleted by an agent that backs up there: the console queues
// a snapshot-delete run with the snapshot IDs, the agent removes them
// under the repository's exclusive lock and frees their space, and its
// result (RunResult.Forgotten) marks the deleted restore points expired,
// as retention does.

// errNoDeleteAgent: no agent that can reach the repository is left.
var errNoDeleteAgent = errors.New("no agent that backs up to this storage is left to delete the restore points there")

// deleteAgent is the agent that deletes restore points in repoURL on t:
// the one whose backup, copy or check used that repository last, so it
// reaches it (for a local disk: the computer the disk is in).
func (s *Store) deleteAgent(ctx context.Context, t Target, repoURL string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `SELECT r.agent_id FROM runs r JOIN agents a ON a.id=r.agent_id
		WHERE r.target_id=$1 AND r.repo_url=$2 AND r.status IN ('success','warning')
			AND r.kind NOT IN ('repo-scan','target-test') AND a.removed_at IS NULL AND NOT a.recovery
		ORDER BY COALESCE(r.finished_at, r.started_at, r.queued_at) DESC, r.id DESC LIMIT 1`, t.ID, repoURL).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNoDeleteAgent
	}
	if err != nil {
		return 0, err
	}
	a, err := s.GetAgent(ctx, id)
	if err != nil {
		return 0, err
	}
	if agentOlder(a, agentcap.SnapshotDelete) {
		return 0, textError{"the agent on %s (%s) cannot delete restore points yet; update it to %s or newer", []any{a.Hostname, a.Version, agentcap.SnapshotDelete}}
	}
	return id, nil
}

// queueSnapshotDelete queues the deletion of the snapshots ids in repoURL
// on t by agentID. A failed run is notified like any failed run.
func (s *Store) queueSnapshotDelete(ctx context.Context, t Target, repoURL string, agentID int64, ids []string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `INSERT INTO runs(agent_id, kind, trigger, repo_url, target_id, paths, notified)
		VALUES($1,$2,'manual',$3,$4,$5,false) RETURNING id`, agentID, api.KindSnapshotDelete, repoURL, t.ID, ids).Scan(&id)
	return id, err
}

// addSnapshotDelete fills in a snapshot-delete run for the agent. The
// checks of the page run again here: retention paused after a suspicious
// backup, or a VM running from a backup in the repository (instant
// recovery), refuse it; snapshots VMs run from are kept anyway.
func (s *Server) addSnapshotDelete(ctx context.Context, run *Run, ar *api.Run) error {
	if run.TargetID == nil {
		return errors.New("storage target was deleted")
	}
	if err := s.store.deleteBlocked(ctx, *run.TargetID, run.RepoURL); err != nil {
		return err
	}
	keep, err := s.store.instantSnapshots(ctx)
	if err != nil {
		return err
	}
	ar.RemoveSnapshots, ar.KeepSnapshots = run.Paths, keep
	return nil
}
