package imaging

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

// The probe limit is pinned: 256 MiB before any test shrinks it.
func TestDeltaProbeSmallBoundDefault(t *testing.T) {
	if got, want := deltaProbeSmallBound, uint64(256<<20); got != want {
		t.Errorf("deltaProbeSmallBound = %d, want %d", got, want)
	}
}

func TestParseDeltaMode(t *testing.T) {
	for _, x := range []struct {
		in   string
		want DeltaMode
		err  bool
	}{
		{"", DeltaOff, false},
		{"off", DeltaOff, false},
		{"OFF", DeltaOff, false},
		{"on", DeltaOn, false},
		{"auto", DeltaAuto, false},
		{" Auto ", DeltaAuto, false},
		{"sometimes", "", true},
	} {
		got, err := ParseDeltaMode(x.in)
		if x.err {
			if err == nil {
				t.Errorf("%q: no error", x.in)
			}
			continue
		}
		if err != nil || got != x.want {
			t.Errorf("%q: got %q, %v; want %q", x.in, got, err, x.want)
		}
	}
}

// deltaCandidates mirrors the block loop of writePartition: null blocks
// are not written, blocks past the target partition neither, the last
// block of a partition may be shorter, and a block cut by a shrink is not
// hashed against the whole block.
func TestDeltaCandidates(t *testing.T) {
	const bs = 1 << 20
	ids := make([]repo.ID, 12)
	for i := range ids {
		if i == 3 || i == 9 {
			continue // null blocks
		}
		ids[i] = repo.Hash(bytes.Repeat([]byte{byte('a' + i)}, bs))
	}
	// A partition of 10.5 blocks restored a little smaller, so it ends a
	// quarter into block 10: that block is cut, block 11 is not written.
	src := &repo.PartitionImage{Number: 1, BlockSize: bs, Length: 10*bs + bs/2, Blocks: 12}
	w := partitionWrite{Src: src, Offset: 7 * bs, Length: 10*bs + bs/4, Restore: true}
	cand := deltaCandidates(w, ids)
	want := []deltaCandidate{}
	for _, b := range []int{0, 1, 2, 4, 5, 6, 7, 8, 10} {
		n := uint64(bs)
		if b == 10 {
			n = bs / 2 // the last stored block of the image partition
		}
		full := uint64(b)*bs+n <= w.Length
		if !full {
			n = w.Length - uint64(b)*bs // cut by the shrink
		}
		want = append(want, deltaCandidate{b: b, rel: uint64(b) * bs, n: n, full: full})
	}
	if len(cand) != len(want) {
		t.Fatalf("got %d candidates %+v, want %d", len(cand), cand, len(want))
	}
	for i := range want {
		if cand[i] != want[i] {
			t.Errorf("candidate %d: got %+v, want %+v", i, cand[i], want[i])
		}
	}
	if cand[8].b != 10 || cand[8].full || cand[8].n != bs/4 {
		t.Errorf("block 10: cut by the shrink, got %+v", cand[8])
	}
}

