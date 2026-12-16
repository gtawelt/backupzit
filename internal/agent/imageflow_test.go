package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/repo"
)

// imageFlowRepo is a local repository holding one image snapshot (disk 0,
// partition 3 with unreadable bytes) and returns it open.
func imageFlowRepo(t *testing.T) (*repo.Repository, repo.ID) {
	t.Helper()
	ctx := context.Background()
	be, err := backend.OpenLocal(filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("pw"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	tree, err := r.SaveTree(ctx, &repo.Tree{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	sn := &repo.Snapshot{
		Time: time.Now().UTC(), Hostname: "h", Tree: tree,
		Images: []repo.DiskImage{{
			Number: 0, Style: "gpt", SectorSize: 512,
			Partitions: []repo.PartitionImage{{Number: 3, Included: true, UnreadableBytes: 2048}},
		}},
	}
	id, err := r.SaveSnapshot(ctx, sn)
	if err != nil {
		t.Fatal(err)
	}
	return r, id
}

func TestImageIndex(t *testing.T) {
	empty := &repo.Snapshot{}
	if _, err := ImageIndex(empty, -1); err == nil || !strings.Contains(err.Error(), "is not an image backup") {
		t.Errorf("no images: %v", err)
	}
	two := &repo.Snapshot{Images: []repo.DiskImage{{Number: 0}, {Number: 2}}}
	if _, err := ImageIndex(two, -1); err == nil || !strings.Contains(err.Error(), "holds disks 0, 2") || !strings.Contains(err.Error(), "--source-disk") {
		t.Errorf("multi-disk without choice: %v", err)
	}
	if idx, err := ImageIndex(two, 2); err != nil || idx != 1 {
		t.Errorf("choose disk 2: idx %d, err %v", idx, err)
	}
	if _, err := ImageIndex(two, 9); err == nil || !strings.Contains(err.Error(), "has no disk 9") {
		t.Errorf("unknown disk: %v", err)
	}
	one := &repo.Snapshot{Images: []repo.DiskImage{{Number: 5}}}
	if idx, err := ImageIndex(one, -1); err != nil || idx != 0 {
		t.Errorf("single disk: idx %d, err %v", idx, err)
	}
}

// OpenImageVolume keeps the old refusal texts and warns (via the callback)
// about a partition the disk could not be read completely.
func TestOpenImageVolume(t *testing.T) {
	ctx := context.Background()
	r, id := imageFlowRepo(t)
	ref := id.String()

	if _, _, _, err := OpenImageVolume(ctx, r, ref, -1, 9, nil); err == nil || !strings.Contains(err.Error(), "image has no partition 9") {
		t.Errorf("missing partition: %v", err)
	}
	var warnings []string
	_, p, _, err := OpenImageVolume(ctx, r, ref, -1, 3, func(s string) { warnings = append(warnings, s) })
	// Opening the volume of the fabricated partition fails (no stored
	// data); the warning about unreadable bytes must still have fired.
	if err == nil && p == nil {
		t.Fatal("expected a partition or an error")
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "partition 3 has") || !strings.Contains(warnings[0], "could not read") {
		t.Errorf("unreadable warning: %q (err %v)", warnings, err)
	}
}

// The restore flow refuses a non-image snapshot and an unknown target disk
// with the command's error texts, before announcing any restore.
func TestImageRestoreFlowRefusals(t *testing.T) {
	ctx := context.Background()
	r, id := imageFlowRepo(t)

	old := listDisksForRestore
	t.Cleanup(func() { listDisksForRestore = old })
	listDisksForRestore = func() ([]imaging.Disk, error) { return nil, nil }

	var announced []string
	opts := ImageRestoreOptions{
		Ref: id.String(), SourceDisk: -1, TargetDisk: 99, Delta: "auto",
		Announce: func(s string) { announced = append(announced, s) },
	}
	if _, err := ImageRestoreFlow(ctx, r, opts); err == nil || !strings.Contains(err.Error(), "target disk 99 not found") {
		t.Fatalf("unknown target: %v", err)
	}
	if len(announced) != 0 {
		t.Fatalf("announced %q before refusal", announced)
	}

	// A bogus delta mode is refused when the flow parses it (after loading
	// the snapshot, before listing disks), as the command did.
	opts.Delta = "bogus"
	if _, err := ImageRestoreFlow(ctx, r, opts); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("bogus delta: %v", err)
	}
}
