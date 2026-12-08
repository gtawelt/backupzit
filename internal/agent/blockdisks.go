package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"

	"github.com/max-zit/backupzit/internal/sysbackup"
)

// listBlockDisks reads the disks of a Linux machine; tests replace it.
var listBlockDisks = sysbackup.ListDisks

// blockDiskReport returns the Linux disk list for the console when it
// changed since the last poll or withInventory is set, otherwise nil. The
// console offers these disks as targets of a system restore; a recovery
// agent reports a disk plugged in a moment later at the next poll.
func (a *Agent) blockDiskReport(ctx context.Context, withInventory bool) json.RawMessage {
	if runtime.GOOS != "linux" {
		return nil
	}
	disks, err := listBlockDisks(ctx)
	if err != nil {
		return nil
	}
	b, err := json.Marshal(disks)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	last := a.blockDisksSent
	seen := a.blockDisksSeen
	a.blockDisksSeen = b
	a.mu.Unlock()
	if seen != nil && !bytes.Equal(b, seen) && a.OnDisksChanged != nil {
		a.OnDisksChanged(disks)
	}
	if !withInventory && last != nil && bytes.Equal(b, last) {
		return nil
	}
	return b
}
