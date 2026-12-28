package runs

import (
	"strings"
	"testing"
)

func TestBuildOnceInsert(t *testing.T) {
	jobID, targetID, hostID := int64(3), int64(4), int64(5)
	otherAgent := int64(1)
	repoURL := "s3://example/repo"
	query, args := buildOnceInsert(
		Spec{AgentID: 2, JobID: &jobID, Kind: "repo-repair", Trigger: "manual", RepoURL: repoURL, TargetID: &targetID, SourceRepoURL: "source"},
		Conflict{AgentID: &otherAgent, JobID: &jobID, Kinds: []string{"repo-check", "repo-repair"}, TargetID: &targetID, RepoURL: &repoURL, VMwareHost: &hostID, MatchVMwareHost: true},
	)
	for _, want := range []string{
		"NOT EXISTS (SELECT 1 FROM runs WHERE status IN ('queued','running')",
		"agent_id=$33", "job_id=$34", "kind=ANY($35)", "target_id=$36", "repo_url=$37", "vmware_host_id=$38",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query misses %q:\n%s", want, query)
		}
	}
	if len(args) != 38 {
		t.Fatalf("args = %d, want 38", len(args))
	}
	if paths, ok := args[7].([]string); !ok || paths == nil {
		t.Fatalf("nil paths must become an empty array, got %#v", args[7])
	}
	if args[12] != "source" {
		t.Fatalf("source repo URL = %#v", args[12])
	}
}

func TestBuildOnceInsertNullHost(t *testing.T) {
	agentID := int64(2)
	query, args := buildOnceInsert(
		Spec{AgentID: agentID, Kind: "leftover-cleanup", Trigger: "manual"},
		Conflict{AgentID: &agentID, Kinds: []string{"leftover-cleanup"}, MatchVMwareHost: true},
	)
	if !strings.Contains(query, "vmware_host_id IS NULL") {
		t.Fatalf("nil host must match NULL:\n%s", query)
	}
	if len(args) != 34 {
		t.Fatalf("args = %d, want 34", len(args))
	}
}

func TestBuildOnceInsertInstant(t *testing.T) {
	run := int64(7)
	query, args := buildOnceInsert(Spec{AgentID: 2, Kind: "vm-instant-finish"},
		Conflict{Kinds: []string{"vm-instant-finish", "vm-instant-discard"}, InstantRun: &run})
	for _, want := range []string{"kind=ANY($33) AND vm_restore->>'instant_run'=$34)", "AND EXISTS (SELECT 1 FROM runs WHERE id=$35 AND details->>'state'='running')"} {
		if !strings.Contains(query, want) {
			t.Errorf("query misses %q:\n%s", want, query)
		}
	}
	if len(args) != 35 || args[33] != "7" || args[34] != run {
		t.Fatalf("args = %#v", args[32:])
	}
}

func TestBuildInsert(t *testing.T) {
	jobID, targetID := int64(3), int64(4)
	imgDisk := 2
	query, args := buildInsert(Spec{
		AgentID: 1, JobID: &jobID, Kind: "restore", Trigger: "manual", TargetID: &targetID,
		Paths: []string{"a"}, SnapshotID: "snap", RestoreTarget: "/tmp/out", RestoreVerify: true,
		Excludes: []string{"x"}, ImageDisk: &imgDisk, ImagePartitions: []int{2, 3},
	})
	if strings.Contains(query, "NOT EXISTS") || !strings.HasSuffix(query, "RETURNING id") {
		t.Fatalf("plain insert has the wrong shape:\n%s", query)
	}
	if len(args) != 32 {
		t.Fatalf("args = %d, want 32", len(args))
	}
	if args[13].([]string)[0] != "x" || args[14].(int) != 2 {
		t.Fatalf("excludes/image disk not mapped: %#v %#v", args[13], args[14])
	}
	if args[16] != "/tmp/out" || args[17] != true {
		t.Fatalf("restore fields not mapped: %#v %#v", args[16], args[17])
	}
	if args[18] != "queued" {
		t.Fatalf("empty status must use the queued default, got %#v", args[18])
	}
}
