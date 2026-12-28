// Package vmfs reads files inside virtual machine disks stored in a backup,
// without restoring the disk: it finds the partitions (GPT, MBR with
// logical partitions), LVM logical volumes and the file systems on them
// (NTFS, ext2/3/4, XFS, btrfs) and lists and reads their files.
package vmfs

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"strings"
	"unicode/utf16"
)

// Volume is a partition or logical volume inside a disk.
type Volume struct {
	ID     string `json:"id"`   // "p1", "p5", "lvm/vg/root"
	Name   string `json:"name"` // human readable
	Offset int64  `json:"-"`
	Size   int64  `json:"size"`
	FS     string `json:"fs"` // ntfs, ext4, xfs, swap, lvm, vfat, bitlocker, ""
	Label  string `json:"label,omitempty"`
	r      io.ReaderAt
}

// Reader returns the volume contents.
func (v Volume) Reader() io.ReaderAt { return v.r }

// Browsable reports whether files of the volume can be listed.
func (v Volume) Browsable() bool {
	return v.FS == "ntfs" || v.FS == "ext4" || v.FS == "xfs" || v.FS == "btrfs"
}

// Volumes finds the partitions and logical volumes of a disk.
func Volumes(disk io.ReaderAt, size int64) ([]Volume, error) {
	return VolumesAcross(disk, size, nil)
}

// Disk is a disk of the same machine that may hold physical volumes of a
// volume group.
type Disk struct {
	R    io.ReaderAt
	Size int64
}

// VolumesAcross is Volumes for a disk of a machine with several disks:
// when a volume group on disk misses physical volumes, more is called once
// and the partitions of its disks are searched for them. Volume groups
// spanning several disks are common after a disk was added to grow one.
func VolumesAcross(disk io.ReaderAt, size int64, more func() ([]Disk, error)) (vols []Volume, err error) {
	defer guard(&err)
	parts, err := diskPartitions(disk, size)
	if err != nil {
		return nil, err
	}
	var pvs []*lvmPV
	for i, p := range physicalVolumes(parts) {
		pv, err := readPV(p.r)
		if err != nil {
			parts[i].Name += fmt.Sprintf(" (LVM: %v)", err)
			continue
		}
		pvs = append(pvs, pv)
	}
	all := pvs
	if more != nil && missingPVs(pvs) {
		others, err := more()
		if err != nil {
			return nil, err
		}
		for _, d := range others {
			ps, err := diskPartitions(d.R, d.Size)
			if err != nil {
				continue // another disk without a readable table holds no PV of ours
			}
			for _, p := range physicalVolumes(ps) {
				if pv, err := readPV(p.r); err == nil {
					all = append(all, pv)
				}
			}
		}
	}
	return append(parts, lvmVolumes(pvs, all)...), nil
}

// physicalVolumes yields the partitions that hold an LVM physical volume.
// Many entries of a crafted table can point to one of them, and its metadata
// (up to 4 MiB of text) would be read for each: every place counts once, and
// there is a limit.
func physicalVolumes(parts []Volume) iter.Seq2[int, Volume] {
	return func(yield func(int, Volume) bool) {
		seen := map[int64]bool{}
		for i, p := range parts {
			if p.FS != "lvm" || seen[p.Offset] {
				continue
			}
			if len(seen) == maxLVMDisks {
				return
			}
			seen[p.Offset] = true
			if !yield(i, p) {
				return
			}
		}
	}
}

// missingPVs tells whether a volume group of pvs has physical volumes
// that are not in pvs.
func missingPVs(pvs []*lvmPV) bool {
	have := map[string]bool{}
	for _, p := range pvs {
		have[p.uuid] = true
	}
	for _, p := range pvs {
		list, _ := p.vg["physical_volumes"].(map[string]any)
		for _, v := range list {
			m, _ := v.(map[string]any)
			if !have[strings.ReplaceAll(fmt.Sprint(m["id"]), "-", "")] {
				return true
			}
		}
	}
	return false
}

// diskPartitions finds the partitions of a disk and their file systems.
func diskPartitions(disk io.ReaderAt, size int64) ([]Volume, error) {
	head := make([]byte, 64*1024)
	if _, err := disk.ReadAt(head[:min(int64(len(head)), size)], 0); err != nil && err != io.EOF {
		return nil, err
	}
	var parts []Volume
	switch {
	case string(head[512:520]) == "EFI PART":
		p, err := gptPartitions(disk, head[512:], 512)
		if err != nil {
			return nil, err
		}
		parts = p
	case string(head[4096:4104]) == "EFI PART":
		// Disk with 4 KiB sectors (VHDX with a logical sector size of 4096).
		p, err := gptPartitions(disk, head[4096:], 4096)
		if err != nil {
			return nil, err
		}
		parts = p
	case head[510] == 0x55 && head[511] == 0xAA && !looksLikeFS(head):
		parts = mbrPartitions(disk, head, size)
	default:
		parts = []Volume{{ID: "disk", Name: "whole disk", Offset: 0, Size: size}}
	}
	for i := range parts {
		parts[i].r = io.NewSectionReader(disk, parts[i].Offset, parts[i].Size)
		detect(&parts[i])
	}
	return parts, nil
}

// Bounds of what one disk can hold: real ones have a handful of physical
// volumes and at most some hundred logical ones.
const (
	maxLVMDisks = 16
	maxVolumes  = 4096
)

// looksLikeFS reports a file system boot sector (NTFS/FAT also end in 55AA).
func looksLikeFS(head []byte) bool {
	return isBitLocker(head) || string(head[3:11]) == "NTFS    " || string(head[54:59]) == "FAT12" || string(head[54:59]) == "FAT16" || string(head[82:87]) == "FAT32"
}

