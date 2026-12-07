package hyperv

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// A cancelled backup keeps the VMs it finished as a restore point and
// names the others; with none finished it saves nothing.
func TestKeepFinished(t *testing.T) {
	be, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(context.Background(), be)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	none := &repo.Snapshot{Time: time.Now()}
	if sn, err := keepFinished(ctx, r, none, []string{"a"}, repo.SnapshotStats{}, time.Now(), r.Stats(), 0, nil); sn != nil || err != context.Canceled {
		t.Fatalf("nothing finished: %v %v", sn, err)
	}

	id, _, err := r.SaveBlob(context.Background(), repo.DataBlob, []byte("disk block"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := r.SaveBlockMap(context.Background(), []repo.ID{id})
	if err != nil {
		t.Fatal(err)
	}
	sn := &repo.Snapshot{Time: time.Now(), Tags: []string{"hyperv"},
		Images: []repo.DiskImage{{Size: 1 << 20, Partitions: []repo.PartitionImage{{BlockSize: 1 << 20, Blocks: 1, StoredBytes: 1 << 20, Maps: ids}}}},
		Guests: []repo.Guest{{Name: "adsrv01", Platform: "hyperv", Disks: []repo.GuestDisk{{Key: "ide0:0", Image: 0}}}}}
	var logged []string
	got, err := keepFinished(ctx, r, sn, []string{"docker", "filesrv"}, repo.SnapshotStats{Files: 1}, time.Now(), r.Stats(), 1<<20,
		func(msg string, kv ...any) { logged = append(logged, msg) })
	if err != context.Canceled || got == nil || got.ID.IsNull() {
		t.Fatalf("finished VM not kept: %v %v %v", got, err, logged)
	}
	loaded, err := r.LoadSnapshot(context.Background(), got.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Guests) != 1 || loaded.Guests[0].Name != "adsrv01" || strings.Join(loaded.Stats.Failed, ",") != "docker,filesrv" ||
		loaded.Stats.BytesRead != 1<<20 || loaded.Stats.Bytes != 1<<20 || !strings.Contains(strings.Join(loaded.Stats.Errors, ";"), "docker: not backed up: the run was cancelled") {
		t.Fatalf("snapshot %+v", loaded)
	}
}
