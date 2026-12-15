package imaging

import (
	"errors"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/repo"
)

const (
	mib = uint64(1) << 20
	gib = uint64(1) << 30
)

// windowsGPT is the usual layout of a Windows installation on a 60 GiB
// disk: EFI, MSR, Windows, recovery at the end.
func windowsGPT() *repo.DiskImage {
	return &repo.DiskImage{Style: StyleGPT, SectorSize: 512, Size: 60 * gib, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: 1 * mib, Length: 100 * mib, GPTType: GPTTypeEFI, Included: true, FileSystem: "FAT32"},
		{Number: 2, Offset: 101 * mib, Length: 16 * mib, GPTType: GPTTypeMSR},
		{Number: 3, Offset: 117 * mib, Length: 60*gib - 117*mib - 1*mib - 600*mib, GPTType: GPTTypeBasicData, Included: true, FileSystem: "NTFS"},
		{Number: 4, Offset: 60*gib - 1*mib - 600*mib, Length: 600 * mib, GPTType: GPTTypeRecovery, Included: true, FileSystem: "NTFS"},
	}}
}

func windowsLimits(min uint64) map[int]PartitionLimits {
	return map[int]PartitionLimits{3: {Resizable: true, MinSize: min}}
}

func checkLayout(t *testing.T, img *repo.DiskImage, l *Layout, lim map[int]PartitionLimits) {
	t.Helper()
	if err := l.Validate(img, lim); err != nil {
		t.Fatalf("layout does not validate: %v\n%+v", err, l.Partitions)
	}
}

