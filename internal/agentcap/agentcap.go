// Package agentcap holds the version gates of the agent protocol in one
// place: the first agent version that has a feature, and the one parser
// every comparison uses. The console adapts what it sends and asks for to
// agents still running an older program, and older agents must keep
// working unchanged, so each gate is pinned to the release that
// introduced the feature. A new gate is one line in the table.
package agentcap

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Feature gates, oldest first: the first agent version that has the
// feature.
const (
	// AllDisks images all disks in one job.
	AllDisks = "0.33.7"
	// M365 backs up Microsoft 365.
	M365 = "0.34.0"
	// M365PIM backs up calendars, contacts and SharePoint.
	M365PIM = "0.35.0"
	// AgentLog sends its log to the console.
	AgentLog = "0.38.0"
	// M365Exclude skips excluded accounts and sites.
	M365Exclude = "0.38.0"
	// RepoCheck checks repositories for the console.
	RepoCheck = "0.39.0"
	// ParallelRuns runs several runs at once.
	ParallelRuns = "0.39.0"
	// Uninstall removes itself on the console's request.
	Uninstall = "0.42.7"
	// RepoScan searches its disks for repositories.
	RepoScan = "0.44.0"
	// UserPatterns expands {users} and wildcards in the folders of a
	// files job.
	UserPatterns = "0.45.0"
	// AppConsistent honours AppConsistent (Hyper-V app-consistent
	// checkpoints in the guest); older agents would quietly fall back to
	// crash-consistent ones.
	AppConsistent = "0.48.0"
	// ExcludeDisks honours VMExcludeDisks; older ones would silently back
	// up the excluded disks.
	ExcludeDisks = "0.49.0"
	// AgentInventory sends its inventory on request.
	AgentInventory = "0.54.1"
	// RepoRepair repairs only proven damage (0.55, R-1): 0.54.2 also took
	// out packs that only arrived short.
	RepoRepair = "0.55.0"
	// ProxyParts keeps VMware retention per proxy part; older agents would
	// count the other proxies' backups as their own and remove them.
	ProxyParts = "0.55.0"
	// LeftoverLedger keeps the ledger of leftovers on hypervisors and
	// cleans them up.
	LeftoverLedger = "0.56.0"
	// VMwareProbe runs vmware-probe for the console.
	VMwareProbe = "0.56.0"
	// NoQuiesce honours VMwareNoQuiesce; older ones would still quiesce
	// the guests.
	NoQuiesce = "0.58.0"
	// KeepGuest keeps a guest it replaces until all disks of the backup
	// are written (C1); older agents always delete the guest first, so a
	// failed restore left no guest at all.
	KeepGuest = "0.59.0"
	// IndexRepair writes a new index for damaged index files (0.59, #53).
	IndexRepair = "0.59.0"
	// TargetTest tests storage for the console (target-test runs) and
	// opens network storage with the run's credentials when it searches it
	// (repo-scan runs).
	TargetTest = "0.60.0"
	// Relay reads storage reachable by agents only for the console.
	Relay = "0.61.0"
	// FingerprintProbe reads a host's fingerprints without signing in.
	FingerprintProbe = "0.62.0"
	// YearlyRetention applies the yearly retention rule (#77).
	YearlyRetention = "0.62.0"
	// StdinCode reads an enrollment code from stdin (--code -).
	StdinCode = "0.63.0"
	// VSSMode honours a job's VSS mode.
	VSSMode = "0.64.0"
	// ImageExclude leaves disks out of All disks (#83); an older agent
	// would image every disk.
	ImageExclude = "0.64.0"
	// RepairFromCopy restores the data of damaged packs from a backup copy
	// before taking them out of the index; an older agent would only take
	// them out.
	RepairFromCopy = "0.71.0"
	// SnapshotDelete deletes restore points for the console on storage the
	// console cannot reach (snapshot-delete runs); an older agent fails the
	// run as an unsupported kind, so nothing is deleted.
	SnapshotDelete = "0.71.3"
	// SystemDisks restores further disks of a Linux system backup in the
	// same system restore (SystemRestore.Disks); older agents ignore them.
	SystemDisks = "0.71.3"
	// VMwareDiskExclude leaves matching disks out of VMware backups. The
	// base fix is fork-only, so an official 0.72 agent must not pass.
	VMwareDiskExclude = "0.72.0-gtawelt.1"
	// CopyRetention knows the retention rules of a copy, M365Restore
	// restores into the tenant and M365ExcludeOneDrive leaves out the
	// OneDrive of single accounts (#195). Upstream added them in 0.80.0;
	// the fork's 0.80.0-gtawelt.1 was built before that and has none.
	CopyRetention       = "0.80.0-gtawelt.2"
	M365Restore         = "0.80.0-gtawelt.2"
	M365ExcludeOneDrive = "0.80.0-gtawelt.2"
	// SourceCheck checks by itself that a restore fits what was backed up.
	SourceCheck = "0.81.0"
	// UsualBytes applies the accepted amount of new data (#204) itself.
	UsualBytes = "0.83.0"
	// M365RestoreOwn restores to the original accounts and sites by their
	// IDs. Older ones go by the address, which may belong to somebody else
	// by now, and tell nobody.
	M365RestoreOwn = "0.86.0"
	// CountSource counts the files beside a first backup (#223).
	CountSource = "0.87.0"
)

