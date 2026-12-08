package sysbackup

import (
	"context"
	"strings"
	"sync"
)

// inventoryCols are the lsblk columns ListDisks asks for, read once from
// lsblk --help: the agent lists the disks at every poll.
var inventoryCols = sync.OnceValue(func() string {
	help, _ := command(context.Background(), "lsblk", "--help")
	return strings.Join(lsblkPick(help, lsblkInventory), ",")
})

// ListDisks returns the disks of this machine (lsblk), for the console's
// system restore target pickers.
func ListDisks(ctx context.Context) ([]BlockDisk, error) {
	out, err := command(ctx, "lsblk", "-J", "-b", "-o", inventoryCols())
	if err != nil {
		return nil, err
	}
	return parseInventory(out)
}