func TestSuggestLayoutAsSource(t *testing.T) {
	img := windowsGPT()
	l, err := SuggestLayout(img, 60*gib, windowsLimits(0), LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if l.Moved(img) {
		t.Error("as-source layout should not move anything")
	}
	if l.Partitions[1].Restore {
		t.Error("MSR was not backed up and must not be restored")
	}
	if _, err := SuggestLayout(img, 50*gib, windowsLimits(0), LayoutOptions{Mode: LayoutAsSource}); !errors.Is(err, ErrTargetTooSmall) {
		t.Errorf("as-source on a smaller disk: got %v, want too small", err)
	}
}

func TestSuggestLayoutGrow(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(0)
	l, err := SuggestLayout(img, 120*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	p := l.Partitions
	if p[0].Length != 100*mib || p[1].Length != 16*mib || p[3].Length != 600*mib {
		t.Errorf("fixed partitions changed size: %+v", p)
	}
	if p[2].Length < 118*gib {
		t.Errorf("Windows partition should take the new space, got %d MiB", p[2].Length/mib)
	}
	_, end := UsableRange(StyleGPT, 120*gib, 512)
	if gap := end - p[3].End(); gap >= LayoutAlign {
		t.Errorf("recovery partition should end the disk, %d bytes left", gap)
	}
}

func TestSuggestLayoutShrink(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(20 * gib)
	l, err := SuggestLayout(img, 32*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	if got := l.Partitions[2].Length; got < 20*gib || got > 32*gib {
		t.Errorf("Windows partition: %d MiB", got/mib)
	}
	// Below the minimum size.
	_, err = SuggestLayout(img, 16*gib, lim, LayoutOptions{})
	var tse *TooSmallError
	if !errors.As(err, &tse) {
		t.Fatalf("got %v, want TooSmallError", err)
	}
	if tse.Needed < 20*gib+717*mib || tse.Needed > 21*gib {
		t.Errorf("needed %d MiB", tse.Needed/mib)
	}
	n, err := NeededDiskSize(img, lim, LayoutOptions{})
	if err != nil || n != tse.Needed {
		t.Errorf("NeededDiskSize = %d, %v; want %d", n, err, tse.Needed)
	}
	if l, err := SuggestLayout(img, n, lim, LayoutOptions{}); err != nil {
		t.Errorf("layout on a disk of exactly the needed size: %v", err)
	} else {
		checkLayout(t, img, l, lim)
	}
}

func TestSuggestLayoutNotResizable(t *testing.T) {
	img := windowsGPT()
	// BitLocker read raw: no limits, partition can only be moved.
	if _, err := SuggestLayout(img, 50*gib, nil, LayoutOptions{}); !errors.Is(err, ErrTargetTooSmall) {
		t.Errorf("got %v, want too small", err)
	}
	l, err := SuggestLayout(img, 100*gib, nil, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, nil)
	if l.Partitions[2].Length != img.Partitions[2].Length {
		t.Error("partition without limits must keep its size")
	}
	if err := l.Resize(3, 50*gib); err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(img, map[int]PartitionLimits{3: {Reason: "BitLocker"}}); err == nil {
		t.Error("resizing a non-resizable partition must not validate")
	}
	// A partition that is not restored is created empty: any size will do.
	l.Partitions[2].Restore = false
	if err := l.Validate(img, map[int]PartitionLimits{3: {Reason: "BitLocker"}}); err != nil {
		t.Errorf("resizing a partition that is not restored: %v", err)
	}
}

func TestSuggestLayoutProportional(t *testing.T) {
	img := &repo.DiskImage{Style: StyleGPT, SectorSize: 512, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: 1 * mib, Length: 100 * mib, GPTType: GPTTypeEFI, Included: true},
		{Number: 2, Offset: 101 * mib, Length: 40 * gib, GPTType: GPTTypeBasicData, Included: true, FileSystem: "NTFS"},
		{Number: 3, Offset: 101*mib + 40*gib, Length: 60 * gib, GPTType: GPTTypeBasicData, Included: true, FileSystem: "NTFS"},
		{Number: 4, Offset: 101*mib + 100*gib, Length: 1 * gib, GPTType: GPTTypeBasicData, Included: true, FileSystem: "NTFS"},
	}}
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 5 * gib}, 3: {Resizable: true, MinSize: 5 * gib}, 4: {Resizable: true}}
	l, err := SuggestLayout(img, 200*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	a, b := float64(l.Partitions[1].Length), float64(l.Partitions[2].Length)
	if r := a / b; r < 0.65 || r > 0.68 {
		t.Errorf("partitions 2 and 3 should grow in proportion 40:60, got %.3f", r)
	}
	if l.Partitions[3].Length != 1*gib {
		t.Error("the small data partition should keep its size")
	}

	// One partition hits its minimum, the other takes the rest.
	lim[2] = PartitionLimits{Resizable: true, MinSize: 38 * gib}
	l, err = SuggestLayout(img, 60*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	if l.Partitions[1].Length != 38*gib {
		t.Errorf("partition 2 should be clamped to its minimum, got %d MiB", l.Partitions[1].Length/mib)
	}
}

func TestSuggestLayoutSelection(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(10 * gib)
	l, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Restore: []int{3}, Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range l.Partitions {
		if p.Restore != (p.Source == 3) {
			t.Errorf("partition %d restore=%v", p.Source, p.Restore)
		}
	}
	l, err = SuggestLayout(img, 30*gib, lim, LayoutOptions{Restore: []int{1, 3}, DropOthers: true})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	if len(l.Partitions) != 2 || l.Partitions[1].Source != 3 {
		t.Errorf("dropped layout: %+v", l.Partitions)
	}
	if _, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Restore: []int{2}}); err == nil {
		t.Error("restoring a partition that was not backed up must fail")
	}
	if _, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Restore: []int{9}}); err == nil {
		t.Error("restoring a missing partition must fail")
	}
}

func TestLayoutMBR(t *testing.T) {
	img := &repo.DiskImage{Style: StyleMBR, SectorSize: 512, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: 1 * mib, Length: 500 * mib, MBRType: 0x07, Bootable: true, Included: true, FileSystem: "NTFS"},
		{Number: 2, Offset: 501 * mib, Length: 59 * gib, MBRType: 0x07, Included: true, FileSystem: "NTFS"},
	}}
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 10 * gib}}
	l, err := SuggestLayout(img, 3*1024*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	if l.Partitions[1].End() > uint64(mbrMaxSectors)*512 {
		t.Errorf("MBR partition ends beyond 2 TiB: %d", l.Partitions[1].End())
	}
	five := &repo.DiskImage{Style: StyleMBR, SectorSize: 512}
	for i := 0; i < 5; i++ {
		five.Partitions = append(five.Partitions, repo.PartitionImage{Number: i + 1, Offset: uint64(i+1) * gib, Length: gib, MBRType: 0x07})
	}
	l = &Layout{Style: StyleMBR, DiskSize: 10 * gib, SectorSize: 512}
	for _, p := range five.Partitions {
		l.Partitions = append(l.Partitions, LayoutPartition{Source: p.Number, Offset: p.Offset, Length: p.Length})
	}
	if err := l.Validate(five, nil); err == nil {
		t.Error("5 partitions on MBR must not validate")
	}
}

