package server

import (
	"context"
	"sync"
)

const (
	checkBackupJobs      = "Backup jobs"
	checkAgents          = "Agents"
	checkStorage         = "Storage"
	checkRestoreTests    = "Restore tests"
	checkVirtualMachines = "Virtual machines (Proxmox VE, Hyper-V, VMware)"
	checkSnapshots       = "Snapshot"
	checkReadiness       = "Recovery readiness"
)

// dashboardChecks records the parts of the dashboard check that could not be
// read. An empty attention list only means "healthy" when every part ran.
type dashboardChecks struct {
	mu         sync.Mutex
	incomplete map[string]struct{}
}

type dashboardChecksKey struct{}

func withDashboardChecks(ctx context.Context) (context.Context, *dashboardChecks) {
	c := &dashboardChecks{}
	return context.WithValue(ctx, dashboardChecksKey{}, c), c
}

// noteDashboardCheck marks a failed check for the request in ctx. Other
// callers of the same store helpers have no tracker and are unaffected.
func noteDashboardCheck(ctx context.Context, area string) {
	c, _ := ctx.Value(dashboardChecksKey{}).(*dashboardChecks)
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.incomplete == nil {
		c.incomplete = map[string]struct{}{}
	}
	c.incomplete[area] = struct{}{}
	c.mu.Unlock()
}

// areas returns the failed parts in a stable order for the banner.
func (c *dashboardChecks) areas() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	order := []string{
		checkBackupJobs,
		checkAgents,
		checkStorage,
		checkRestoreTests,
		checkVirtualMachines,
		checkSnapshots,
		checkReadiness,
	}
	inOrder := map[string]bool{}
	out := make([]string, 0, len(c.incomplete))
	for _, area := range order {
		if _, ok := c.incomplete[area]; ok {
			out = append(out, area)
			inOrder[area] = true
		}
	}
	// Keep an unexpected future area visible rather than silently dropping it.
	for area := range c.incomplete {
		if inOrder[area] {
			continue
		}
		out = append(out, area)
	}
	return out
}