// Version is a parsed version ("0.65.0") in comparable form.
type Version struct {
	p [3]int
	// fork is N of "-gtawelt.N"; 0 for an official release.
	fork int
}

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-gtawelt\.(\d+))?`)

// Parse reads "1.2.3" into comparable numbers (an optional leading v and
// any suffix such as -legacy are ignored; so is anything after the third
// number); ok is false when the string does not start with three
// dot-separated numbers.
func Parse(v string) (Version, bool) {
	m := versionRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return Version{}, false
	}
	var out Version
	for i := range out.p {
		out.p[i], _ = strconv.Atoi(m[i+1])
	}
	out.fork, _ = strconv.Atoi(m[4])
	return out, true
}

// Less reports whether v is older than o.
func (v Version) Less(o Version) bool {
	for i := range v.p {
		if v.p[i] != o.p[i] {
			return v.p[i] < o.p[i]
		}
	}
	return v.fork < o.fork
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.p[0], v.p[1], v.p[2])
	if v.fork > 0 {
		s += fmt.Sprintf("-gtawelt.%d", v.fork)
	}
	return s
}

// Has reports whether agentVersion names a version that has the feature
// gated at min: the version parses and is min or newer. An agent whose
// version does not parse has nothing: these gates protect correctness
// (leftover clean-up, host probes, uninstall), so an unknown version
// counts as too old.
func Has(agentVersion, min string) bool {
	v, ok := Parse(agentVersion)
	if !ok {
		return false
	}
	m, ok := Parse(min)
	return ok && !v.Less(m)
}

// Older reports whether agentVersion names a release older than min: it
// must have three dot-separated parts, and be older than min. Anything
// else counts as not older - a test agent (version "test") or a
// hand-built one gets every feature; the gates refuse only what a
// version proves.
func Older(agentVersion, min string) bool {
	return strings.Count(agentVersion, ".") == 2 && Newer(min, agentVersion)
}

// Newer reports whether version a is newer than b ("0.65.0" > "0.64.3";
// a suffix such as "-legacy" is ignored). Versions that do not parse
// count as the oldest there is, as the console and release comparisons
// always have.
func Newer(a, b string) bool {
	la, lb := lenient(a), lenient(b)
	if la == lb {
		return forkSerial(a) > forkSerial(b)
	}
	return lb.Less(la)
}

// forkSerial reads N from the "-gtawelt.N" suffix of a fork release such as
// "0.71.2-gtawelt.3". It breaks the tie between two fork releases of the
// same base version; every other version has serial 0.
func forkSerial(v string) int {
	_, rest, ok := strings.Cut(v, "-gtawelt.")
	if !ok {
		return 0
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// lenient reads a version the way the release comparisons always have:
// parts that do not parse count as 0, so an unparsable version is the
// oldest there is.
func lenient(v string) Version {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	var out Version
	for i, p := range strings.SplitN(v, ".", 3) {
		out.p[i], _ = strconv.Atoi(p)
	}
	return out
}
