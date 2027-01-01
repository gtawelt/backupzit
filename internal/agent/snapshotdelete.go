package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// snapshotDelete removes the restore points a user deleted in the console
// (KindSnapshotDelete) from storage only this agent reaches: a disk of its
// computer, storage reachable by agents only or SFTP with key sign-in. It
// works like the console's own deletion: under the exclusive lock, never
// in a repository with damaged index files, never a snapshot a VM runs
// from (KeepSnapshots) or somebody locked (LockedSnapshots), asked again
// once the repository is locked, and it frees the space only those
// snapshots used.
// RunResult.Forgotten lists the snapshots removed, so the console stops
// listing them.
func (a *Agent) snapshotDelete(ctx context.Context, run api.Run) api.RunResult {
	if len(run.RemoveSnapshots) == 0 {
		return api.RunResult{Status: api.StatusFailed, Message: "no restore points to delete"}
	}
	r, closeRepo, err := a.openRepo(ctx, run.Repository, false)
	if err != nil {
		return failed(fmt.Errorf("open repository: %w", err))
	}
	defer closeRepo()
	lock, err := r.Lock(ctx, true, lockWait)
	if err != nil {
		return failed(err)
	}
	defer lock.Unlock()
	if bad := r.DamagedIndexFiles(); len(bad) > 0 {
		return api.RunResult{Status: api.StatusFailed, Message: fmt.Sprintf("not deleted: the repository has %s; run repair first", count(len(bad), "damaged index file", "damaged index files"))}
	}
	now, err := a.keepNow(ctx, run)
	if errors.Is(err, errRetentionPaused) {
		return api.RunResult{Status: api.StatusFailed, Message: "not deleted: retention is paused after a suspicious backup"}
	} else if err != nil {
		return failed(fmt.Errorf("not deleted: %w", err))
	}
	run.KeepSnapshots = append(slices.Clip(run.KeepSnapshots), now.KeepSnapshots...)
	run.LockedSnapshots = append(slices.Clip(run.LockedSnapshots), now.LockedSnapshots...)
	sns, err := r.ListSnapshots(ctx)
	if err != nil {
		return failed(fmt.Errorf("list restore points: %w", err))
	}
	there := map[string]bool{}
	for _, sn := range sns {
		there[sn.ID.String()] = true
	}
	var out api.RunResult
	url, immutable := removedURL(run.Repository.URL), backend.ImmutableLocation(run.Repository.URL, run.Repository.S3LockDays)
	for _, id := range run.RemoveSnapshots {
		sid, err := repo.ParseID(id)
		switch {
		case err != nil:
			out.Errors = append(out.Errors, fmt.Sprintf("%s: not a restore point ID", id))
			continue
		case slices.Contains(run.LockedSnapshots, id):
			out.Errors = append(out.Errors, fmt.Sprintf("restore point %s not deleted: it is locked", sid.Short()))
			continue
		case slices.Contains(run.KeepSnapshots, id):
			out.Errors = append(out.Errors, fmt.Sprintf("restore point %s not deleted: a VM runs from it (instant recovery)", sid.Short()))
			continue
		case !there[id]:
			// Already gone (retention, another deletion): the console
			// stops listing it all the same.
			out.Forgotten = append(out.Forgotten, id)
			continue
		}
		if err := r.RemoveSnapshotOrGone(ctx, sid, immutable); err != nil {
			out.Errors = append(out.Errors, fmt.Sprintf("restore point %s not deleted: %v", sid.Short(), err))
			continue
		}
		out.Forgotten = append(out.Forgotten, id)
		// Freeing the space can take hours: an agent that stops meanwhile
		// tells the console with its next run there.
		a.noteRemoved(url, id)
	}
	if len(out.Forgotten) == 0 {
		out.Status, out.Message = api.StatusFailed, "no restore point was deleted"
		return out
	}
	st, err := r.Prune(ctx, repo.PruneOptions{Progress: func(m string) { a.log.Info("prune", "run", run.ID, "msg", m) },
		Step: a.pruneProgress(ctx)})
	a.progressStage(ctx, "", 0, 0)
	if err != nil {
		out.Status = api.StatusWarning
		out.Message = fmt.Sprintf("deleted %s; freeing the space failed: %v", count(len(out.Forgotten), "restore point", "restore points"), err)
		return out
	}
	out.RepoBytes = r.Index().StoredBytes()
	out.Status = api.StatusSuccess
	out.Message = fmt.Sprintf("deleted %s, %s", count(len(out.Forgotten), "restore point", "restore points"),
		backend.FreedText(run.Repository.URL, run.Repository.S3LockDays, humanSize(st.BytesFreed)))
	if len(out.Errors) > 0 {
		out.Status = api.StatusWarning
	}
	if st.PacksSkipped > 0 {
		out.Status = api.StatusWarning
		out.Message += fmt.Sprintf("; %s could not be read and stay as they are (%s)", count(st.PacksSkipped, "pack", "packs"), st.SkipReason)
	}
	return out
}