func TestLayoutResize(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(20 * gib)
	l, err := SuggestLayout(img, 100*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	recoveryOffset := l.Partitions[3].Offset
	if err := l.Resize(3, 50*gib+123); err != nil {
		t.Fatal(err)
	}
	checkLayout(t, img, l, lim)
	if l.Partitions[3].Offset != recoveryOffset {
		t.Error("resizing must not move the following partition")
	}
	if l.Partitions[2].Length != alignDown(50*gib+123, 512) {
		t.Errorf("resized length: %d", l.Partitions[2].Length)
	}
	if err := l.Resize(3, 10*gib); err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(img, lim); err == nil {
		t.Error("resizing below the minimum size must not validate")
	}
	if err := l.Resize(7, gib); err == nil {
		t.Error("resizing an unknown partition must fail")
	}
}

func TestLayoutAddEmpty(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(0)
	// A bigger target leaves room behind the last partition.
	l, err := SuggestLayout(img, 100*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	lastEnd := l.Partitions[len(l.Partitions)-1].End()
	first, err := l.AddEmpty(2*gib + 123)
	if err != nil {
		t.Fatal(err)
	}
	second, err := l.AddEmpty(3 * gib)
	if err != nil {
		t.Fatal(err)
	}
	if first > -3 || second > -3 || first == second {
		t.Errorf("empty partition IDs must be unique and at most -3, got %d and %d", first, second)
	}
	p := l.Partitions[len(l.Partitions)-2]
	q := l.Partitions[len(l.Partitions)-1]
	if p.Source != first || p.Restore || p.Offset != alignUp(lastEnd, LayoutAlign) || p.Length != alignDown(2*gib+123, 512) {
		t.Errorf("first empty partition: %+v", p)
	}
	if q.Source != second || q.Restore || q.Offset != p.End() {
		t.Errorf("second empty partition: %+v", q)
	}
	checkLayout(t, img, l, lim)
	if _, err := (&Layout{SectorSize: 512}).AddEmpty(gib); err == nil {
		t.Error("AddEmpty on an empty layout must fail")
	}
	// With converted-layout sources (-1/-2) present, IDs still start at -3.
	mbr := legacyMBR()
	ml, err := SuggestLayout(mbr, 80*gib, map[int]PartitionLimits{2: {Resizable: true, MinSize: 20 * gib}}, LayoutOptions{Style: StyleGPT})
	if err != nil {
		t.Fatal(err)
	}
	num, err := ml.AddEmpty(gib)
	if err != nil {
		t.Fatal(err)
	}
	if num != -3 {
		t.Errorf("first empty partition next to EFI/MSR: got %d, want -3", num)
	}
}

func TestLayoutMove(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(0)
	l, err := SuggestLayout(img, 100*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	before := make([]LayoutPartition, len(l.Partitions))
	copy(before, l.Partitions)
	// Move the recovery partition into the free space behind it, leaving a
	// gap: only its offset changes (sector-aligned) and the layout still
	// validates.
	target := before[3].Offset + 2*gib
	if err := l.Move(4, target+123); err != nil {
		t.Fatal(err)
	}
	for i, p := range l.Partitions {
		if p.Source == 4 {
			if p.Offset != alignDown(target+123, 512) {
				t.Errorf("moved offset: %d, want %d", p.Offset, alignDown(target+123, 512))
			}
			continue
		}
		if p.Offset != before[i].Offset {
			t.Errorf("partition %d moved along: %d -> %d", p.Source, before[i].Offset, p.Offset)
		}
	}
	checkLayout(t, img, l, lim)
	// Moving the Windows partition onto the recovery partition overlaps and
	// must not validate.
	if err := l.Move(3, l.Partitions[3].Offset); err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(img, lim); err == nil {
		t.Error("a layout with overlapping partitions must not validate")
	}
	// Unknown partitions fail with the same text as Resize.
	for _, err := range []error{l.Move(7, mib), l.Resize(7, gib)} {
		if err == nil || !strings.Contains(err.Error(), "is not in the layout") {
			t.Errorf("unknown partition: %v", err)
		}
	}
}

func TestLayoutMoveThenResizeKeepsOffset(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(10 * gib)
	l, err := SuggestLayout(img, 100*gib, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Shrink the Windows partition to open a gap, move the recovery
	// partition into that gap at a chosen offset, then resize the Windows
	// partition again: the moved partition must stay where it was put.
	if err := l.Resize(3, 40*gib); err != nil {
		t.Fatal(err)
	}
	moved := l.Partitions[2].End() + 2*gib
	if err := l.Move(4, moved); err != nil {
		t.Fatal(err)
	}
	if err := l.Resize(3, 35*gib); err != nil {
		t.Fatal(err)
	}
	if got := l.Partitions[3].Offset; got != moved {
		t.Errorf("Resize moved the partition behind it: %d, want %d", got, moved)
	}
	checkLayout(t, img, l, lim)
}

func TestLayoutDrop(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(0)
	l, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Drop(4); err != nil {
		t.Fatal(err)
	}
	for _, p := range l.Partitions {
		if p.Source == 4 {
			t.Errorf("partition 4 still in the layout: %+v", l.Partitions)
		}
	}
	if err := l.Drop(4); err == nil || !strings.Contains(err.Error(), "is not in the layout") {
		t.Errorf("second drop: %v", err)
	}
	checkLayout(t, img, l, lim)
}

func TestLayoutDropWindowsFailsClosed(t *testing.T) {
	img := windowsGPT()
	lim := windowsLimits(0)
	l, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Drop(3); err != nil {
		t.Fatal(err)
	}
	if err := l.Validate(img, lim); err == nil || !strings.Contains(err.Error(), "no Windows partition") {
		t.Errorf("dropping the Windows partition: got %v, want a 'no Windows partition' error", err)
	}
	// The same partition left in the layout with Restore=false (created
	// empty) still validates: Drop is stricter than not restoring.
	l2, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	for i := range l2.Partitions {
		if l2.Partitions[i].Source == 3 {
			l2.Partitions[i].Restore = false
		}
	}
	checkLayout(t, img, l2, lim)
}

func TestSuggestLayoutAutoStyleKeepsImageStyle(t *testing.T) {
	gpt := windowsGPT()
	l, err := SuggestLayout(gpt, 60*gib, windowsLimits(0), LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleGPT {
		t.Errorf("GPT image with unknown firmware: got %q", l.Style)
	}
	mbr := legacyMBR()
	l, err = SuggestLayout(mbr, 60*gib, map[int]PartitionLimits{2: {Resizable: true, MinSize: 10 * gib}}, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleMBR {
		t.Errorf("MBR image with unknown firmware and non-empty target: got %q", l.Style)
	}
	// UEFI without an empty target does not convert either.
	l, err = SuggestLayout(mbr, 60*gib, map[int]PartitionLimits{2: {Resizable: true, MinSize: 10 * gib}}, LayoutOptions{Firmware: FirmwareUEFI})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleMBR {
		t.Errorf("MBR image, UEFI, non-empty target: got %q", l.Style)
	}
}

func TestSuggestLayoutAutoStyleUEFIEmptyTarget(t *testing.T) {
	mbr := legacyMBR()
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 20 * gib}}
	l, err := SuggestLayout(mbr, 80*gib, lim, LayoutOptions{Firmware: FirmwareUEFI, TargetEmpty: true})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleGPT {
		t.Fatalf("MBR image, UEFI, empty target: got %q", l.Style)
	}
	hasEFI, hasMSR := false, false
	for _, p := range l.Partitions {
		hasEFI = hasEFI || p.Source == SourceNewEFI
		hasMSR = hasMSR || p.Source == SourceNewMSR
	}
	if !hasEFI || !hasMSR {
		t.Errorf("converted layout lacks the new EFI/MSR partitions: %+v", l.Partitions)
	}
	checkLayout(t, mbr, l, lim)
}

func TestSuggestLayoutAutoStyleBIOS(t *testing.T) {
	gpt := windowsGPT()
	lim := windowsLimits(10 * gib)
	l, err := SuggestLayout(gpt, 60*gib, lim, LayoutOptions{Firmware: FirmwareBIOS})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleMBR {
		t.Fatalf("GPT image, BIOS: got %q", l.Style)
	}
	for _, p := range l.Partitions {
		if p.Source == SourceNewEFI || p.Source == SourceNewMSR || p.Source == 1 || p.Source == 2 {
			t.Errorf("EFI/MSR partition kept in the MBR layout: %+v", l.Partitions)
		}
		if p.Source == 3 && !p.Active {
			t.Errorf("the Windows partition is not active: %+v", l.Partitions)
		}
	}
	checkLayout(t, gpt, l, lim)
}

func TestSuggestLayoutAutoStyleOversizedTarget(t *testing.T) {
	mbr := &repo.DiskImage{Style: StyleMBR, SectorSize: 512, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: mib, Length: 500 * mib, MBRType: 0x07, Bootable: true, Included: true, FileSystem: "NTFS"},
		{Number: 2, Offset: 501 * mib, Length: 59 * gib, MBRType: 0x07, Included: true, FileSystem: "NTFS"},
	}}
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 10 * gib}}
	big := (uint64(1)<<32)*512 + 16*gib
	l, err := SuggestLayout(mbr, big, lim, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleGPT {
		t.Errorf("MBR image on a disk beyond the MBR limit: got %q", l.Style)
	}
	checkLayout(t, mbr, l, lim)
}

func TestSuggestLayoutAutoStyleConflictsAreErrors(t *testing.T) {
	mbr := legacyMBR()
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 20 * gib}}
	big := (uint64(1)<<32)*512 + 16*gib
	if _, err := SuggestLayout(mbr, big, lim, LayoutOptions{Firmware: FirmwareBIOS}); err == nil {
		t.Error("BIOS firmware on an oversized disk must be a visible error, not a silent fall back")
	}
	// GPT to MBR with more than four partitions fails in convert, forced
	// (BIOS) and explicit alike.
	many := windowsGPT()
	for i := 5; i <= 7; i++ {
		many.Partitions = append(many.Partitions, repo.PartitionImage{Number: i, Offset: uint64(i) * 70 * gib, Length: gib, GPTType: GPTTypeBasicData, Included: true, FileSystem: "NTFS"})
	}
	if _, err := SuggestLayout(many, 1024*gib, windowsLimits(10*gib), LayoutOptions{Firmware: FirmwareBIOS}); err == nil {
		t.Error("forced GPT-to-MBR with more than 4 partitions accepted")
	}
	if _, err := SuggestLayout(many, 1024*gib, windowsLimits(10*gib), LayoutOptions{Style: StyleMBR}); err == nil {
		t.Error("explicit GPT-to-MBR with more than 4 partitions accepted")
	}
}

