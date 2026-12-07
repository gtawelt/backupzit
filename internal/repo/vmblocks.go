package repo

import (
	"errors"
	"fmt"
)

// ValidateVMBlockSizeKiB accepts the three supported VM disk block sizes.
// Zero is the historical default, so existing jobs and agents keep 1 MiB.
func ValidateVMBlockSizeKiB(kib int) error {
	switch kib {
	case 0, 256, 512, 1024:
		return nil
	default:
		return errors.New("VM block size must be 256, 512 or 1024 KiB")
	}
}

// SetVMBlockSizeKiB selects the block size for new virtual disk images in
// this session only. Each image stores its own block size; opening or
// restoring existing backups never depends on this setting.
func (r *Repository) SetVMBlockSizeKiB(kib int) error {
	if err := ValidateVMBlockSizeKiB(kib); err != nil {
		return err
	}
	r.mu.Lock()
	r.vmBlockSizeKiB = kib
	r.mu.Unlock()
	return nil
}

func (r *Repository) VMBlockSizeKiB() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vmBlockSizeKiB == 0 {
		return 1024
	}
	return r.vmBlockSizeKiB
}

// DefaultDiskReaders is how many runs of a virtual disk are read at once
// unless the job says otherwise: changed block tracking reports many small
// areas far apart, and disks, above all arrays and SSDs, answer several
// such reads in the time of one. MaxDiskReaders bounds the setting.
const (
	DefaultDiskReaders = 8
	MaxDiskReaders     = 32
)

// ValidateDiskReaders accepts 0 (automatic) to MaxDiskReaders.
func ValidateDiskReaders(n int) error {
	if n < 0 || n > MaxDiskReaders {
		return fmt.Errorf("disk areas read at once must be 0 (automatic) to %d", MaxDiskReaders)
	}
	return nil
}

// SetDiskReaders selects how many runs of a virtual disk this session reads
// at once (0: DefaultDiskReaders, 1: one after another). It changes only
// the speed of reading, never what is stored.
func (r *Repository) SetDiskReaders(n int) error {
	if err := ValidateDiskReaders(n); err != nil {
		return err
	}
	r.mu.Lock()
	r.diskReaders = n
	r.mu.Unlock()
	return nil
}

func (r *Repository) DiskReaders() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.diskReaders == 0 {
		return DefaultDiskReaders
	}
	return r.diskReaders
}
