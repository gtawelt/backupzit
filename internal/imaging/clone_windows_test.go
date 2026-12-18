//go:build windows

package imaging

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

// A delta clone writes only what differs: a target that already holds the
// source keeps its blocks, a changed block is copied again, and free space
// of the source's volume is neither read nor written. Auto mode comes to
// the same result and skips even the last short block.
func TestWriteClonedPartitionDeltaSkipsIdenticalBlocks(t *testing.T) {
	const bs = 4096
	// The source partition: ten and a quarter blocks; block 7 is free
	// space of its volume.
	const length = 10*bs + bs/4
	content := func(i int) []byte { return bytes.Repeat([]byte{byte('A' + i)}, bs) }
	srcFile := filepath.Join(t.TempDir(), "src.img")
	s, err := os.OpenFile(srcFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i <= 10; i++ {
		if _, err := s.WriteAt(content(i), int64(i*bs)); err != nil {
			t.Fatal(err)
		}
	}
	used := UsedBlocks{true, true, true, true, true, true, true, false, true, true, true}

	dstFile := filepath.Join(t.TempDir(), "dst.img")
	f, err := os.OpenFile(dstFile, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(bytes.Repeat([]byte{0x5a}, 3*bs+length+3*bs), 0); err != nil {
		t.Fatal(err)
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 3, Offset: 0, Length: length, BlockSize: bs, Blocks: 11},
		Offset: 3 * bs, Length: length, Restore: true}

	// First run without delta: every used block is copied, the free one
	// keeps the disk's 0x5a.
	var st RestoreStats
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(uint64) {}, DeltaOff); err != nil {
		t.Fatal(err)
	}
	if wantN := uint64(9*bs + bs/4); st.BytesWritten != wantN {
		t.Fatalf("first run copied %d, want %d", st.BytesWritten, wantN)
	}
	want := cloneImageContent(content, 3*bs, length, used)
	if !cloneHasImage(t, f, want) {
		t.Fatal("the first run left the target different from the source")
	}

	// One block now differs on the target.
	if _, err := f.WriteAt(bytes.Repeat([]byte{0x5a}, bs), int64(3*bs+5*bs)); err != nil {
		t.Fatal(err)
	}
	st = RestoreStats{}
	var told uint64
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(n uint64) { told += n }, DeltaOn); err != nil {
		t.Fatal(err)
	}
	// Block 5 is copied again; the other used blocks were skipped, the
	// free one untouched.
	if wantN := uint64(bs); st.BytesWritten != wantN || told != wantN+8*bs+bs/4 {
		t.Errorf("delta run copied %d, reported %d; want %d", st.BytesWritten, told, wantN)
	}
	if !st.Delta || st.BytesScanned != 9*bs+bs/4 || st.BytesEqual != 8*bs+bs/4 {
		t.Errorf("delta %v, scanned %d, equal %d; want true, %d, %d", st.Delta, st.BytesScanned, st.BytesEqual, 9*bs+bs/4, 8*bs+bs/4)
	}
	if !cloneHasImage(t, f, want) {
		t.Error("the delta run left the target different from the source")
	}

	// Auto mode decides the same for this small partition: nothing to
	// write, the short last block included.
	st = RestoreStats{}
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(uint64) {}, DeltaAuto); err != nil {
		t.Fatal(err)
	}
	if !st.Delta || st.BytesWritten != 0 || st.BytesEqual != 9*bs+bs/4 {
		t.Errorf("auto run: delta %v, wrote %d, equal %d; want true, 0, %d", st.Delta, st.BytesWritten, st.BytesEqual, 9*bs+bs/4)
	}
	if !cloneHasImage(t, f, want) {
		t.Error("the auto run left the target different from the source")
	}
}