func TestSuggestLayoutExplicitStyleOverridesAuto(t *testing.T) {
	mbr := legacyMBR()
	lim := map[int]PartitionLimits{2: {Resizable: true, MinSize: 20 * gib}}
	l, err := SuggestLayout(mbr, 80*gib, lim, LayoutOptions{Style: StyleMBR, Firmware: FirmwareUEFI, TargetEmpty: true})
	if err != nil {
		t.Fatal(err)
	}
	if l.Style != StyleMBR {
		t.Errorf("explicit MBR must override UEFI+empty auto-GPT: got %q", l.Style)
	}
	// An auto conversion obeys the same LayoutAsSource rule as an explicit one.
	if _, err := SuggestLayout(mbr, 80*gib, lim, LayoutOptions{Firmware: FirmwareUEFI, TargetEmpty: true, Mode: LayoutAsSource}); err == nil {
		t.Error("forced conversion with LayoutAsSource accepted")
	}
}

func TestLayoutSectorSizeMismatch(t *testing.T) {
	img := windowsGPT()
	l, _ := SuggestLayout(img, 60*gib, nil, LayoutOptions{Mode: LayoutAsSource})
	l.SectorSize = 4096
	if err := l.Validate(img, nil); err == nil {
		t.Error("different sector size must not validate")
	}
}

