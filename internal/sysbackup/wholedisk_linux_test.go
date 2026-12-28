package sysbackup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

// Disks of a VM often carry a file system without a partition table
// (bzt-linux: /data as ext4 on the whole of sdc). Such a disk is recorded
// as table "none" with one partition 0; a data disk that cannot be
// recorded at all is left out with a warning instead of failing the
// backup, and its files are still backed up.
const lsblkWhole = `{"blockdevices":[
 {"name":"sda","path":"/dev/sda","type":"disk","size":8589934592,"fstype":"ext4","uuid":"11111111-1111-1111-1111-111111111111","pttype":null,"mountpoints":["/"],"log-sec":512,"fsused":2000000000},
 {"name":"sdb","path":"/dev/sdb","type":"disk","size":2147483648,"fstype":"ext4","uuid":"22222222-2222-2222-2222-222222222222","pttype":null,"mountpoints":[null],"log-sec":512},
 {"name":"sdc","path":"/dev/sdc","type":"disk","size":12884901888,"fstype":"ext4","uuid":"33333333-3333-3333-3333-333333333333","label":"data","pttype":null,"mountpoints":["/data"],"log-sec":512,"fsused":1000000},
 {"name":"sdd","path":"/dev/sdd","type":"disk","size":1073741824,"pttype":"atari","mountpoints":[null],"log-sec":512,
  "children":[{"name":"sdd1","path":"/dev/sdd1","type":"part","size":1073741824,"fstype":"ext4","mountpoints":["/old"]}]},
 {"name":"sde","path":"/dev/sde","type":"disk","size":1073741824,"fstype":"crypto_LUKS","pttype":null,"mountpoints":[null],"log-sec":512,
  "children":[{"name":"secure","path":"/dev/mapper/secure","type":"crypt","size":1056964608,"fstype":"xfs","mountpoints":["/secure"]}]},
 {"name":"sdf","path":"/dev/sdf","type":"disk","size":1073741824,"fstype":"swap","uuid":"44444444-4444-4444-4444-444444444444","pttype":null,"mountpoints":["[SWAP]"],"log-sec":512}
]}`

func stubCommands(t *testing.T) {
	t.Helper()
	old := command
	command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return nil, errors.New(name + " not available in the test")
	}
	t.Cleanup(func() { command = old })
}

func TestCaptureWholeDisks(t *testing.T) {
	stubCommands(t)
	devs, err := parseLsblk([]byte(lsblkWhole))
	if err != nil {
		t.Fatal(err)
	}
	lay := &repo.SystemLayout{}
	if _, _, err := captureDisks(context.Background(), nil, lay, devs); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range lay.Disks {
		names = append(names, d.Name)
		if d.Table != "none" || len(d.Partitions) != 1 || d.Partitions[0].Number != 0 || d.Partitions[0].Size != d.Size {
			t.Errorf("disk %s: %+v", d.Name, d)
		}
	}
	// sdf holds no mounted file system: not part of the system (as before).
	if !slices.Equal(names, []string{"sda", "sdc"}) {
		t.Errorf("disks %q, want sda and sdc", names)
	}
	if len(lay.FileSystems) != 2 || lay.FileSystems[1].Device != "sdc" || lay.FileSystems[1].MountPoint != "/data" || lay.FileSystems[1].Label != "data" {
		t.Errorf("file systems %+v", lay.FileSystems)
	}
	if lay.RootDisk() != "sda" || lay.DiskOf("sdc") != "sdc" {
		t.Errorf("root disk %q, disk of sdc %q", lay.RootDisk(), lay.DiskOf("sdc"))
	}
	if !slices.Equal(lay.FilesOnly, []string{"/old", "/secure"}) {
		t.Errorf("files only %q", lay.FilesOnly)
	}
	if len(lay.Warnings) != 2 || !strings.Contains(lay.Warnings[0], `partition table "atari"`) || !strings.Contains(lay.Warnings[1], "LUKS") {
		t.Errorf("warnings %q", lay.Warnings)
	}
	if err := checkLayout(lay); err != nil {
		t.Errorf("captured layout refused: %v", err)
	}
}

