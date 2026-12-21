package recovery

import (
	"context"

	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/repo"
)

// AutoLayoutOptions returns the layout options that depend only on the
// target disk: the firmware the machine is running on and whether the disk
// has neither a partition table nor partitions. The caller sets Mode,
// Restore, DropOthers, Style and WindowsPartition.
func AutoLayoutOptions(disk *imaging.Disk) imaging.LayoutOptions {
	return imaging.LayoutOptions{
		Firmware:    imaging.DetectFirmware().Type,
		TargetEmpty: disk.Style != imaging.StyleGPT && disk.Style != imaging.StyleMBR && len(disk.Partitions) == 0,
	}
}

// WindowsPartitionOf returns the number of the image partition that holds
// Windows, or zero when none was found. It reads the file systems through
// the repository, so it is only called while planning a layout.
func WindowsPartitionOf(ctx context.Context, r *repo.Repository, img *repo.DiskImage) int {
	for i := range img.Partitions {
		if imaging.HasWindows(ctx, r, &img.Partitions[i]) {
			return img.Partitions[i].Number
		}
	}
	return 0
}

// SuggestImageLayout builds and validates a target layout with the image's
// Windows partition filled in. windowsHint is used instead of reading the
// image when the caller already knows it (cloning a disk).
func SuggestImageLayout(ctx context.Context, r *repo.Repository, img *repo.DiskImage, diskSize uint64, limits map[int]imaging.PartitionLimits, opts imaging.LayoutOptions, windowsHint int) (*imaging.Layout, error) {
	if opts.WindowsPartition == 0 {
		if windowsHint > 0 {
			opts.WindowsPartition = windowsHint
		} else if r != nil {
			opts.WindowsPartition = WindowsPartitionOf(ctx, r, img)
		}
	}
	return imaging.SuggestLayout(img, diskSize, limits, opts)
}

// PreferredLayoutMode keeps the image's positions and sizes when they fit
// the target disk, and lets the partitions take up the target's space only
// when they do not.
func PreferredLayoutMode(ctx context.Context, r *repo.Repository, img *repo.DiskImage, diskSize uint64, limits map[int]imaging.PartitionLimits, opts imaging.LayoutOptions, windowsHint int) imaging.LayoutMode {
	opts.Mode = imaging.LayoutAsSource
	if _, err := SuggestImageLayout(ctx, r, img, diskSize, limits, opts, windowsHint); err == nil {
		return imaging.LayoutAsSource
	}
	return imaging.LayoutFit
}

// LayoutNeeded reports whether restoring img with l changes the image's
// layout (a moved or resized partition, or a partition left empty).
func LayoutNeeded(img *repo.DiskImage, l *imaging.Layout) bool {
	if l == nil {
		return false
	}
	if l.Moved(img) {
		return true
	}
	for _, p := range l.Partitions {
		if !p.Restore && p.Source > 0 {
			return true
		}
	}
	return false
}