// The scan marks the blocks whose content the target already holds; an
// unreadable target block is not marked equal, so it is written.
func TestDeltaScanMarksMatchingBlocks(t *testing.T) {
	const bs = 4096
	ids := make([]repo.ID, 6)
	for i := range ids {
		if i == 2 {
			continue
		}
		ids[i] = repo.Hash(bytes.Repeat([]byte{byte(i)}, bs))
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: 6 * bs}, Length: 6 * bs, Restore: true}

	// Half the blocks hold their content already.
	f := filepath.Join(t.TempDir(), "disk")
	d, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, i := range []int{0, 3, 5} {
		if _, err := d.WriteAt(bytes.Repeat([]byte{byte(i)}, bs), int64(i*bs)); err != nil {
			t.Fatal(err)
		}
	}
	st := &RestoreStats{}
	s := deltaStart(d, w, ids, &deltaRun{mode: DeltaOn}, st)
	if s == nil {
		t.Fatal("no scan for mode on")
	}
	for _, i := range []int{0, 3, 5} {
		if !s.equal[i] {
			t.Errorf("block %d: target holds it, scan does not mark it", i)
		}
	}
	for _, i := range []int{1, 4} {
		if s.equal[i] {
			t.Errorf("block %d: content differs, scan marks it equal", i)
		}
	}
	if s.equal[2] {
		t.Error("null block marked equal")
	}
	const wantScan, wantEqual = 5 * bs, 3 * bs
	if s.scanned != wantScan || s.equalBytes != wantEqual || st.BytesScanned != wantScan || st.BytesEqual != wantEqual || !st.Delta {
		t.Errorf("scanned %d, equal %d, stats %d/%d/%v; want %d/%d", s.scanned, s.equalBytes, st.BytesScanned, st.BytesEqual, st.Delta, wantScan, wantEqual)
	}

	// An unreadable target block is written, not counted as equal.
	st2 := &RestoreStats{}
	s = deltaStart(errReaderAt{}, w, ids, &deltaRun{mode: DeltaOn}, st2)
	if s == nil {
		t.Fatal("no scan for mode on")
	}
	for i := range ids {
		if s.equal[i] {
			t.Errorf("block %d: marked equal on an unreadable target", i)
		}
	}
	if s.equalBytes != 0 {
		t.Errorf("equal %d on an unreadable target", s.equalBytes)
	}

	// Off and nil write everything.
	for _, m := range []DeltaMode{DeltaOff, ""} {
		if s := deltaStart(d, w, ids, &deltaRun{mode: m}, &RestoreStats{}); s != nil {
			t.Errorf("mode %q scanned", m)
		}
	}
	if s := deltaStart(d, w, ids, nil, &RestoreStats{}); s != nil {
		t.Error("nil delta scanned")
	}
}

// errReaderAt fails every read, like a target disk with broken sectors.
type errReaderAt struct{}

func (errReaderAt) ReadAt([]byte, int64) (int, error) { return 0, errors.New("unreadable") }

// The shared index choice never yields more than deltaProbeBlocks indices
// and spreads min(n, deltaProbeBlocks) of them over [0, n), strictly rising.
func TestDeltaProbeIndices(t *testing.T) {
	for _, n := range []int{1, 2, 63, 64, 65, 127, 128, 300, 1000} {
		idx := deltaProbeIndices(n)
		if len(idx) > deltaProbeBlocks {
			t.Errorf("n=%d: %d indices, want at most %d", n, len(idx), deltaProbeBlocks)
		}
		if want := min(n, deltaProbeBlocks); len(idx) != want {
			t.Errorf("n=%d: %d indices, want %d", n, len(idx), want)
		}
		for k, v := range idx {
			if v < 0 || v >= n {
				t.Errorf("n=%d: index %d = %d out of [0,%d)", n, k, v, n)
			}
			if k > 0 && v <= idx[k-1] {
				t.Errorf("n=%d: index %d = %d not greater than %d", n, k, v, idx[k-1])
			}
		}
	}
	for _, n := range []int{0, -1} {
		if idx := deltaProbeIndices(n); idx != nil {
			t.Errorf("n=%d: got %v, want nil", n, idx)
		}
	}
}

