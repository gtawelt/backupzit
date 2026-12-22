package sysbackup

import (
	"errors"
	"fmt"
	"strings"

	"github.com/max-zit/backupzit/internal/restorer"
)

// RestoreOptions control a system restore.
type RestoreOptions struct {
	// Target is the disk to overwrite: a block device (/dev/sdb), a logical
	// volume or a disk image file. Everything on it is lost.
	Target string
	// Disk selects the source disk by name (default: the disk with /).
	Disk string
	// Disks restores further disks of the backup at the same time: source
	// disk name (sdc) to its target. Disks of the backup restored neither
	// here nor as Disk are left out: their file systems are not created,
	// their files not restored, and their fstab entries get "nofail" so
	// the system boots without them.
	Disks map[string]string
	// NewHardware adapts the restored system to a different machine: network
	// settings bound to the old MAC addresses are changed to match any
	// wired interface, and the initramfs of dracut systems is rebuilt.
	NewHardware bool
	// DisableAgent keeps the BackupZit agent of the restored system from
	// starting with the identity of the original machine (for copies that
	// run next to it); it can be enrolled as a new machine.
	DisableAgent bool
	// RebuildInitramfs regenerates the initramfs with all drivers (dracut
	// --no-hostonly), needed when moving a RHEL-like system to different
	// hardware.
	RebuildInitramfs bool
	Log              func(string)
	Progress         func(path string, s *restorer.Stats)
}

// RestoreResult describes the restored system.
type RestoreResult struct {
	Target      string   `json:"target"`
	Partitions  int      `json:"partitions"`
	FileSystems []string `json:"file_systems"`
	Files       uint64   `json:"files"`
	Bytes       uint64   `json:"bytes"`
	Boot        string   `json:"boot"`
	Notes       []string `json:"notes,omitempty"`
	// Errors lists files that could not be restored. Restore still returns
	// a nil error for them (the disk layout and the other files are in
	// place); Err turns them into one.
	Errors []string `json:"errors,omitempty"`
}

// ErrIncomplete marks a system restore that recreated the disks but could
// not restore every file. Commands exit with recovery.ExitIncomplete for it,
// like an image restore whose data was written while a later step failed:
// scripts can tell it from success and from failure.
var ErrIncomplete = errors.New("the restored system may be incomplete")

// Err reports a restore that finished with file errors (wrapping
// ErrIncomplete): the restored system may be incomplete, so a command must
// not report it as a success. It is nil for a complete restore and for a
// nil result.
func (r *RestoreResult) Err() error {
	if r == nil || len(r.Errors) == 0 {
		return nil
	}
	return fmt.Errorf("system restore finished with %d errors: %w", len(r.Errors), ErrIncomplete)
}

// systemPaths names the files in restore errors as the restored system
// sees them (/srv/big.bin), not below the temporary folder the restore
// mounted it on: the administrator looks for them there.
func systemPaths(mnt string, errs []string) []string {
	mnt = strings.TrimSuffix(mnt, "/")
	if mnt == "" {
		return errs
	}
	out := make([]string, len(errs))
	for i, e := range errs {
		if rest, ok := strings.CutPrefix(e, mnt+"/"); ok {
			e = "/" + rest
		}
		out[i] = e
	}
	return out
}