// cloneDeltaOn decides as specified: DeltaOn always compares, DeltaOff and
// the empty mode never, DeltaAuto always below the small bound and
// otherwise by the probe share (>= 0.3 scans).
func TestCloneDeltaOn(t *testing.T) {
	const bs = 4096
	writeBlocks := func(name string, same bool) *os.File {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(t.TempDir(), name), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		for i := range 10 {
			c := byte('A' + i)
			if !same {
				c = byte('a' + i)
			}
			if _, err := f.WriteAt(bytes.Repeat([]byte{c}, bs), int64(i*bs)); err != nil {
				t.Fatal(err)
			}
		}
		return f
	}
	var cand []deltaCandidate
	for i := range 10 {
		cand = append(cand, deltaCandidate{b: i, rel: uint64(i) * bs, n: bs, full: true})
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: 10 * bs, Blocks: 10}, Offset: 0, Length: 10 * bs, Restore: true}

	old := deltaProbeSmallBound
	defer func() { deltaProbeSmallBound = old }()

	srcSame := writeBlocks("src-same.img", true)
	tgtSame := writeBlocks("tgt-same.img", true)
	tgtDiff := writeBlocks("tgt-diff.img", false)

	for _, x := range []struct {
		mode DeltaMode
		want bool
	}{
		{DeltaOn, true},
		{DeltaOff, false},
		{DeltaMode(""), false},
		{DeltaAuto, true}, // small copy (40960 <= 256 MiB): always compared
	} {
		if got := cloneDeltaOn(srcSame, tgtDiff, w, cand, x.mode); got != x.want {
			t.Errorf("mode %q: delta %v, want %v", x.mode, got, x.want)
		}
	}

	// Above the small bound the probe decides: identical bytes scan,
	// differing bytes do not.
	deltaProbeSmallBound = 0
	if !cloneDeltaOn(srcSame, tgtSame, w, cand, DeltaAuto) {
		t.Error("auto above bound, identical target: delta false, want true")
	}
	if cloneDeltaOn(srcSame, tgtDiff, w, cand, DeltaAuto) {
		t.Error("auto above bound, differing target: delta true, want false")
	}
}

// countingReaderAt counts the reads that go through it.
type countingReaderAt struct {
	r io.ReaderAt
	n int
}

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	c.n++
	return c.r.ReadAt(p, off)
}

// The clone probe compares bytes in one pass, reports the matching share
// and reads at most deltaProbeBlocks (64) blocks from the source.
func TestCloneProbeShare(t *testing.T) {
	const bs = 4096
	const blocks = 300
	content := func(i int) []byte { return bytes.Repeat([]byte{byte('A' + i%26)}, bs) }
	write := func(name string, different bool) *os.File {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(t.TempDir(), name), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		for i := range blocks {
			c := content(i)
			if different {
				c = bytes.Repeat([]byte{0x00}, bs)
			}
			if _, err := f.WriteAt(c, int64(i*bs)); err != nil {
				t.Fatal(err)
			}
		}
		return f
	}
	var cand []deltaCandidate
	for i := range blocks {
		cand = append(cand, deltaCandidate{b: i, rel: uint64(i) * bs, n: bs, full: true})
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 1, BlockSize: bs, Length: blocks * bs, Blocks: blocks}, Offset: 0, Length: blocks * bs, Restore: true}

	src := write("src.img", false)
	tgtSame := write("tgt-same.img", false)
	tgtDiff := write("tgt-diff.img", true)

	counter := &countingReaderAt{r: src}
	if share := cloneProbeShare(counter, tgtSame, w, cand); share < 0.9 {
		t.Errorf("identical target: share %v, want >= 0.9", share)
	}
	if counter.n > deltaProbeBlocks {
		t.Errorf("probe read %d blocks from the source, want at most %d", counter.n, deltaProbeBlocks)
	}
	if share := cloneProbeShare(src, tgtDiff, w, cand); share != 0 {
		t.Errorf("differing target: share %v, want 0", share)
	}
}