// The probe reads a spread sample and reports the matching share.
func TestDeltaProbeShare(t *testing.T) {
	const bs = 4096
	const blocks = 300
	ids := make([]repo.ID, blocks)
	content := func(i int) []byte { return bytes.Repeat([]byte{byte(1 + i%255)}, bs) }
	for i := range ids {
		ids[i] = repo.Hash(content(i))
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: blocks * bs}, Length: blocks * bs, Restore: true}
	var cand []deltaCandidate
	for i := range blocks {
		cand = append(cand, deltaCandidate{b: i, rel: uint64(i) * bs, n: bs, full: true})
	}
	// The target holds every probed block.
	f := filepath.Join(t.TempDir(), "disk")
	d, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 0; i < len(cand); i++ {
		if _, err := d.WriteAt(content(i), int64(i*bs)); err != nil {
			t.Fatal(err)
		}
	}
	share, err := deltaProbe(d, w, ids, cand)
	if err != nil {
		t.Fatal(err)
	}
	if share < 0.9 {
		t.Errorf("probe share %v, want ~1 (the target holds everything)", share)
	}
	// A target that shares nothing: the probe reads zeros everywhere.
	d2, err := os.OpenFile(filepath.Join(t.TempDir(), "disk2"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if _, err := d2.WriteAt(make([]byte, bs), 0); err != nil {
		t.Fatal(err)
	}
	if share, err := deltaProbe(d2, w, ids, cand); err != nil || share != 0 {
		t.Errorf("fresh target: share %v, err %v; want 0, no error", share, err)
	}
	// A target that cannot be read at all: the probe reports it.
	if _, err := deltaProbe(errReaderAt{}, w, ids, cand); err == nil {
		t.Error("unreadable target: no error")
	}
}

// The 30 % threshold is pinned at the boundary on a preallocated target:
// every probed block is readable and counts as a sample, and the matching
// share decides at 3/10 = 0.3 and 20/64 = 0.3125 versus 2/10 = 0.2 and
// 19/64 = 0.296875.
func TestDeltaProbeBoundary(t *testing.T) {
	const bs = 4096
	probe := func(n, k int) float64 {
		t.Helper()
		content := func(i int) []byte { return bytes.Repeat([]byte{byte(1 + i%255)}, bs) }
		ids := make([]repo.ID, n)
		for i := range ids {
			ids[i] = repo.Hash(content(i))
		}
		var cand []deltaCandidate
		for i := range n {
			cand = append(cand, deltaCandidate{b: i, rel: uint64(i) * bs, n: bs, full: true})
		}
		w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: uint64(n) * bs}, Length: uint64(n) * bs, Restore: true}
		f := filepath.Join(t.TempDir(), "disk")
		d, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := d.Truncate(int64(n) * bs); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < k; i++ {
			if _, err := d.WriteAt(content(i), int64(i*bs)); err != nil {
				t.Fatal(err)
			}
		}
		share, err := deltaProbe(d, w, ids, cand)
		if err != nil {
			t.Fatalf("n=%d, k=%d: %v", n, k, err)
		}
		return share
	}
	for _, x := range []struct {
		n, k int
		scan bool
	}{
		{10, 3, true},    // 3/10 = 0.3
		{10, 2, false},   // 2/10 = 0.2
		{100, 30, true},  // 20/64 = 0.3125
		{100, 29, false}, // 19/64 = 0.296875
	} {
		share := probe(x.n, x.k)
		if x.scan {
			if share < deltaProbeMinShare {
				t.Errorf("n=%d, k=%d: share %v, want >= %v (scan)", x.n, x.k, share, deltaProbeMinShare)
			}
		} else if share >= deltaProbeMinShare {
			t.Errorf("n=%d, k=%d: share %v, want < %v (no scan)", x.n, x.k, share, deltaProbeMinShare)
		}
	}
}

// Auto mode scans small partitions right away and probes large ones: a
// target with nothing in common is written as before, one that matches is
// scanned.
func TestDeltaAutoDecides(t *testing.T) {
	const bs = 4096
	const blocks = 300
	ids := make([]repo.ID, blocks)
	content := func(i int) []byte { return bytes.Repeat([]byte{byte(1 + i%255)}, bs) }
	for i := range ids {
		ids[i] = repo.Hash(content(i))
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: blocks * bs}, Length: blocks * bs, Restore: true}

	old := deltaProbeSmallBound
	defer func() { deltaProbeSmallBound = old }()
	deltaProbeSmallBound = 100 * bs

	f := filepath.Join(t.TempDir(), "disk")
	d, err := os.OpenFile(f, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// A fresh target: no probe block matches, everything is written.
	if s := deltaStart(d, w, ids, &deltaRun{mode: DeltaAuto}, &RestoreStats{}); s != nil {
		t.Error("auto mode scanned a target that shares nothing")
	}

	// The same disk restored before: the probe finds its content.
	for i := range blocks {
		if _, err := d.WriteAt(content(i), int64(i*bs)); err != nil {
			t.Fatal(err)
		}
	}
	st := &RestoreStats{}
	s := deltaStart(d, w, ids, &deltaRun{mode: DeltaAuto}, st)
	if s == nil {
		t.Fatal("auto mode did not scan a target that holds the image")
	}
	if s.equalBytes != blocks*bs || !st.Delta {
		t.Errorf("equal %d, delta %v; want %d, true", s.equalBytes, st.Delta, blocks*bs)
	}

	// A small partition is scanned without probing, whatever it holds.
	deltaProbeSmallBound = 2 * bs
	small := partitionWrite{Src: &repo.PartitionImage{Number: 2, BlockSize: bs, Length: 2 * bs}, Length: 2 * bs, Restore: true}
	if s := deltaStart(d, small, ids[:2], &deltaRun{mode: DeltaAuto}, &RestoreStats{}); s == nil {
		t.Error("small partition: auto mode did not scan")
	}
}
