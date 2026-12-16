package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
)

// listDisksForRestore lists the local disks for an image restore; tests
// replace it.
var listDisksForRestore = imaging.ListDisks

// ImageIndex finds the backed up disk number disk in sn (-1: the only disk
// of a single-disk backup).
func ImageIndex(sn *repo.Snapshot, disk int) (int, error) {
	if len(sn.Images) == 0 {
		return 0, fmt.Errorf("snapshot %s is not an image backup", sn.ID.Short())
	}
	if disk < 0 {
		if len(sn.Images) > 1 {
			nums := make([]string, len(sn.Images))
			for i, img := range sn.Images {
				nums[i] = fmt.Sprint(img.Number)
			}
			return 0, fmt.Errorf("snapshot %s holds disks %s; choose one with --source-disk (restore) or --disk (ls, extract)", sn.ID.Short(), strings.Join(nums, ", "))
		}
		return 0, nil
	}
	for i, img := range sn.Images {
		if img.Number == disk {
			return i, nil
		}
	}
	return 0, fmt.Errorf("snapshot %s has no disk %d", sn.ID.Short(), disk)
}

// OpenImageVolume loads snapshot ref and opens the NTFS volume of partition
// part. warn, when set, hears the warning about a partition the disk could
// not be read completely at backup time (its unreadable bytes are stored as
// zeros) before the volume is opened.
func OpenImageVolume(ctx context.Context, r *repo.Repository, ref string, disk, part int, warn func(string)) (*repo.Snapshot, *repo.PartitionImage, *imaging.Volume, error) {
	sn, err := r.LoadSnapshot(ctx, ref)
	if err != nil {
		return nil, nil, nil, err
	}
	idx, err := ImageIndex(sn, disk)
	if err != nil {
		return nil, nil, nil, err
	}
	for i := range sn.Images[idx].Partitions {
		p := &sn.Images[idx].Partitions[i]
		if p.Number == part {
			if p.UnreadableBytes > 0 && warn != nil {
				warn(fmt.Sprintf("warning: partition %d has %s the disk could not read when it was backed up (stored as zeros): files there may be damaged\n", p.Number, humanSize(p.UnreadableBytes)))
			}
			v, err := imaging.OpenVolume(ctx, r, p)
			return sn, p, v, err
		}
	}
	return nil, nil, nil, fmt.Errorf("image has no partition %d", part)
}

// ImageRestoreOptions describes one whole-disk image restore: which
// snapshot and disk image, where to, and how (layout fitting, delta mode).
// The command line parses its flags into these values; the flow holds the
// steps and their error texts. ParseResizes reads the --resize value at
// the point the command read it (after the snapshot and target checks).
type ImageRestoreOptions struct {
	Ref         string
	SourceDisk  int
	Partitions  []int
	TargetDisk  int
	KeepOffline bool
	Verify      bool
	Fit         bool
	DropOthers  bool
	Style       string
	Resize      string
	Delta       string
	// Protect lists paths whose disks must not be written (the
	// repository, the recovery medium).
	Protect []string

	ParseResizes func(string) (map[int]uint64, error)
	// ShowLayout, when set, shows the fitted layout before anything is
	// written, as the command printed it.
	ShowLayout func(img *repo.DiskImage, limits map[int]imaging.PartitionLimits, l *imaging.Layout, size, needed uint64)
	// Announce hears the lines the command printed before the restore.
	Announce func(string)
	// Log hears the restore protocol lines (printed indented).
	Log func(string)
	// Progress hears the restore phases ("verify", "scan", "write").
	Progress recovery.Progress
}

// ImageRestoreResult is what an ImageRestoreFlow restored (or, with
// Result.Incomplete, wrote but could not finish).
type ImageRestoreResult struct {
	Result      *recovery.Result
	SnapshotID  repo.ID
	Time        time.Time
	ImageNumber int
}

