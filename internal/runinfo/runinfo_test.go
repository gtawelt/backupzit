package runinfo

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

// The run summary counts the VMware disks read through hot-add.
func TestGuestsCountsHotAdd(t *testing.T) {
	sn := &repo.Snapshot{
		Images: []repo.DiskImage{{Partitions: []repo.PartitionImage{{Method: "changed-blocks"}}}, {Partitions: []repo.PartitionImage{{Method: "used-blocks"}}}},
		Guests: []repo.Guest{{Platform: "vmware", Type: "vm", VMID: 1, Name: "web", Disks: []repo.GuestDisk{
			{Key: "scsi0:0", Image: 0, Size: 1 << 30, Via: "hot-add"},
			{Key: "scsi0:1", Image: 1, Size: 1 << 30},
		}}},
	}
	var got struct {
		Guests []GuestSummary `json:"guests"`
	}
	if err := json.Unmarshal(Guests(sn), &got); err != nil || len(got.Guests) != 1 {
		t.Fatalf("summary: %v %+v", err, got)
	}
	if g := got.Guests[0]; g.HotAdd != 1 || g.Changed != 1 || g.Disks != 2 {
		t.Errorf("summary %+v, want 1 hot-add, 1 changed of 2 disks", g)
	}
}

// The summary of a system backup names the file systems and volume groups
// of each disk, for the restore form's disk overview.
func TestSystemDisksContents(t *testing.T) {
	sn := &repo.Snapshot{System: &repo.SystemLayout{OS: "Debian 13", Disks: []repo.SystemDisk{
		{Name: "sda", Model: "Virtual Disk", Size: 64 << 30, Table: "gpt", Partitions: []repo.SystemPartition{
			{Number: 1, Content: "fs"}, {Number: 2, Content: "lvm", VG: "vg0"}}},
		{Name: "sdb", Size: 32 << 30, Table: "none", Partitions: []repo.SystemPartition{{Number: 0, Content: "fs"}}},
		{Name: "sdc", Size: 16 << 30, Table: "dos", Partitions: []repo.SystemPartition{{Number: 1, Content: "lvm", VG: "data"}}},
	}, FileSystems: []repo.SystemFS{
		{Device: "sda1", Type: "vfat", MountPoint: "/boot/efi"},
		{Device: "vg0/root", Type: "ext4", MountPoint: "/"},
		{Device: "sdb", Type: "xfs", MountPoint: "/srv"},
		{Device: "data/lv", Type: "ext4", MountPoint: "/data"},
	}}}
	var got struct {
		System SystemSummary `json:"system"`
	}
	if err := json.Unmarshal(System(sn), &got); err != nil {
		t.Fatal(err)
	}
	d := got.System.Disks
	if len(d) != 3 || !d[0].Root || d[1].Root || d[0].Model != "Virtual Disk" {
		t.Fatalf("%+v", d)
	}
	for i, want := range []string{"sda1 vg0/root", "sdb", "data/lv"} {
		if g := fmt.Sprint(d[i].Devices); g != "["+want+"]" {
			t.Errorf("disk %s devices %s, want [%s]", d[i].Name, g, want)
		}
	}
	if fmt.Sprint(d[0].VGs, d[1].VGs, d[2].VGs) != "[vg0] [] [data]" {
		t.Errorf("vgs %v %v %v", d[0].VGs, d[1].VGs, d[2].VGs)
	}
}
