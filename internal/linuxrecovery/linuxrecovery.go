// Package linuxrecovery performs system restores from the BackupZit recovery
// medium without a console. It uses the ordinary repository and storage
// cores, the same snapshot layout as an agent, and sysbackup for the Linux
// install. No database, server or agent enrollment is involved.
package linuxrecovery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
	"github.com/max-zit/backupzit/internal/sysbackup"
)

// ErrNoSystemSnapshots is returned when a repository has no Linux system
// backup to restore.
var ErrNoSystemSnapshots = errors.New("this repository has no Linux system backup")

// ErrSnapshotNotFound is returned when an explicitly selected snapshot is
// not a system backup in the repository.
var ErrSnapshotNotFound = errors.New("system backup not found")

// SystemSnapshots returns the system backups of r, newest first. Other
// snapshot kinds (files, disk images, VMs, databases) are not offered: this
// offline path restores Linux systems.
func SystemSnapshots(ctx context.Context, r *repo.Repository) ([]*repo.Snapshot, error) {
	all, err := r.ListSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	return systemSnapshotsOf(all), nil
}

func systemSnapshotsOf(all []*repo.Snapshot) []*repo.Snapshot {
	out := make([]*repo.Snapshot, 0, len(all))
	for _, sn := range all {
		if sn != nil && sn.System != nil {
			out = append(out, sn)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

// SelectSystemSnapshot selects "latest" or a snapshot ID (full or unique
// prefix) from the system snapshots already listed.
func SelectSystemSnapshot(snaps []*repo.Snapshot, ref string) (*repo.Snapshot, error) {
	snaps = systemSnapshotsOf(snaps)
	if len(snaps) == 0 {
		return nil, ErrNoSystemSnapshots
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, "latest") {
		return snaps[0], nil
	}
	ref = strings.ToLower(ref)
	var match *repo.Snapshot
	for _, sn := range snaps {
		id := sn.ID.String()
		if id == ref || sn.ID.Short() == ref || strings.HasPrefix(id, ref) {
			if match != nil {
				return nil, fmt.Errorf("%w: %s is ambiguous", ErrSnapshotNotFound, ref)
			}
			match = sn
		}
	}
	if match == nil {
		return nil, fmt.Errorf("%w: %s", ErrSnapshotNotFound, ref)
	}
	return match, nil
}

// FindSystemSnapshot loads ref (or the newest system snapshot) from r.
func FindSystemSnapshot(ctx context.Context, r *repo.Repository, ref string) (*repo.Snapshot, error) {
	if strings.TrimSpace(ref) == "" || strings.EqualFold(strings.TrimSpace(ref), "latest") {
		snaps, err := SystemSnapshots(ctx, r)
		if err != nil {
			return nil, err
		}
		return SelectSystemSnapshot(snaps, "latest")
	}
	sn, err := r.LoadSnapshot(ctx, ref)
	if err != nil {
		return nil, err
	}
	if sn.System == nil {
		return nil, fmt.Errorf("%w: %s is not a system backup", ErrSnapshotNotFound, ref)
	}
	return sn, nil
}

// UsableTargets returns the whole disks that are not read-only and not in
// use. Floppy drives (fd0, which lsblk lists as a disk of 4 KiB in many
// virtual machines) are left out: no system fits on one. The restore
// itself checks again against the live system.
func UsableTargets(disks []sysbackup.BlockDisk) []sysbackup.BlockDisk {
	out := make([]sysbackup.BlockDisk, 0, len(disks))
	for _, d := range disks {
		if !d.ReadOnly && !d.InUse() && !isFloppy(d.Name) {
			out = append(out, d)
		}
	}
	return out
}

// isFloppy reports a floppy drive by its kernel name (fd0, fd1, ...).
func isFloppy(name string) bool {
	rest, ok := strings.CutPrefix(name, "fd")
	return ok && rest != "" && strings.Trim(rest, "0123456789") == ""
}

// CheckTargets refuses targets known to be unsafe from the disk inventory:
// mounted or read-only disks, an unknown /dev path, or the same target used
// twice. Image files (paths outside /dev) remain allowed for scripted tests
// and are checked by sysbackup when the restore starts.
func CheckTargets(disks []sysbackup.BlockDisk, target string, extra map[string]string) error {
	byPath := make(map[string]sysbackup.BlockDisk, len(disks))
	for _, d := range disks {
		byPath[filepath.ToSlash(filepath.Clean(d.Path))] = d
	}
	seen := map[string]string{}
	check := func(source, path string) error {
		path = strings.TrimSpace(path)
		if path == "" {
			return fmt.Errorf("the target for disk %s is empty", source)
		}
		path = filepath.ToSlash(filepath.Clean(path))
		if other, ok := seen[path]; ok {
			return fmt.Errorf("%s is the target of disks %s and %s; each disk needs its own target", path, other, source)
		}
		seen[path] = source
		if d, ok := byPath[path]; ok {
			if d.ReadOnly {
				return fmt.Errorf("%s is read-only", path)
			}
			if d.InUse() {
				return fmt.Errorf("%s is in use (%s); choose an empty disk", path, strings.Join(d.Mounts, ", "))
			}
			return nil
		}
		if strings.HasPrefix(path, "/dev/") {
			return fmt.Errorf("%s is not a whole disk listed by lsblk", path)
		}
		return nil
	}
	if err := check("the system disk", target); err != nil {
		return err
	}
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := check(name, extra[name]); err != nil {
			return err
		}
	}
	return nil
}

// RestoreRequest describes an offline Linux system restore.
type RestoreRequest struct {
	Target           string
	Disk             string
	Disks            map[string]string
	NewHardware      bool
	RebuildInitramfs bool
	Log              func(string)
	Progress         func(string, *restorer.Stats)
}

// Restore checks the target against the live disk list and runs the same
// sysbackup restore as an agent. It does not touch a console or database.
func Restore(ctx context.Context, r *repo.Repository, sn *repo.Snapshot, req RestoreRequest) (*sysbackup.RestoreResult, error) {
	if r == nil || sn == nil {
		return nil, errors.New("repository and snapshot are required")
	}
	if sn.System == nil {
		return nil, fmt.Errorf("snapshot %s is not a system backup", sn.ID.Short())
	}
	disks, err := sysbackup.ListDisks(ctx)
	if err != nil {
		return nil, err
	}
	if err := CheckTargets(disks, req.Target, req.Disks); err != nil {
		return nil, err
	}
	return sysbackup.Restore(ctx, r, sn, sysbackup.RestoreOptions{
		Target: req.Target, Disk: req.Disk, Disks: req.Disks,
		NewHardware: req.NewHardware, RebuildInitramfs: req.RebuildInitramfs,
		Log: req.Log, Progress: req.Progress,
	})
}

// NewestTime is the time of the newest system snapshot, if there is one.
func NewestTime(snaps []*repo.Snapshot) time.Time {
	if len(snaps) == 0 {
		return time.Time{}
	}
	return snaps[0].Time
}
