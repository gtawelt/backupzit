package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// RemovalTarget describes how the prune and snapshot-remove flows open
// their repository: where it is, whether it must stay untouched, how to
// open it and how long to wait for its lock. The command line builds it
// from its flags; the flows hold the guards.
type RemovalTarget struct {
	Location   string
	S3LockDays int
	// ReadOnly is set when the repository was opened read-only (--as-of):
	// nothing can be removed from it.
	ReadOnly bool
	Open     func(ctx context.Context) (*repo.Repository, error)
	LockWait time.Duration
}

// OpenForRemoval opens the repository of t for snapshot remove and prune:
// refused on immutable storage and on a read-only view, locked (exclusive
// unless dry) and without damaged index files. The caller closes the
// repository and unlocks.
func OpenForRemoval(ctx context.Context, t RemovalTarget, dry bool) (*repo.Repository, *repo.Lock, error) {
	if backend.ImmutableLocation(t.Location, t.S3LockDays) {
		return nil, nil, errors.New("the repository is on immutable storage (S3 Object Lock or a hardened repository): deleting there only hides the data until its locks end; nothing was changed")
	}
	if t.ReadOnly {
		return nil, nil, errors.New("--as-of opens the repository read-only: nothing can be removed from it")
	}
	r, err := t.Open(ctx)
	if err != nil {
		return nil, nil, err
	}
	// A bucket that locks every object itself (default retention) is
	// immutable even without --s3-lock-days.
	if _, days, ok, err := backend.DefaultRetentionOf(ctx, r.Backend()); ok && err == nil && days > 0 {
		_ = r.Close()
		return nil, nil, fmt.Errorf("the bucket locks every object for %d days (S3 Object Lock default retention): deleting there only hides the data until its locks end; nothing was changed", days)
	}
	lock, err := r.Lock(ctx, !dry, t.LockWait)
	if errors.Is(err, repo.ErrLocked) {
		_ = r.Close()
		return nil, nil, fmt.Errorf("the repository is in use by a backup, prune or check (%v); nothing was changed, try again when it has finished", err)
	}
	if err != nil {
		_ = r.Close()
		return nil, nil, err
	}
	if bad := r.DamagedIndexFiles(); len(bad) > 0 {
		_ = lock.Unlock()
		_ = r.Close()
		return nil, nil, fmt.Errorf("the index has %d damaged files (%s): run repair first; nothing was changed", len(bad), strings.Join(bad, ", "))
	}
	return r, lock, nil
}

// PruneFlow prunes the repository of t (dry: only works out what it would
// free). progress, when set, hears the prune's messages of a real run.
func PruneFlow(ctx context.Context, t RemovalTarget, dry bool, progress func(string)) (*repo.PruneStats, error) {
	r, lock, err := OpenForRemoval(ctx, t, dry)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	defer lock.Unlock()
	opts := repo.PruneOptions{DryRun: dry}
	if !dry && progress != nil {
		opts.Progress = progress
	}
	return r.Prune(ctx, opts)
}

// RemovedSnapshot describes one snapshot a SnapshotRemoveFlow found (and,
// unless dry, removed): what the command prints about it.
type RemovedSnapshot struct {
	ShortID  string
	Hostname string
	Time     time.Time
	// Job is the console job that made the snapshot ("" when none did).
	Job string
}

// SnapshotRemoveResult is what a SnapshotRemoveFlow did.
type SnapshotRemoveResult struct {
	Snapshots []RemovedSnapshot
	Stats     *repo.PruneStats
}

// SnapshotRemoveFlow removes the snapshots refs names in the repository
// of t and frees the space only they used (dry: only works out what it
// would free). Every snapshot is found before anything is removed.
// announce, when set, hears each found snapshot before anything is
// removed; finished, when set, then hears whether one of them was made
// by a console job. progress, when set, hears the prune's messages of a
// real run.
func SnapshotRemoveFlow(ctx context.Context, t RemovalTarget, refs []string, dry bool, progress func(string), announce func(RemovedSnapshot), finished func(bool)) (*SnapshotRemoveResult, error) {
	r, lock, err := OpenForRemoval(ctx, t, dry)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	defer lock.Unlock()
	// Every snapshot is found before anything is removed.
	var sns []*repo.Snapshot
	seen := map[repo.ID]bool{}
	for _, ref := range refs {
		sn, err := r.LoadSnapshot(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("%w; nothing was removed", err)
		}
		if !seen[sn.ID] {
			seen[sn.ID] = true
			sns = append(sns, sn)
		}
	}
	infos := make([]RemovedSnapshot, 0, len(sns))
	console := false
	for _, sn := range sns {
		info := RemovedSnapshot{ShortID: sn.ID.Short(), Hostname: sn.Hostname, Time: sn.Time}
		for _, tag := range sn.Tags {
			if strings.HasPrefix(tag, "job:") {
				info.Job = strings.TrimPrefix(tag, "job:")
				console = true
			}
		}
		infos = append(infos, info)
		if announce != nil {
			announce(info)
		}
	}
	if finished != nil {
		finished(console)
	}
	if dry {
		ids := make([]repo.ID, 0, len(sns))
		for _, sn := range sns {
			ids = append(ids, sn.ID)
		}
		st, err := r.Prune(ctx, repo.PruneOptions{DryRun: true, Without: ids})
		if err != nil {
			return nil, fmt.Errorf("work out the space: %w", err)
		}
		return &SnapshotRemoveResult{Snapshots: infos, Stats: st}, nil
	}
	for i, sn := range sns {
		if err := r.RemoveSnapshot(ctx, sn.ID); err != nil {
			return nil, fmt.Errorf("removed %d of %d snapshots, then: %w", i, len(sns), err)
		}
	}
	opts := repo.PruneOptions{}
	if progress != nil {
		opts.Progress = progress
	}
	st, err := r.Prune(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("removed %d snapshots; freeing the space failed (run prune again): %w", len(sns), err)
	}
	return &SnapshotRemoveResult{Snapshots: infos, Stats: st}, nil
}