// ImageRestoreFlow restores the image Ref (disk SourceDisk) of r to
// TargetDisk over the unchanged internal/recovery API: load, plan (fit),
// check against the local disks, run. It returns the recovery result;
// printing and the exit code stay with the caller.
func ImageRestoreFlow(ctx context.Context, r *repo.Repository, opts ImageRestoreOptions) (*ImageRestoreResult, error) {
	sn, err := r.LoadSnapshot(ctx, opts.Ref)
	if err != nil {
		return nil, err
	}
	if len(sn.Images) == 0 {
		return nil, fmt.Errorf("snapshot %s is not an image backup", sn.ID.Short())
	}
	idx, err := ImageIndex(sn, opts.SourceDisk)
	if err != nil {
		return nil, err
	}
	job := recovery.Job{Snapshot: sn, Image: idx, Partitions: opts.Partitions, TargetDisk: opts.TargetDisk, KeepOffline: opts.KeepOffline, Verify: opts.Verify}
	if dm, err := imaging.ParseDeltaMode(opts.Delta); err != nil {
		return nil, err
	} else {
		job.Delta = dm
	}
	disks, err := listDisksForRestore()
	if err != nil {
		return nil, err
	}
	if opts.Fit || opts.Resize != "" || opts.Style != "" {
		var size uint64
		for _, d := range disks {
			if d.Number == opts.TargetDisk {
				size = d.Size
			}
		}
		if size == 0 {
			return nil, fmt.Errorf("target disk %d not found", opts.TargetDisk)
		}
		sizes, err := opts.ParseResizes(opts.Resize)
		if err != nil {
			return nil, err
		}
		img := &sn.Images[idx]
		limits := imaging.ImageLimits(ctx, r, img)
		lo := imaging.LayoutOptions{Restore: opts.Partitions, DropOthers: opts.DropOthers, Style: strings.ToLower(opts.Style)}
		if lo.Style != "" {
			for i := range img.Partitions {
				if imaging.HasWindows(ctx, r, &img.Partitions[i]) {
					lo.WindowsPartition = img.Partitions[i].Number
				}
			}
		}
		l, err := imaging.SuggestLayout(img, size, limits, lo)
		if err != nil {
			return nil, err
		}
		for n, s := range sizes {
			if err := l.Resize(n, s); err != nil {
				return nil, err
			}
		}
		if err := l.Validate(img, limits); err != nil {
			return nil, err
		}
		needed, _ := imaging.NeededDiskSize(img, limits, lo)
		if opts.ShowLayout != nil {
			opts.ShowLayout(img, limits, l, size, needed)
		}
		job.Layout, job.Partitions = l, nil
	}
	job.Protect = opts.Protect
	for _, d := range disks {
		if d.Number == opts.TargetDisk {
			id := d.Identity()
			job.TargetID = &id
		}
	}
	if err := job.Check(disks, recovery.ProtectedDisks(disks, job.Protect)); err != nil {
		return nil, err
	}
	if n, ok := job.SourceDiskPresent(disks); ok && !job.KeepOffline && opts.Announce != nil {
		opts.Announce(SourceDiskWarning(n))
	}
	if opts.Announce != nil {
		opts.Announce(fmt.Sprintf("restoring disk %d of image %s from %s to disk %d", sn.Images[idx].Number, sn.ID.Short(), sn.Time.Local().Format("2006-01-02 15:04:05"), opts.TargetDisk))
	}
	log := recovery.NewLogger(nil, opts.Log)
	res, err := recovery.Run(ctx, &recovery.Session{Repo: r}, job, opts.Progress, log)
	if err != nil {
		return nil, err
	}
	return &ImageRestoreResult{Result: res, SnapshotID: sn.ID, Time: sn.Time, ImageNumber: sn.Images[idx].Number}, nil
}

// SourceDiskWarning is printed before a whole-disk restore while disk n,
// which has the disk ID the restored disk gets (usually the backed up disk),
// is in this computer: Windows keeps the copy offline then (#61).
func SourceDiskWarning(n int) string {
	return fmt.Sprintf("warning: disk %d has the same disk ID as the backed up disk (it probably is that disk). While both disks are in this computer, Windows keeps the restored disk offline: larger partitions are not extended, and boot files and drivers for new hardware are not written. Use --keep-offline, remove the old disk after the restore, then extend the file system in Disk Management or run boot-repair.", n)
}
