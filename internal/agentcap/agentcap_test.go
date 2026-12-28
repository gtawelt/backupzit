package agentcap

import "testing"

func TestParse(t *testing.T) {
	for _, s := range []string{"0.65.0", "v0.65.0", "0.65.0-legacy", "10.0.14393", "0.65.0-beta.2 x"} {
		if _, ok := Parse(s); !ok {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"", "0.65", "legacy", "x.1.2"} {
		if _, ok := Parse(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestCompare(t *testing.T) {
	if !Newer("0.65.0", "0.64.3") || Newer("0.64.3", "0.65.0") || Newer("0.65.0", "0.65.0") {
		t.Error("Newer is wrong")
	}
	if !Newer("0.66.0-legacy", "0.65.0") || Newer("0.65.0", "0.66.0-legacy") {
		t.Error("Newer ignores the suffix wrongly")
	}
	// An unparsable version is the oldest there is, as the release
	// comparisons always treated it.
	if !Newer("0.1.0", "nonsense") || Newer("nonsense", "0.1.0") {
		t.Error("an unparsable version must count as the oldest")
	}
	if !Has("0.65.0", Relay) || Has("0.60.0", Relay) {
		t.Error("Has is wrong")
	}
	if !Has("0.61.0", Relay) {
		t.Error("exactly the gated version has the feature")
	}
	if Has("not a version", Relay) {
		t.Error("an unparsable version has no features")
	}
	if !Has("0.61.0-legacy", Relay) {
		t.Error("the suffix must not matter")
	}
	// Older refuses only what a version proves: a test agent gets
	// everything.
	if !Older("0.58.0", KeepGuest) || Older("0.59.0", KeepGuest) || Older("test", KeepGuest) {
		t.Error("Older is wrong")
	}
	if Older("0.58", KeepGuest) {
		t.Error("a version without three parts proves nothing")
	}
}

// TestGatesWellFormed keeps the table usable: every gate names a real
// three-part version, and the table stays ordered oldest first.
func TestGatesWellFormed(t *testing.T) {
	var last Version
	first := true
	for _, gate := range []string{AllDisks, M365, M365PIM, AgentLog, M365Exclude, RepoCheck, ParallelRuns, Uninstall, RepoScan, UserPatterns, AppConsistent, ExcludeDisks, AgentInventory, RepoRepair, ProxyParts, LeftoverLedger, VMwareProbe, NoQuiesce, KeepGuest, IndexRepair, TargetTest, Relay, FingerprintProbe, YearlyRetention, StdinCode, VSSMode, ImageExclude, RepairFromCopy, SnapshotDelete, SystemDisks, VMwareDiskExclude} {
		v, ok := Parse(gate)
		if !ok {
			t.Fatalf("gate %q does not parse", gate)
		}
		if !first && v.Less(last) {
			t.Errorf("gate %q is out of order (older than the previous one)", gate)
		}
		last, first = v, false
	}
}

func TestNewerForkSerial(t *testing.T) {
	if !Newer("0.71.2-gtawelt.2", "0.71.2-gtawelt.1") || Newer("0.71.2-gtawelt.1", "0.71.2-gtawelt.2") || Newer("0.71.2-gtawelt.1", "0.71.2-gtawelt.1") {
		t.Error("fork serial ordering is wrong")
	}
	if !Newer("0.71.2-gtawelt.1", "0.71.1") || Newer("0.71.1", "0.71.2-gtawelt.1") {
		t.Error("a fork release must order by its base version first")
	}
	for _, gate := range []string{CopyRetention, M365Restore, M365ExcludeOneDrive} {
		if Has("0.80.0-gtawelt.1", gate) || !Has("0.83.0-gtawelt.1", gate) || !Has("0.83.0", gate) {
			t.Errorf("gate %s: the first 0.80 fork release lacks the feature, 0.83 has it", gate)
		}
	}
	if !Has("0.72.0-gtawelt.1", VMwareDiskExclude) || Has("0.72.0", VMwareDiskExclude) {
		t.Error("the VMware disk gate must not accept the official 0.72 agent")
	}
}
