package server

import (
	"testing"
	"time"
)

func TestProtectionSeparatesCoverageBackupsAndRestoreTests(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	old := now.Add(-90 * 24 * time.Hour)
	recent := now.Add(-time.Hour)
	stale := now.Add(-20 * 24 * time.Hour)
	jobs := []Job{
		{ID: 1, Kind: JobFiles, AgentID: 1, Enabled: true},
		{ID: 2, Kind: JobFiles, AgentID: 2, Enabled: false},
		{ID: 3, Kind: JobCopy, AgentID: 2, Enabled: true},
		{ID: 4, Kind: JobVM, AgentID: 2, Enabled: true},
	}
	cov := map[int64]*JobCoverage{
		1: {LastOK: &old},
		2: {LastOK: &recent},
		3: {LastOK: &recent},
		4: {Unit: "VM", Items: []string{"web"}, LastOK: &recent},
	}
	agents := []Agent{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4, Recovery: true}}
	tests := map[int64]*RestoreTestInfo{
		1: {LastOKAt: &recent},
		2: {LastOKAt: &recent}, // disabled job
		3: {LastOKAt: &recent}, // a tested copy still proves restorability
		4: {LastOKAt: &stale},
	}
	x := RestoreTestSettings{Enabled: true, Every: "weekly"}

	p := protectionFrom(jobs, cov, agents, tests, x, now)
	if p.AgentsCovered != 2 {
		t.Errorf("agents covered by an enabled non-copy job = %d, want 2", p.AgentsCovered)
	}
	// A disabled job still has usable backups; it just does not count as
	// coverage for a future backup.
	if p.Machines != 2 || p.VMs != 1 {
		t.Errorf("backup evidence machines=%d VMs=%d, want 2 and 1", p.Machines, p.VMs)
	}
	if !p.RestoreTestsEnabled || p.RestoreTested != 2 {
		t.Errorf("restore evidence enabled=%v tested=%d, want true and 2", p.RestoreTestsEnabled, p.RestoreTested)
	}
}

func TestRPOSummaryCountsJobsWithoutRPO(t *testing.T) {
	r := RPOSummary{Enabled: 5, Jobs: 2, Met: 1}
	if got := r.NotConfigured(); got != 3 {
		t.Fatalf("NotConfigured() = %d, want 3", got)
	}
}
