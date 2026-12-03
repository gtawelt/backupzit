package sysbackup

import "testing"

// Without an FSUSED column the used size comes from statfs of the mount point.
func TestFillUsed(t *testing.T) {
	dir := t.TempDir()
	devs := []lsblkDev{{Name: "sda", Children: []lsblkDev{{Name: "sda1", MountPoint: &dir}}}}
	fillUsed(devs)
	if devs[0].Children[0].FSUsed == 0 {
		t.Error("the used size was not filled in")
	}
	// A value lsblk gave is kept.
	given := lsblkDev{Name: "sdb1", FSUsed: 42, MountPoint: &dir}
	l := []lsblkDev{given}
	fillUsed(l)
	if l[0].FSUsed != 42 {
		t.Errorf("used size changed to %d", l[0].FSUsed)
	}
}