// #61 finding 1: the "too small" errors name the reason a partition keeps
// its size (here a source that was not shut down cleanly), not only the
// numbers; EFI, MSR and recovery, which keep their size by type, are not
// listed.
func TestTooSmallErrorsSayWhy(t *testing.T) {
	img := windowsGPT()
	why := NoShrinkPrefix + "the file system in the backup was not shut down cleanly"
	lim := map[int]PartitionLimits{
		1: {Reason: "EFI System partitions keep their size", Why: ReasonFixedSize},
		3: {Resizable: true, MinSize: 50 * gib, Reason: why, Why: ReasonNoShrink},
		4: {Reason: "Recovery partitions keep their size", Why: ReasonFixedSize},
	}
	_, err := SuggestLayout(img, 40*gib, lim, LayoutOptions{})
	var tse *TooSmallError
	if !errors.As(err, &tse) {
		t.Fatalf("got %v, want TooSmallError", err)
	}
	if len(tse.Held) != 1 || tse.Held[0].Partition != 3 || tse.Held[0].Limits.Why != ReasonNoShrink {
		t.Errorf("held: %+v", tse.Held)
	}
	if !strings.Contains(err.Error(), "partition 3: "+why) || strings.Contains(err.Error(), "EFI") {
		t.Errorf("error: %v", err)
	}
	// The same from Validate, for a layout that was made too small by hand.
	l, err := SuggestLayout(img, 60*gib, lim, LayoutOptions{Mode: LayoutAsSource})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Resize(3, 30*gib); err != nil {
		t.Fatal(err)
	}
	err = l.Validate(img, lim)
	var mse *MinSizeError
	if !errors.As(err, &mse) || mse.Partition != 3 || mse.Min != 50*gib || mse.Length != 30*gib {
		t.Fatalf("got %v, want MinSizeError for partition 3", err)
	}
	if !strings.Contains(err.Error(), "needs at least") || !strings.HasSuffix(err.Error(), ": "+why) {
		t.Errorf("error: %v", err)
	}
	// Without a reason the error stays as it was.
	plain := windowsLimits(50 * gib)
	if err := l.Validate(img, plain); err == nil || strings.Contains(err.Error(), ": cannot") {
		t.Errorf("without a reason: %v", err)
	}
	if _, err := SuggestLayout(img, 40*gib, plain, LayoutOptions{}); !errors.As(err, &tse) || len(tse.Held) != 0 || strings.Contains(err.Error(), "; partition") {
		t.Errorf("without a reason: %v", err)
	}
}

// NeededDiskSize is enough when the first GPT partition starts below 1 MiB
// (gdisk or Apple style, sector 34 or 40): a disk of exactly that size fits.
func TestNeededDiskSizeFirstPartitionBelowOneMiB(t *testing.T) {
	img := &repo.DiskImage{Style: StyleGPT, SectorSize: 512, Size: 8 << 30, Partitions: []repo.PartitionImage{
		{Number: 1, Offset: 17408, Length: 200 << 20, Included: true, GPTType: GPTTypeEFI, FileSystem: "FAT32"},
		{Number: 2, Offset: 17408 + 200<<20, Length: 4 << 30, Included: true, GPTType: GPTTypeBasicData, FileSystem: "NTFS"},
	}}
	limits := map[int]PartitionLimits{1: {}, 2: {Resizable: true, MinSize: 3 << 30}}
	needed, err := NeededDiskSize(img, limits, LayoutOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SuggestLayout(img, needed, limits, LayoutOptions{Mode: LayoutFit}); err != nil {
		t.Errorf("a disk of the needed size %d does not fit: %v", needed, err)
	}
}
