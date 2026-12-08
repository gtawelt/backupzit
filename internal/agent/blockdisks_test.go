package agent

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"

	"github.com/max-zit/backupzit/internal/sysbackup"
)

// The Linux disk list goes to the console when it changes or with the
// inventory; the recovery screen hears of changes after the first list.
func TestBlockDiskReport(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	disks := []sysbackup.BlockDisk{{Name: "sda", Path: "/dev/sda", Size: 1 << 30}}
	old := listBlockDisks
	listBlockDisks = func(context.Context) ([]sysbackup.BlockDisk, error) { return disks, nil }
	t.Cleanup(func() { listBlockDisks = old })
	var changed [][]sysbackup.BlockDisk
	a := &Agent{OnDisksChanged: func(d []sysbackup.BlockDisk) { changed = append(changed, d) }}
	ctx := context.Background()
	sent := func(b json.RawMessage) {
		if b != nil {
			a.blockDisksSent = b
		}
	}
	b := a.blockDiskReport(ctx, false)
	if b == nil {
		t.Fatal("first list not sent")
	}
	sent(b)
	if b := a.blockDiskReport(ctx, false); b != nil {
		t.Errorf("unchanged list sent again: %s", b)
	}
	if b := a.blockDiskReport(ctx, true); b == nil {
		t.Error("list not sent with the inventory")
	}
	if len(changed) != 0 {
		t.Fatalf("change reported without a change: %v", changed)
	}
	disks = append(disks, sysbackup.BlockDisk{Name: "sdb", Path: "/dev/sdb", Size: 2 << 30})
	b = a.blockDiskReport(ctx, false)
	var got []sysbackup.BlockDisk
	if json.Unmarshal(b, &got) != nil || len(got) != 2 {
		t.Fatalf("changed list: %s", b)
	}
	if len(changed) != 1 || len(changed[0]) != 2 {
		t.Errorf("change callbacks: %v", changed)
	}
	// Not sent (the poll failed): sent again, but the screen shows it once.
	if a.blockDiskReport(ctx, false) == nil || len(changed) != 1 {
		t.Errorf("after a failed poll: callbacks %d", len(changed))
	}
	// No lsblk: nothing is sent.
	listBlockDisks = func(context.Context) ([]sysbackup.BlockDisk, error) { return nil, context.Canceled }
	if b := a.blockDiskReport(ctx, true); b != nil {
		t.Errorf("sent %s without a disk list", b)
	}
}
