package readiness

import (
	"slices"
	"testing"
	"time"
)

func TestEvaluate(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	ago := func(d int) *time.Time { x := now.AddDate(0, 0, -d); return &x }
	const maxAge = 14 * 24 * time.Hour
	good := func(k Kind) Backup {
		return Backup{Kind: k, At: *ago(1), Named: true, Access: AccessPackage, TestedAt: ago(3)}
	}
	with := func(b Backup, f func(*Backup)) Backup { f(&b); return b }
	img, sys, vm := good(DiskImage), good(LinuxSystem), good(VirtualMachines)

	for _, c := range []struct {
		name    string
		sys     System
		backups []Backup
		state   State
		reasons []Reason
		backup  int
	}{
		{"windows image", Windows, []Backup{img}, Ready, nil, 0},
		{"linux system", Linux, []Backup{sys}, Ready, nil, 0},
		{"a sheet is enough", Linux, []Backup{with(sys, func(b *Backup) { b.Access = AccessSheet })}, Ready, nil, 0},
		{"nothing", Windows, nil, NotReady, []Reason{NoBackup}, -1},
		{"the other medium's kind", Windows, []Backup{sys}, NotReady, []Reason{NoBackup}, -1},
		{"mac", MacOS, nil, NotReady, []Reason{NoMedium}, -1},
		{"system not reported", "", []Backup{img}, Unknown, []Reason{SystemUnknown}, -1},
		{"no access", Windows, []Backup{with(img, func(b *Backup) { b.Access = AccessNone })}, NotReady, []Reason{NoAccess}, 0},
		{"outdated access", Windows, []Backup{with(img, func(b *Backup) { b.Access = AccessStale })}, NotReady, []Reason{AccessOutdated}, 0},
		{"unproven access", Windows, []Backup{with(img, func(b *Backup) { b.Access = AccessUnproven })}, Unknown, []Reason{AccessUnknown}, 0},
		{"a value of a later version", Windows, []Backup{with(img, func(b *Backup) { b.Access = "other" })}, NotReady, []Reason{NoAccess}, 0},
		{"never tested", Windows, []Backup{with(img, func(b *Backup) { b.TestedAt = nil })}, Unknown, []Reason{NotTested}, 0},
		{"test failed after a good one", Windows, []Backup{with(img, func(b *Backup) { b.TestFailed = true })}, NotReady, []Reason{TestFailed}, 0},
		{"test too old", Windows, []Backup{with(img, func(b *Backup) { b.TestedAt = ago(15) })}, Limited, []Reason{TestOld}, 0},
		{"no repository ID", Linux, []Backup{with(sys, func(b *Backup) { b.Named = false })}, Limited, []Reason{RepositoryUnnamed}, 0},
		{"the worst reason decides", Linux, []Backup{with(sys, func(b *Backup) { b.Named, b.TestedAt = false, nil })}, Unknown, []Reason{NotTested, RepositoryUnnamed}, 0},
		{"only guests", Windows, []Backup{vm}, Limited, []Reason{VMsOnly}, 0},
		{"guests of an unknown system", "", []Backup{vm}, Limited, []Reason{VMsOnly}, 0},
		{"its own backup counts before the guests", Windows, []Backup{vm, with(img, func(b *Backup) { b.Access = AccessNone })}, NotReady, []Reason{NoAccess}, 1},
		{"the best of two storages", Windows, []Backup{with(img, func(b *Backup) { b.Access, b.At = AccessNone, *ago(0) }), img}, Ready, nil, 1},
		{"the newest of equals", Windows, []Backup{with(img, func(b *Backup) { b.At = *ago(5) }), img}, Ready, nil, 1},
	} {
		got := Evaluate(c.sys, c.backups, maxAge, now)
		if got.State != c.state || !slices.Equal(got.Reasons, c.reasons) || got.Backup != c.backup {
			t.Errorf("%s: %+v, want %s %v with backup %d", c.name, got, c.state, c.reasons, c.backup)
		}
	}
}

// Whatever is missing, a computer is never called ready: the empty values
// all lead to a reason.
func TestNothingKnownIsNotReady(t *testing.T) {
	for _, sys := range []System{"", Windows, Linux, MacOS, "plan9"} {
		for _, b := range [][]Backup{nil, {{}}, {{Kind: DiskImage}}, {{Kind: LinuxSystem}}, {{Kind: VirtualMachines}}} {
			if r := Evaluate(sys, b, time.Hour, time.Now()); r.State == Ready || len(r.Reasons) == 0 {
				t.Errorf("%q with %+v: %+v", sys, b, r)
			}
		}
	}
	if Reason("later").State() != NotReady {
		t.Error("an unknown reason must not pass")
	}
}
