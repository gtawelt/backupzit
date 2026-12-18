package imaging

import (
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

// cloneDiskImage writes the source disk as the restore machinery sees a
// backup: one entry per partition, with the geometry of the copy and the
// method of the bitmap (used blocks, or everything).
func TestCloneDiskImage(t *testing.T) {
	d := Disk{Number: 2, Model: "Samsung", Size: 8 << 30, SectorSize: 512, Style: StyleGPT, GPTDiskID: "C6552194-B882-49DD-884D-1100B1A5FE52",
		Partitions: []Partition{
			{Number: 1, Offset: 1 << 20, Length: 300 << 20, GPTType: GPTTypeEFI, FileSystem: "FAT32"},
			{Number: 2, Offset: 301 << 20, Length: 7 << 30, GPTType: GPTTypeBasicData, FileSystem: "NTFS"},
		}}
	used := map[int]UsedBlocks{2: {true, false, true}}
	img := cloneDiskImage(&d, used)
	if img.Number != 2 || img.Style != StyleGPT || img.SectorSize != 512 || img.Size != 8<<30 {
		t.Errorf("image head: %+v", img)
	}
	if len(img.Partitions) != 2 {
		t.Fatalf("got %d partitions, want 2", len(img.Partitions))
	}
	// Partition 1 has no bitmap: copied in full.
	p := &img.Partitions[0]
	if !p.Included || p.Method != "full" || p.Source != "live" || p.BlockSize != BlockSize {
		t.Errorf("partition 1: %+v", p)
	}
	if p.Blocks != (300<<20+BlockSize-1)/BlockSize || p.StoredBytes != p.Blocks*BlockSize {
		t.Errorf("partition 1: blocks %d, stored %d", p.Blocks, p.StoredBytes)
	}
	// Partition 2 copies its used blocks only.
	p = &img.Partitions[1]
	if p.Method != "used-blocks" || p.StoredBytes != 2*BlockSize {
		t.Errorf("partition 2: method %q, stored %d; want used-blocks, %d", p.Method, p.StoredBytes, 2*BlockSize)
	}
	if p.GPTType != GPTTypeBasicData || p.FileSystem != "NTFS" {
		t.Errorf("partition 2: %+v", p)
	}
}

// A clone is a restore with the disk as its source: the image from
// cloneDiskImage goes through restorePlan like a backup image. Converting
// MBR to GPT on a 3 GiB target shrinks the data partition, moves it behind
// the new EFI and MSR partitions, and creates those two.
func TestCloneUsesRestorePlan(t *testing.T) {
	d := Disk{Number: 2, Size: 8 << 30, SectorSize: 512, Style: StyleMBR, MBRSignature: 0x12345678,
		Partitions: []Partition{{Number: 1, Offset: 1 << 20, Length: 3 << 30, MBRType: 0x07, FileSystem: "NTFS"}}}
	img := cloneDiskImage(&d, nil)
	lim := map[int]PartitionLimits{1: {Resizable: true, MinSize: 1 << 30}}
	l, err := SuggestLayout(img, 3<<30, lim, LayoutOptions{Style: StyleGPT})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := restorePlan(img, RestoreOptions{Layout: l})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 3 {
		t.Fatalf("got %d entries, want 3", len(plan))
	}
	if plan[0].Create != SourceNewEFI || plan[0].Restore {
		t.Errorf("EFI entry: %+v", plan[0])
	}
	if plan[1].Create != SourceNewMSR || plan[1].Restore {
		t.Errorf("MSR entry: %+v", plan[1])
	}
	data := plan[2]
	if !data.Restore || data.Create != 0 {
		t.Fatalf("data entry: %+v", data)
	}
	if !data.Converted {
		t.Error("converted: false, want true")
	}
	if !data.Shrink {
		t.Error("shrink: false, want true")
	}
	if !data.Moved() {
		t.Error("moved: false, want true")
	}
	if data.Grown() {
		t.Errorf("grown: true (length %d > source %d), want false", data.Length, data.Src.Length)
	}
}

// The same source and disk size with the source's style keeps the layout:
// the partition stays in place and size.
func TestCloneRestorePlanFit(t *testing.T) {
	d := Disk{Number: 2, Size: 8 << 30, SectorSize: 512, Style: StyleMBR, MBRSignature: 0x12345678,
		Partitions: []Partition{{Number: 1, Offset: 1 << 20, Length: 3 << 30, MBRType: 0x07, FileSystem: "NTFS"}}}
	img := cloneDiskImage(&d, nil)
	l, err := SuggestLayout(img, 8<<30, nil, LayoutOptions{Style: StyleMBR})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := restorePlan(img, RestoreOptions{Layout: l})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, w := range plan {
		if !w.Restore {
			continue
		}
		found = true
		if w.Create != 0 {
			t.Errorf("create: %d, want 0", w.Create)
		}
		if w.Shrink {
			t.Error("shrink: true, want false")
		}
		if w.Moved() {
			t.Errorf("moved: true (offset %d, length %d), want false", w.Offset, w.Length)
		}
		if w.Converted {
			t.Error("converted: true, want false")
		}
	}
	if !found {
		t.Fatal("no restored entry in plan")
	}
}

// Without a readable volume the clone copies every block; with a bitmap it
// copies the used blocks, a full bitmap included.
func TestCloneWithoutBitmapAllBlocks(t *testing.T) {
	d := Disk{Number: 2, Size: 8 << 30, SectorSize: 512, Style: StyleMBR, MBRSignature: 0x12345678,
		Partitions: []Partition{{Number: 1, Offset: 1 << 20, Length: 3 << 30, MBRType: 0x07, FileSystem: "NTFS"}}}

	img := cloneDiskImage(&d, nil)
	p := img.Partitions[0]
	if p.Method != "full" || p.StoredBytes != p.Blocks*BlockSize {
		t.Errorf("without bitmap: method %q, stored %d; want full, %d", p.Method, p.StoredBytes, p.Blocks*BlockSize)
	}

	img = cloneDiskImage(&d, map[int]UsedBlocks{1: {true, false}})
	p = img.Partitions[0]
	if p.Method != "used-blocks" || p.StoredBytes != 1*BlockSize {
		t.Errorf("partial bitmap: method %q, stored %d; want used-blocks, %d", p.Method, p.StoredBytes, BlockSize)
	}

	all := make(UsedBlocks, p.Blocks)
	for i := range all {
		all[i] = true
	}
	img = cloneDiskImage(&d, map[int]UsedBlocks{1: all})
	p = img.Partitions[0]
	if p.Method != "used-blocks" || p.StoredBytes != p.Blocks*BlockSize {
		t.Errorf("full bitmap: method %q, stored %d; want used-blocks, %d", p.Method, p.StoredBytes, p.Blocks*BlockSize)
	}
}

// cloneCandidates mirrors the copy loop: free blocks are neither read nor
// written, blocks past the target partition are not written, and a block
// cut by a shrink cannot be compared.
func TestCloneCandidates(t *testing.T) {
	const bs = 1 << 20
	src := &repo.PartitionImage{Number: 1, BlockSize: bs, Length: 10*bs + bs/2, Blocks: 11}
	// A partition restored a little smaller, so it ends a quarter into
	// block 10; blocks 3 and 9 are free space.
	used := UsedBlocks{true, true, true, false, true, true, true, true, true, false, true}
	w := partitionWrite{Src: src, Offset: 7 * bs, Length: 10*bs + bs/4, Restore: true}
	cand := cloneCandidates(w, used)
	want := []deltaCandidate{}
	for _, b := range []int{0, 1, 2, 4, 5, 6, 7, 8, 10} {
		n := uint64(bs)
		if b == 10 {
			n = bs / 2 // the last block of the source partition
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
	// Without a bitmap every block is a candidate, the free ones included.
	cand = cloneCandidates(w, nil)
	if len(cand) != 11 { // blocks 0-10; block 10 is cut but written
		t.Errorf("got %d candidates without a bitmap, want 11", len(cand))
	}
}
