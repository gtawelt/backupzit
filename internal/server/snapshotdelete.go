package server

import (
	"context"
	"errors"
	"slices"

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
	id, err := insertRun(ctx, s.db, runSpec{AgentID: agentID, Kind: api.KindSnapshotDelete, Trigger: "manual",
		RepoURL: repoURL, TargetID: &t.ID, Paths: ids})
	return id, err
}

// addSnapshotDelete fills in a snapshot-delete run for the agent. The
// checks of the page run again here: retention paused after a suspicious
// backup, a VM running from a backup in the repository (instant recovery)
// or a restore point locked since refuse it: the run may have waited days
// for its agent. The agent asks once more before it deletes (keepNow).
func (s *Server) addSnapshotDelete(ctx context.Context, run *Run, ar *api.Run) error {
	if run.TargetID == nil {
		return errors.New("storage target was deleted")
	}
	if err := s.store.deleteBlocked(ctx, *run.TargetID, run.RepoURL); err != nil {
		return err
	}
	if err := s.store.lockedIn(ctx, *run.TargetID, run.RepoURL, run.Paths); err != nil {
		return err
	}
	keep, locked, err := s.store.keepLists(ctx)
	if err != nil {
		return err
	}
	ar.RemoveSnapshots, ar.KeepSnapshots, ar.LockedSnapshots = run.Paths, keep, locked
	return nil
}

// askedToDelete keeps the snapshots of forgotten that the console asked the
// snapshot-delete run to remove: an agent must not hide other backups.
func (s *Store) askedToDelete(ctx context.Context, runID int64, forgotten []string) ([]string, error) {
	run, err := s.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(forgotten, func(id string) bool { return !slices.Contains(run.Paths, id) }), nil
}