// The disk with / must be recorded: without it there is nothing to restore.
func TestCaptureRootOnUnsupportedDisk(t *testing.T) {
	stubCommands(t)
	devs, err := parseLsblk([]byte(`{"blockdevices":[{"name":"sda","path":"/dev/sda","type":"disk","size":1073741824,"pttype":"atari",
		"children":[{"name":"sda1","path":"/dev/sda1","type":"part","size":1073741824,"fstype":"ext4","mountpoints":["/"]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := captureDisks(context.Background(), nil, &repo.SystemLayout{}, devs); err == nil || !strings.Contains(err.Error(), "atari") {
		t.Errorf("err = %v, want the unsupported table", err)
	}
}

func TestCheckLayoutWholeDisk(t *testing.T) {
	good := func() *repo.SystemLayout {
		return &repo.SystemLayout{Disks: []repo.SystemDisk{{Name: "sdc", Table: "none", Size: 1 << 30,
			Partitions: []repo.SystemPartition{{Number: 0, Size: 1 << 30, Content: "fs"}}}}}
	}
	if err := checkLayout(good()); err != nil {
		t.Fatalf("good layout refused: %v", err)
	}
	for name, change := range map[string]func(l *repo.SystemLayout){
		"two partitions": func(l *repo.SystemLayout) {
			l.Disks[0].Partitions = append(l.Disks[0].Partitions, repo.SystemPartition{Number: 1})
		},
		"number 1":          func(l *repo.SystemLayout) { l.Disks[0].Partitions[0].Number = 1 },
		"offset":            func(l *repo.SystemLayout) { l.Disks[0].Partitions[0].Start = 4096 },
		"raw blocks":        func(l *repo.SystemLayout) { l.Disks[0].Partitions[0].Raw = []repo.ID{{}} },
		"unknown table":     func(l *repo.SystemLayout) { l.Disks[0].Table = "atari" },
		"gpt with number 0": func(l *repo.SystemLayout) { l.Disks[0].Table = "gpt" },
	} {
		l := good()
		change(l)
		if err := checkLayout(l); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFstabNofail(t *testing.T) {
	in := "# /etc/fstab\n" +
		"UUID=1111 /     ext4 errors=remount-ro 0 1\n" +
		"UUID=3333\t/data\text4\tdefaults\t0\t2\n" +
		"/dev/sdf none swap sw 0 0\n" +
		"/dev/mapper/vg--data-lv /srv xfs defaults,nofail 0 0\n" +
		"LABEL=old /old ext4 defaults 0 2\n"
	skip := []repo.SystemFS{
		{Device: "sdc", UUID: "3333", MountPoint: "/data"},
		{Device: "sdf", Type: "swap"},
		{Device: "vg-data/lv", MountPoint: "/srv"},
		{MountPoint: "/old"},
	}
	out, changed := fstabNofail(in, skip)
	want := "# /etc/fstab\n" +
		"UUID=1111 /     ext4 errors=remount-ro 0 1\n" +
		"UUID=3333\t/data\text4\tdefaults,nofail\t0\t2\n" +
		"/dev/sdf none swap sw,nofail 0 0\n" +
		"/dev/mapper/vg--data-lv /srv xfs defaults,nofail 0 0\n" +
		"LABEL=old /old ext4 defaults,nofail 0 2\n"
	if out != want {
		t.Errorf("fstab:\n%s\nwant:\n%s", out, want)
	}
	if !slices.Equal(changed, []string{"/data", "swap /dev/sdf", "/old"}) {
		t.Errorf("changed %q", changed)
	}
}

// Only the restored file systems get files; the mount points of the
// others stay empty folders.
func TestFileSelection(t *testing.T) {
	lay := &repo.SystemLayout{
		Disks: []repo.SystemDisk{
			{Name: "sda", Table: "none", Partitions: []repo.SystemPartition{{Content: "fs"}}},
			{Name: "sdc", Table: "none", Partitions: []repo.SystemPartition{{Content: "fs"}}},
		},
		FileSystems: []repo.SystemFS{{Device: "sda", MountPoint: "/"}, {Device: "sdc", MountPoint: "/data"}},
		FilesOnly:   []string{"/old"},
	}
	job := func(disks ...string) *restoreJob {
		j := &restoreJob{lay: lay}
		for _, n := range disks {
			d := &lay.Disks[slices.IndexFunc(lay.Disks, func(d repo.SystemDisk) bool { return d.Name == n })]
			j.disks = append(j.disks, &targetDisk{j: j, disk: d, dev: "/dev/x" + n, parts: map[int]repo.SystemPartition{0: d.Partitions[0]}})
		}
		return j
	}
	inc, exc := job("sda").fileSelection()
	if inc != nil || len(exc) != 2 || !slices.Equal(exc[0], []string{"data"}) || !slices.Equal(exc[1], []string{"old"}) {
		t.Errorf("root only: include %q exclude %q", inc, exc)
	}
	inc, exc = job("sdc").fileSelection()
	if len(inc) != 1 || !slices.Equal(inc[0], []string{"data"}) || len(exc) != 1 {
		t.Errorf("data only: include %q exclude %q", inc, exc)
	}
	if job("sdc").rootRestored() || !job("sda", "sdc").rootRestored() {
		t.Error("rootRestored")
	}
}