func gptPartitions(disk io.ReaderAt, h []byte, sector int64) ([]Volume, error) {
	entriesLBA := int64(binary.LittleEndian.Uint64(h[72:])) // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
	count := int(binary.LittleEndian.Uint32(h[80:]))
	esize := int(binary.LittleEndian.Uint32(h[84:]))
	// Real tables have 128 entries of 128 bytes; a crafted header must not
	// make the console or agent allocate gigabytes.
	if esize < 128 || esize > 4096 || count > 1024 {
		return nil, fmt.Errorf("invalid GPT header")
	}
	buf := make([]byte, count*esize)
	if _, err := disk.ReadAt(buf, entriesLBA*sector); err != nil && err != io.EOF {
		return nil, err
	}
	var out []Volume
	for i := 0; i < count; i++ {
		e := buf[i*esize:]
		if bytes.Equal(e[:16], make([]byte, 16)) {
			continue
		}
		first := int64(binary.LittleEndian.Uint64(e[32:])) // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
		last := int64(binary.LittleEndian.Uint64(e[40:]))  // #nosec G115 -- a value from a damaged disk that does not fit makes the following read fail
		name := utf16z(e[56:128])
		v := Volume{ID: fmt.Sprintf("p%d", i+1), Offset: first * sector, Size: (last - first + 1) * sector, Label: name}
		v.Name = fmt.Sprintf("Partition %d", i+1)
		out = append(out, v)
	}
	return out, nil
}

func utf16z(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		c := binary.LittleEndian.Uint16(b[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

func mbrPartitions(disk io.ReaderAt, head []byte, size int64) []Volume {
	var out []Volume
	for i := 0; i < 4; i++ {
		e := head[446+16*i:]
		typ := e[4]
		start := int64(binary.LittleEndian.Uint32(e[8:])) * 512
		n := int64(binary.LittleEndian.Uint32(e[12:])) * 512
		if typ == 0 || n == 0 || start+n > size+512 {
			continue
		}
		if typ == 0x05 || typ == 0x0f || typ == 0x85 {
			out = append(out, logicalPartitions(disk, start)...)
			continue
		}
		out = append(out, Volume{ID: fmt.Sprintf("p%d", i+1), Name: fmt.Sprintf("Partition %d", i+1), Offset: start, Size: n})
	}
	return out
}

// logicalPartitions walks the chain of extended boot records.
func logicalPartitions(disk io.ReaderAt, ext int64) []Volume {
	var out []Volume
	ebr := ext
	for num := 5; num < 64; num++ {
		b := make([]byte, 512)
		if _, err := disk.ReadAt(b, ebr); err != nil || b[510] != 0x55 || b[511] != 0xAA {
			break
		}
		e1, e2 := b[446:], b[462:]
		if n := int64(binary.LittleEndian.Uint32(e1[12:])) * 512; e1[4] != 0 && n > 0 {
			start := ebr + int64(binary.LittleEndian.Uint32(e1[8:]))*512
			out = append(out, Volume{ID: fmt.Sprintf("p%d", num), Name: fmt.Sprintf("Partition %d (logical)", num), Offset: start, Size: n})
		}
		next := int64(binary.LittleEndian.Uint32(e2[8:])) * 512
		if e2[4] == 0 || next == 0 {
			break
		}
		ebr = ext + next
	}
	return out
}

// detect identifies the file system at the start of a volume.
func detect(v *Volume) {
	b := make([]byte, 8192)
	n, _ := v.r.ReadAt(b, 0)
	b = b[:n]
	// BitLocker first: its boot sector looks like FAT (#181: a Windows 11
	// system partition showed as vfat).
	if isBitLocker(b) {
		v.FS = "bitlocker"
		return
	}
	switch {
	case len(b) >= 11 && string(b[3:11]) == "NTFS    ":
		v.FS = "ntfs"
	case len(b) >= 4 && string(b[0:4]) == "XFSB":
		v.FS = "xfs"
		v.Label = strings.TrimRight(string(b[108:120]), "\x00")
	case len(b) >= 1024+120 && binary.LittleEndian.Uint16(b[1024+56:]) == 0xEF53:
		v.FS = "ext4"
		v.Label = strings.TrimRight(string(b[1024+120:1024+136]), "\x00")
	case len(b) >= 4096 && string(b[4086:4096]) == "SWAPSPACE2":
		v.FS = "swap"
	case lvmLabel(b) >= 0:
		v.FS = "lvm"
	case len(b) >= 90 && (string(b[82:87]) == "FAT32" || string(b[54:59]) == "FAT16" || string(b[54:59]) == "FAT12"):
		v.FS = "vfat"
	default:
		// btrfs keeps its superblock at 64 KiB.
		if label, ok := isBtrfs(v.r, v.Size); ok {
			v.FS, v.Label = "btrfs", label
		}
	}
}

// bdeGUID is BitLocker's volume identifier as it is stored on disk:
// 4967d63b-2e29-4ad8-8399-f6a339e3d001.
var bdeGUID = []byte{0x3b, 0xd6, 0x67, 0x49, 0x29, 0x2e, 0xd8, 0x4a, 0x83, 0x99, 0xf6, 0xa3, 0x39, 0xe3, 0xd0, 0x01}

// isBitLocker reports a BitLocker volume from its first sector: the OEM ID
// "-FVE-FS-", or for BitLocker To Go on a FAT drive (OEM ID "MSWIN4.1", a
// FAT32 boot sector for its reader program) BitLocker's identifier at
// offset 424.
func isBitLocker(b []byte) bool {
	if len(b) >= 11 && string(b[3:11]) == "-FVE-FS-" {
		return true
	}
	return len(b) >= 440 && string(b[3:11]) == "MSWIN4.1" && bytes.Equal(b[424:440], bdeGUID)
}
