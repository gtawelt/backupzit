package linuxrecovery

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/sysbackup"
)

func recoveryID(n byte) repo.ID {
	var id repo.ID
	b := sha256.Sum256([]byte{n})
	copy(id[:], b[:])
	return id
}

func TestSystemSnapshotsFiltersAndSorts(t *testing.T) {
	older := &repo.Snapshot{ID: recoveryID(1), Time: time.Unix(100, 0), System: &repo.SystemLayout{}}
	newer := &repo.Snapshot{ID: recoveryID(2), Time: time.Unix(200, 0), System: &repo.SystemLayout{}}
	image := &repo.Snapshot{ID: recoveryID(3), Time: time.Unix(300, 0), Images: []repo.DiskImage{{}}}
	got := systemSnapshotsOf([]*repo.Snapshot{older, image, newer, nil})
	if len(got) != 2 || got[0] != newer || got[1] != older {
		t.Fatalf("system snapshots = %+v", got)
	}
}

func TestSelectSystemSnapshot(t *testing.T) {
	older := &repo.Snapshot{ID: recoveryID(1), Time: time.Unix(100, 0), System: &repo.SystemLayout{}}
	newer := &repo.Snapshot{ID: recoveryID(2), Time: time.Unix(200, 0), System: &repo.SystemLayout{}}
	snaps := []*repo.Snapshot{older, newer}
	if sn, err := SelectSystemSnapshot(snaps, "latest"); err != nil || sn != newer {
		t.Fatalf("latest: %v, %v", sn, err)
	}
	if sn, err := SelectSystemSnapshot(snaps, newer.ID.Short()); err != nil || sn != newer {
		t.Fatalf("short id: %v, %v", sn, err)
	}
	if _, err := SelectSystemSnapshot(snaps, "ffffffffffff"); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
	if _, err := SelectSystemSnapshot(nil, "latest"); !errors.Is(err, ErrNoSystemSnapshots) {
		t.Fatalf("empty: %v", err)
	}
}

func TestCheckTargetsAndUsableTargets(t *testing.T) {
	disks := []sysbackup.BlockDisk{
		{Name: "sda", Path: "/dev/sda", Mounts: []string{"/"}},
		{Name: "sdb", Path: "/dev/sdb", ReadOnly: true},
		{Name: "sdc", Path: "/dev/sdc"},
		{Name: "fd0", Path: "/dev/fd0", Size: 4 << 10},
	}
	if got := UsableTargets(disks); len(got) != 1 || got[0].Path != "/dev/sdc" {
		t.Fatalf("usable = %+v", got)
	}
	if err := CheckTargets(disks, "/dev/sdc", nil); err != nil {
		t.Fatalf("empty disk refused: %v", err)
	}
	if err := CheckTargets(disks, "/dev/sda", nil); err == nil {
		t.Fatal("mounted disk accepted")
	}
	if err := CheckTargets(disks, "/dev/sdb", nil); err == nil {
		t.Fatal("read-only disk accepted")
	}
	if err := CheckTargets(disks, "/dev/sdz", nil); err == nil {
		t.Fatal("unknown device accepted")
	}
	if err := CheckTargets(disks, "/dev/sdc", map[string]string{"sdd": "/dev/sdc"}); err == nil {
		t.Fatal("same target accepted twice")
	}
	if err := CheckTargets(disks, "restore.img", nil); err != nil {
		t.Fatalf("image file refused: %v", err)
	}
}

func TestIsFloppy(t *testing.T) {
	for name, want := range map[string]bool{"fd0": true, "fd12": true, "fd": false, "fdx": false, "sda": false, "nvme0n1": false} {
		if got := isFloppy(name); got != want {
			t.Errorf("isFloppy(%q) = %v", name, got)
		}
	}
}
