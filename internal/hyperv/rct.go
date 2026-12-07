package hyperv

import (
	"github.com/max-zit/backupzit/internal/diskimg"
	"github.com/max-zit/backupzit/internal/repo"
)

// diskChangeTracker is implemented by the Windows Virtual Disk API adapter.
// Keeping selection independent of that API lets CI exercise every fallback.
type diskChangeTracker interface {
	rctState() (bool, string, error)
	rctChanges(string) ([][2]uint64, error)
}

type diskReadPlan struct {
	areas    []diskimg.Area
	base     *repo.DiskImage
	method   string
	changeID string
	reason   string
	err      error
}

// planDiskRead preserves the conservative whole-disk fallback. Its reason
// explains the decision; an RCT failure is not a backup failure.
func planDiskRead(size uint64, rct bool, previous *diskimg.Previous, tracker diskChangeTracker) diskReadPlan {
	p := diskReadPlan{areas: []diskimg.Area{{Length: size}}, method: "whole disk", reason: "rct_not_requested"}
	if !rct {
		return p
	}
	on, id, err := tracker.rctState()
	if err != nil {
		p.reason, p.err = "rct_state_failed", err
		return p
	}
	if !on {
		p.reason = "rct_disabled"
		return p
	}
	p.changeID = id
	switch {
	case previous == nil || previous.Image == nil:
		p.reason = "no_previous_backup"
		return p
	case previous.Image.Size > size:
		// Shrunk: the earlier block map no longer fits the disk.
		p.reason = "disk_size_changed"
		return p
	case previous.ChangeID == "":
		p.reason = "previous_id_missing"
		return p
	}
	ranges, err := tracker.rctChanges(previous.ChangeID)
	if err != nil {
		p.reason, p.err = "rct_query_failed", err
		return p
	}
	p.areas = make([]diskimg.Area, 0, len(ranges))
	for _, rg := range ranges {
		p.areas = append(p.areas, diskimg.Area{Offset: rg[0], Length: rg[1]})
	}
	if old := previous.Image.Size; old < size {
		// Grown (an expanded VHDX): RCT covers the old part; everything after
		// the old end is read, instead of the whole disk again.
		p.areas = append(p.areas, diskimg.Area{Offset: old, Length: size - old})
	}
	p.base, p.method, p.reason = previous.Image, "changed blocks", "rct_changes"
	return p
}

func (p diskReadPlan) mode() string {
	if p.base != nil {
		return "incremental"
	}
	return "full"
}

func (p diskReadPlan) log(log func(string, ...any), vmID, disk string, size uint64) {
	if log == nil {
		return
	}
	kv := []any{"vm_id", vmID, "disk", disk, "mode", p.mode(), "reason", p.reason, "disk_bytes", size}
	if p.err != nil {
		kv = append(kv, "error", p.err.Error())
	}
	log("hyperv disk read", kv...)
}

// readTotal estimates how many bytes a backup will read, for its progress.
// A disk read in full counts with its size. A disk with change tracking
// counts with what its changed areas come to once they are known (the
// checkpoint must exist first); until then it counts with the share of
// their size that the incremental disks planned so far had to read, and
// with its size before the first of them is planned. Adding up the disk
// sizes instead showed a run that read 60 GiB of changes as 1 % of 8 TiB.
type readTotal struct {
	planned uint64            // bytes to read of the disks planned so far
	full    map[string]uint64 // disks not planned yet, expected in full
	inc     map[string]uint64 // disks not planned yet, expected incremental
	// Of the incremental disks planned so far: their sizes and what they read.
	incSize, incRead uint64
}

func newReadTotal() *readTotal {
	return &readTotal{full: map[string]uint64{}, inc: map[string]uint64{}}
}

// expect announces a disk of the run; incremental says that an earlier
// backup with a change tracking position exists.
func (t *readTotal) expect(key string, size uint64, incremental bool) {
	if incremental {
		t.inc[key] = size
	} else {
		t.full[key] = size
	}
}

// plan records that the disk will read toRead bytes of its size.
func (t *readTotal) plan(key string, size, toRead uint64, incremental bool) {
	t.drop(key)
	t.planned += toRead
	if incremental {
		t.incSize += size
		t.incRead += toRead
	}
}

// drop forgets a disk that will not be read (excluded, or its VM failed).
func (t *readTotal) drop(key string) {
	delete(t.full, key)
	delete(t.inc, key)
}

// total is the estimate.
func (t *readTotal) total() uint64 {
	n := t.planned
	for _, size := range t.full {
		n += size
	}
	var inc uint64
	for _, size := range t.inc {
		inc += size
	}
	if t.incSize > 0 {
		// The share read so far, in floating point: sizes are terabytes.
		inc = uint64(float64(inc) * float64(t.incRead) / float64(t.incSize))
	}
	return n + inc
}
