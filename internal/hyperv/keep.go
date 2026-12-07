package hyperv

import (
	"context"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
)

// keepSavingFor bounds how long a cancelled backup may take to save the VMs
// it finished: one pack upload and the snapshot, also when the agent stops.
const keepSavingFor = 3 * time.Minute

// keepFinished ends a cancelled backup (a user in the console, the job's
// time limit, the agent stopping). The VMs finished before the cancel are
// saved as a restore point, the rest are named as not backed up: before,
// a cancel threw away every finished VM, so the next run read and
// uploaded them again, and a VM whose change tracking had moved on in the
// meantime was read in full. It returns the context's error, with the
// snapshot if one was saved.
func keepFinished(ctx context.Context, r *repo.Repository, sn *repo.Snapshot, rest []string, stats repo.SnapshotStats, start time.Time, before repo.WriteStats, done uint64, log func(string, ...any)) (*repo.Snapshot, error) {
	cause := ctx.Err()
	if len(sn.Guests) == 0 || r.UploadErr() != nil {
		return nil, cause
	}
	for _, name := range rest {
		stats.Errors = append(stats.Errors, name+": not backed up: the run was cancelled")
		stats.Failed = append(stats.Failed, name)
	}
	sctx, stop := context.WithTimeout(context.WithoutCancel(ctx), keepSavingFor)
	defer stop()
	// Images of a VM that was cut off are in sn.Images but no guest refers
	// to them; they are harmless, but leave them out.
	used := map[int]bool{}
	for _, g := range sn.Guests {
		for _, d := range g.Disks {
			used[d.Image] = true
		}
	}
	for i := range sn.Images {
		if used[i] {
			stats.Bytes += sn.Images[i].Partitions[0].StoredBytes
		}
	}
	treeID, err := r.SaveTree(sctx, &repo.Tree{})
	if err == nil {
		err = r.Flush(sctx)
	}
	if err == nil {
		after := r.Stats()
		stats.BytesRead = done
		stats.BytesAdded = after.RawBytes - before.RawBytes
		stats.BytesStored = after.StoredBytes - before.StoredBytes
		stats.Duration = time.Since(start)
		sn.Tree, sn.Stats = treeID, stats
		_, err = r.SaveSnapshot(sctx, sn)
	}
	if err != nil {
		if log != nil {
			log("the VMs finished before the cancel could not be kept", "error", err.Error())
		}
		return nil, cause
	}
	if log != nil {
		log("cancelled; kept the VMs finished before", "snapshot", sn.ID.Short(), "vms", len(sn.Guests), "not_backed_up", len(rest))
	}
	return sn, cause
}
