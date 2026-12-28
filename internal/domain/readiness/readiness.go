// Package readiness decides whether a computer can be restored with the
// recovery media when the console is gone. The console's pages, its REST
// view and its metrics use the same rule.
package readiness

import "time"

// State is the standing of a computer. The values are part of the API.
type State string

const (
	Ready    State = "ready"
	Limited  State = "limited"   // it can be restored, with a restriction
	Unknown  State = "unknown"   // something that decides is not known
	NotReady State = "not_ready" // something needed is missing
)

// Reason says why a computer is not ready. The values are part of the API.
type Reason string

const (
	NoBackup          Reason = "no_machine_backup"
	NoMedium          Reason = "no_recovery_medium"
	NoAccess          Reason = "no_access"
	AccessOutdated    Reason = "access_outdated"
	TestFailed        Reason = "restore_test_failed"
	SystemUnknown     Reason = "system_unknown"
	AccessUnknown     Reason = "access_unknown"
	NotTested         Reason = "not_tested"
	VMsOnly           Reason = "vms_only"
	RepositoryUnnamed Reason = "repository_unnamed"
	TestOld           Reason = "restore_test_old"
)

// State is the standing that a single reason leads to.
func (r Reason) State() State {
	switch r {
	case SystemUnknown, AccessUnknown, NotTested:
		return Unknown
	case VMsOnly, RepositoryUnnamed, TestOld:
		return Limited
	}
	return NotReady // also a reason this version does not know
}

// Access is what somebody holds outside the console to open a backup.
type Access string

const (
	AccessNone     Access = ""
	AccessStale    Access = "outdated" // made before the credentials or the repository changed
	AccessUnproven Access = "unknown"  // a package for the storage, its contents were not recorded
	AccessSheet    Access = "sheet"    // a recovery sheet was issued; whether it is kept is not known
	AccessPackage  Access = "package"  // a current access package holds the backup
)

// System is the operating system of a computer.
type System string

const (
	Windows System = "windows"
	Linux   System = "linux"
	MacOS   System = "macos"
)

// Kind is what a backup holds.
type Kind string

const (
	DiskImage       Kind = "image-backup"  // restored by the Windows medium
	LinuxSystem     Kind = "system-backup" // restored by the Linux medium
	VirtualMachines Kind = "vm-backup"     // guests of the computer, not itself
)

// Backup is the newest restorable backup of one kind in one repository.
type Backup struct {
	Kind Kind
	At   time.Time
	// Named: the backup's repository has reported its ID, so the medium can
	// tell it from another one at the same place.
	Named  bool
	Access Access
	// TestedAt is the newest successful restore test, nil without one;
	// TestFailed is true when the newest test of all failed.
	TestedAt   *time.Time
	TestFailed bool
}

// Result is the standing of a computer. Backup is the index of the backup
// it rests on, -1 without one.
type Result struct {
	State   State
	Reasons []Reason
	Backup  int
}

// Evaluate computes the standing of a computer from its backups. A restore
// test older than maxTestAge no longer proves enough. Of several backups
// the best one counts, among equals the newest; backups of virtual machines
// count only when there is none of the computer itself.
func Evaluate(sys System, backups []Backup, maxTestAge time.Duration, now time.Time) Result {
	var own Kind
	switch sys {
	case Windows:
		own = DiskImage
	case Linux:
		own = LinuxSystem
	}
	best := Result{Backup: -1}
	for _, kind := range []Kind{own, VirtualMachines} {
		for i, b := range backups {
			if kind == "" || b.Kind != kind {
				continue
			}
			r := result(i, reasons(b, maxTestAge, now))
			if best.Backup < 0 || rank(r.State) < rank(best.State) ||
				rank(r.State) == rank(best.State) && b.At.After(backups[best.Backup].At) {
				best = r
			}
		}
		if best.Backup >= 0 {
			return best
		}
	}
	switch sys {
	case Windows, Linux:
		return result(-1, []Reason{NoBackup})
	case MacOS:
		return result(-1, []Reason{NoMedium})
	}
	return result(-1, []Reason{SystemUnknown})
}

func reasons(b Backup, maxTestAge time.Duration, now time.Time) []Reason {
	var out []Reason
	switch b.Access {
	case AccessPackage, AccessSheet:
	case AccessUnproven:
		out = append(out, AccessUnknown)
	case AccessStale:
		out = append(out, AccessOutdated)
	default:
		out = append(out, NoAccess)
	}
	switch {
	case b.TestFailed:
		out = append(out, TestFailed)
	case b.TestedAt == nil:
		out = append(out, NotTested)
	case now.Sub(*b.TestedAt) > maxTestAge:
		out = append(out, TestOld)
	}
	if !b.Named {
		out = append(out, RepositoryUnnamed)
	}
	if b.Kind == VirtualMachines {
		out = append(out, VMsOnly)
	}
	return out
}

func result(backup int, reasons []Reason) Result {
	r := Result{State: Ready, Reasons: reasons, Backup: backup}
	for _, x := range reasons {
		if s := x.State(); rank(s) > rank(r.State) {
			r.State = s
		}
	}
	return r
}

// rank orders the states from good to bad. What is not known counts as
// worse than a known restriction: it may hide that nothing works.
func rank(s State) int {
	switch s {
	case Ready:
		return 0
	case Limited:
		return 1
	case Unknown:
		return 2
	}
	return 3
}
