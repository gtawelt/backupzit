package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/max-zit/backupzit/internal/backend"
)

// CopyRepairResult is what RepairFromCopy did.
type CopyRepairResult struct {
	// Lost is the number of blobs that only the damaged packs held.
	Lost int
	// Salvaged blobs were still intact in the damaged packs and are stored
	// again; Restored blobs came from the copy. Both are bytes as stored in
	// the copy / the damaged pack (what was read).
	Salvaged, Restored uint64
	// Healed packs were written again byte for byte (unencrypted
	// repositories) and are no longer damaged.
	Healed int
	// Unrecoverable blobs are in neither: the backups that need them stay
	// affected (Dropped.Snapshots).
	Unrecoverable int
	// Dropped is what taking the damaged packs out of the index left lost.
	Dropped *RepairResult
}

// RepairFromCopy stores the blobs of damaged packs again before the packs
// leave the index (DropDamagedPacks): first what the damaged packs still
// hold intact, then what src, a copy of the backups (opened with its own
// key, so blob IDs are the link), has. The caller holds the exclusive lock
// on r and a lock on src.
//
// The order makes it safe to stop at any time: new blobs are written and
// indexed before any pack leaves the index, so an interrupted repair leaves
// a repository that is complete or still has the damaged packs listed, and
// running it again continues (blobs stored already are not lost any more).
// Only a failed read from src stops the repair; a blob src lacks or holds
// damaged is counted as unrecoverable.
func (r *Repository) RepairFromCopy(ctx context.Context, src *Repository, packs []ID, progress func(CopyProgress)) (*CopyRepairResult, error) {
	if len(packs) == 0 {
		return &CopyRepairResult{Dropped: &RepairResult{}}, nil
	}
	if err := r.errDamagedIndexFiles(); err != nil {
		return nil, err
	}
	if err := r.Flush(ctx); err != nil {
		return nil, err
	}
	// Keep track of packs this repair writes: an unencrypted copy can
	// recreate the missing pack byte for byte and heal it in place.
	r.recordWrites(true)
	defer r.recordWrites(false)
	names, err := r.be.List(ctx, "index")
	if err != nil {
		return nil, fmt.Errorf("list index: %w", err)
	}
	entries, err := r.indexEntries(ctx, names, false)
	if err != nil {
		return nil, err
	}
	drop := map[ID]bool{}
	for _, p := range packs {
		drop[p] = true
	}
	lost := lostWithout(entries, drop)
	res := &CopyRepairResult{Lost: len(lost)}

	// Where each lost blob sits in a damaged pack, as the index files say.
	var own []copyBlob
	for p := range drop {
		for _, b := range entries[p] {
			h := BlobHandle{Type: b.Type, ID: b.ID}
			if lost[h] {
				own = append(own, copyBlob{h: h, loc: Location{Pack: p, Offset: b.Offset, Length: b.Length, Raw: b.Raw}})
				delete(lost, h) // a blob twice in damaged packs is read once
			}
		}
	}
	var total uint64
	for _, b := range own {
		total += uint64(b.loc.Length)
	}
	p := CopyProgress{Phase: CopyTransfer, Snapshot: 1, Snapshots: 1, Total: total}
	report := func() {
		if progress != nil {
			progress(p)
		}
	}
	reads := &busyTimer{}
	defer r.idx.clearReissue()
	hs := make([]BlobHandle, len(own))
	for i, b := range own {
		hs[i] = b.h
	}
	r.idx.markReissue(hs)

	// 1. What is still intact in the damaged packs (a bit flip hurts one
	// blob, not the whole pack).
	var broken []copyBlob
	st := &CopyStats{}
	err = copyBlobs(ctx, r, r, own, st, &p, reads, report, func(b copyBlob, _ error, _ bool) bool {
		broken = append(broken, b)
		return true
	})
	if err != nil {
		return nil, err
	}
	res.Salvaged = st.BytesRead
	if err := r.Flush(ctx); err != nil {
		return nil, err
	}

	// 2. The rest from the copy.
	var fromCopy []copyBlob
	for _, b := range broken {
		if loc, ok := src.idx.Lookup(b.h); ok {
			fromCopy = append(fromCopy, copyBlob{h: b.h, loc: loc})
		} else {
			res.Unrecoverable++
		}
	}
	p.Total = p.Done
	for _, b := range fromCopy {
		p.Total += uint64(b.loc.Length)
	}
	st = &CopyStats{}
	err = copyBlobs(ctx, src, r, fromCopy, st, &p, reads, report, func(_ copyBlob, err error, read bool) bool {
		// A pack the copy lost or cut short, or a blob that does not
		// verify, is the copy's damage; any other failed read may be the
		// network and must not drop the packs.
		if !read || errors.Is(err, backend.ErrNotFound) || errors.Is(err, errShortRead) {
			res.Unrecoverable++
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	res.Restored = st.BytesRead
	if err := r.Flush(ctx); err != nil {
		return nil, err
	}

	// Only now do the damaged packs leave the index.
	r.idx.clearReissue()
	// A pack stored again whole has the same name (packs are named by their
	// content, an unencrypted repository writes the same bytes): it is
	// healed in place and stays in the index.
	var still []ID
	for _, p := range packs {
		if r.wroteObject(packName(p)) {
			res.Healed++
		} else {
			still = append(still, p)
		}
	}
	res.Dropped, err = r.DropDamagedPacks(ctx, still)
	if err != nil {
		return nil, err
	}
	return res, nil
}