// Above the small bound DeltaAuto probes and still produces a target byte
// identical to the source: nothing written when the target already holds
// the source, only the changed block written otherwise.
func TestCloneDeltaAutoLarge(t *testing.T) {
	const bs = 4096
	const length = 10*bs + bs/4
	content := func(i int) []byte { return bytes.Repeat([]byte{byte('A' + i)}, bs) }
	s, err := os.OpenFile(filepath.Join(t.TempDir(), "src.img"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i <= 10; i++ {
		if _, err := s.WriteAt(content(i), int64(i*bs)); err != nil {
			t.Fatal(err)
		}
	}
	used := UsedBlocks{true, true, true, true, true, true, true, false, true, true, true}
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "dst.img"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(bytes.Repeat([]byte{0x5a}, 3*bs+length+3*bs), 0); err != nil {
		t.Fatal(err)
	}
	w := partitionWrite{Src: &repo.PartitionImage{Number: 3, Offset: 0, Length: length, BlockSize: bs, Blocks: 11},
		Offset: 3 * bs, Length: length, Restore: true}
	want := cloneImageContent(content, 3*bs, length, used)

	// Bring the target in line with the source first (no delta).
	var st RestoreStats
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(uint64) {}, DeltaOff); err != nil {
		t.Fatal(err)
	}
	if !cloneHasImage(t, f, want) {
		t.Fatal("the full run left the target different from the source")
	}

	old := deltaProbeSmallBound
	defer func() { deltaProbeSmallBound = old }()
	deltaProbeSmallBound = 0

	// Auto mode above the small bound: probe finds the target identical.
	st = RestoreStats{}
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(uint64) {}, DeltaAuto); err != nil {
		t.Fatal(err)
	}
	if !st.Delta || st.BytesWritten != 0 {
		t.Errorf("auto run on identical target: delta %v, wrote %d; want true, 0", st.Delta, st.BytesWritten)
	}
	if !cloneHasImage(t, f, want) {
		t.Error("the auto run on an identical target changed the target")
	}

	// One used block now differs on the target; auto mode writes just it.
	if _, err := f.WriteAt(bytes.Repeat([]byte{0x5a}, bs), int64(3*bs+5*bs)); err != nil {
		t.Fatal(err)
	}
	st = RestoreStats{}
	if err := writeClonedPartition(context.Background(), s, f, w, used, nil, 512, &st, func(uint64) {}, DeltaAuto); err != nil {
		t.Fatal(err)
	}
	if !st.Delta || st.BytesWritten != bs {
		t.Errorf("auto run with one changed block: delta %v, wrote %d; want true, %d", st.Delta, st.BytesWritten, bs)
	}
	if !cloneHasImage(t, f, want) {
		t.Error("the auto run with one changed block left the target different from the source")
	}
}

// mountedVolumes reports a disk in use: a volume with a drive letter or
// mount point is mounted, a volume that is only addressed by its GUID path
// is not, and a disk without partitions has nothing mounted.
func TestMountedVolumes(t *testing.T) {
	d := &Disk{Partitions: []Partition{{VolumeGUIDPath: `\\?\Volume{a}\`}}}
	if mountedVolumes(d) {
		t.Error("volume without mount point: mounted true, want false")
	}
	d = &Disk{Partitions: []Partition{{MountPoints: []string{`D:\`}}}}
	if !mountedVolumes(d) {
		t.Error("volume with mount point: mounted false, want true")
	}
	d = &Disk{}
	if mountedVolumes(d) {
		t.Error("disk without partitions: mounted true, want false")
	}
}

// Outside Windows PE the guard must not treat this as the recovery medium;
// in PE the test skips, since the check would be correct there.
func TestInWinPEOutsidePE(t *testing.T) {
	if inWinPE() {
		t.Skip("running inside Windows PE")
	}
}

// cloneHasImage compares the whole target file with the copied content.
func cloneHasImage(t *testing.T, f *os.File, want []byte) bool {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := f.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(got, want)
}

// cloneImageContent lays out what a full copy writes: the source's blocks
// in their places (free blocks keep the disk's 0x5a), everything else
// 0x5a as the disk was before.
func cloneImageContent(content func(int) []byte, base, length uint64, used UsedBlocks) []byte {
	const bs = 4096
	d := bytes.Repeat([]byte{0x5a}, int(base+length+3*bs))
	for b, ok := range used {
		if !ok {
			continue // free space keeps the disk's 0x5a
		}
		start := base + uint64(b)*bs
		if start >= base+length {
			continue
		}
		end := min(start+bs, base+length)
		copy(d[start:end], content(b)[:end-start])
	}
	return d
}
