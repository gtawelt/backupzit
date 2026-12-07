package hyperv

import "testing"

// The total of a run's progress is what will be read, not the size of the
// disks: a run that reads 60 GiB of changes on 8 TiB of disks must not sit
// at 1 %.
func TestReadTotal(t *testing.T) {
	const gib = 1 << 30
	rt := newReadTotal()
	rt.expect("a/0", 100*gib, true)
	rt.expect("a/1", 2000*gib, true)
	rt.expect("b/0", 500*gib, true)
	rt.expect("c/0", 50*gib, false) // new VM: read in full
	// Nothing is known yet: the sizes.
	if got := rt.total(); got != 2650*gib {
		t.Fatalf("before the first plan: %d GiB", got/gib)
	}
	// The first incremental disk reads 2 %; the others are expected to
	// read the same share.
	rt.plan("a/0", 100*gib, 2*gib, true)
	if got, want := rt.total(), uint64(2*gib+2500*gib/50+50*gib); got != want {
		t.Fatalf("after one plan: %d, want %d", got, want)
	}
	// A disk that turns out to be read in full (change tracking lost)
	// counts in full and does not change the share of the others.
	rt.plan("b/0", 500*gib, 500*gib, false)
	if got, want := rt.total(), uint64(2*gib+500*gib+2000*gib/50+50*gib); got != want {
		t.Fatalf("after a full fallback: %d, want %d", got, want)
	}
	rt.plan("a/1", 2000*gib, 10*gib, true)
	rt.drop("c/0") // its VM failed
	rt.drop("c/0")
	if got, want := rt.total(), uint64(512*gib); got != want {
		t.Fatalf("all planned: %d, want %d", got, want)
	}
}
