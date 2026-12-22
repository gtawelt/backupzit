package sysbackup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/repo"
)

// These tests restore whole systems the way a bare-metal recovery does:
// partition table with its IDs, boot code, LVM, file systems with their
// UUIDs and labels, the files, and the UEFI fallback boot loader. They
// need root and loop devices (see needRestoreTools); the CI job "System
// restore as root" runs them with BACKUPZIT_ROOT_TESTS=1.

// tfile is a file, folder or symlink of a test system.
type tfile struct {
	path string // relative to /, e.g. "etc/hostname"
	data []byte
	mode os.FileMode // permission bits; 0 means 0644 (0755 for folders)
	link string      // symlink target
	dir  bool
}

type tdir struct {
	nodes map[string]repo.Node
	dirs  map[string]*tdir
}

// buildSystem saves the files and the layout as a system snapshot in a new
// repository. head is the first MiB of the disk(s); raw holds the blobs of
// raw partitions by "<disk>/<number>".
func buildSystem(t *testing.T, files []tfile, lay *repo.SystemLayout, head map[string][]byte, raw map[string][]byte) (*repo.Repository, *repo.Snapshot) {
	t.Helper()
	ctx := context.Background()
	be, err := backend.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be)
	if err != nil {
		t.Fatal(err)
	}
	save := func(data []byte) []repo.ID {
		var ids []repo.ID
		for off := 0; off < len(data); off += 1 << 20 {
			id, _, err := r.SaveBlob(ctx, repo.DataBlob, data[off:min(off+1<<20, len(data))])
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	root := &tdir{nodes: map[string]repo.Node{}, dirs: map[string]*tdir{}}
	for _, f := range files {
		comps := strings.Split(f.path, "/")
		d := root
		for _, c := range comps[:len(comps)-1] {
			if d.dirs[c] == nil {
				d.dirs[c] = &tdir{nodes: map[string]repo.Node{}, dirs: map[string]*tdir{}}
			}
			d = d.dirs[c]
		}
		name := comps[len(comps)-1]
		switch {
		case f.dir:
			if d.dirs[name] == nil {
				d.dirs[name] = &tdir{nodes: map[string]repo.Node{}, dirs: map[string]*tdir{}}
			}
		case f.link != "":
			d.nodes[name] = repo.Node{Name: name, Type: repo.NodeSymlink, Mode: 0o777 | uint32(os.ModeSymlink), LinkTarget: f.link}
		default:
			mode := f.mode
			if mode == 0 {
				mode = 0o644
			}
			d.nodes[name] = repo.Node{Name: name, Type: repo.NodeFile, Mode: uint32(mode), Size: uint64(len(f.data)), Content: save(f.data), ModTime: time.Unix(1_700_000_000, 0)}
		}
	}
	var saveDir func(d *tdir) repo.ID
	saveDir = func(d *tdir) repo.ID {
		tr := &repo.Tree{}
		for _, n := range d.nodes {
			tr.Nodes = append(tr.Nodes, n)
		}
		for name, sub := range d.dirs {
			id := saveDir(sub)
			tr.Nodes = append(tr.Nodes, repo.Node{Name: name, Type: repo.NodeDir, Mode: 0o755 | uint32(os.ModeDir), Subtree: &id, ModTime: time.Unix(1_700_000_000, 0)})
		}
		tr.Sort()
		id, err := r.SaveTree(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	tree := saveDir(root)
	for i := range lay.Disks {
		d := &lay.Disks[i]
		if h, ok := head[d.Name]; ok {
			d.Head = save(h)[0]
		}
		for k := range d.Partitions {
			p := &d.Partitions[k]
			if b, ok := raw[d.Name+"/"+strconv.Itoa(p.Number)]; ok {
				p.Raw = save(b)
			}
		}
	}
	if err := r.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	return r, &repo.Snapshot{Tree: tree, System: lay}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput() // #nosec G204 -- test helper with fixed tools
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}

// attachParts attaches an image with its partitions and returns the loop
// device; it is detached when the test ends.
func attachParts(t *testing.T, img string) string {
	t.Helper()
	loop := strings.TrimSpace(run(t, "losetup", "--find", "--show", "--partscan", img))
	t.Cleanup(func() { _ = exec.Command("losetup", "-d", loop).Run() })
	return loop
}

func waitFor(t *testing.T, dev string) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(dev); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s did not appear", dev)
}

// mountRO mounts a block device read-only and returns the folder.
func mountRO(t *testing.T, dev string) string {
	t.Helper()
	waitFor(t, dev)
	mp := t.TempDir()
	run(t, "mount", "-o", "ro", dev, mp)
	t.Cleanup(func() { _ = exec.Command("umount", mp).Run() })
	return mp
}

func blkidDev(dev, tag string) string {
	out, _ := exec.Command("blkid", "-p", "-o", "value", "-s", tag, dev).Output()
	return strings.TrimSpace(string(out))
}

func readHead(t *testing.T, img string, n int) []byte {
	t.Helper()
	f, err := os.Open(img) // #nosec G304 -- test image
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b := make([]byte, n)
	if _, err := io.ReadFull(f, b); err != nil {
		t.Fatal(err)
	}
	return b
}

func checkFile(t *testing.T, root, path string, want []byte, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, path)
	got, err := os.ReadFile(p) // #nosec G304 -- file of the restored test system
	if err != nil {
		t.Errorf("%s: %v", path, err)
		return
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs: %d bytes, want %d", path, len(got), len(want))
	}
	if mode != 0 {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", path, fi.Mode().Perm(), mode)
		}
	}
}

const (
	gptESP   = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
	gptLinux = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
	gptSwap  = "0657FD6D-A4AB-43C4-84E5-0933C84B4F4F"
	gptBIOS  = "21686148-6449-6E6F-744E-656564454649"
	gptLVM   = "E6D6D379-F507-44C2-A23C-238F2A3DF928"
)

// A UEFI system on GPT (EFI system partition, ext4 root, swap) comes back
// with the disk GUID, the partition GUIDs, types and names, the file
// system UUIDs and labels, every file, and the fallback boot loader
// \EFI\BOOT\BOOTX64.EFI copied from the distribution's shim.
func TestRestoreSystemGPTUEFI(t *testing.T) {
	needRestoreTools(t, "sgdisk", "mkfs.vfat", "mkswap")
	const mib = 1 << 20
	shim, grub, big := randomBytes(64<<10), randomBytes(96<<10), randomBytes(24*mib)
	files := []tfile{
		{path: "etc/hostname", data: []byte("uefi-host\n")},
		{path: "etc/fstab", data: []byte("UUID=7d1c2f5e-0a3b-4c6d-9e8f-102030405060 / ext4 errors=remount-ro 0 1\nUUID=ABCD-1234 /boot/efi vfat umask=0077 0 1\nUUID=5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7081 none swap sw 0 0\n")},
		{path: "usr/local/bin/tool", data: []byte("#!/bin/sh\necho ok\n"), mode: 0o755},
		{path: "usr/local/bin/tool-link", link: "tool"},
		{path: "var/lib/data/big.bin", data: big, mode: 0o600},
		{path: "boot/efi/EFI/debian/shimx64.efi", data: shim},
		{path: "boot/efi/EFI/debian/grubx64.efi", data: grub},
		{path: "boot/efi/EFI/debian/grub.cfg", data: []byte("search.fs_uuid 7d1c2f5e-0a3b-4c6d-9e8f-102030405060 root\n")},
	}
	lay := &repo.SystemLayout{OS: "Debian GNU/Linux 13 (trixie)", Hostname: "uefi-host", UEFI: true, Arch: "amd64",
		Disks: []repo.SystemDisk{{Name: "vda", Size: 1 << 30, SectorSize: 512, Table: "gpt", ID: "6A7B2C3D-4E5F-4071-8293-A4B5C6D7E8F9",
			Partitions: []repo.SystemPartition{
				{Number: 1, Start: 1 * mib, Size: 64 * mib, Type: gptESP, UUID: "11112222-3333-4444-5555-666677778888", Name: "EFI System", Content: "fs"},
				{Number: 2, Start: 65 * mib, Size: 700 * mib, Type: gptLinux, UUID: "22223333-4444-5555-6666-777788889999", Name: "root", Content: "fs"},
				{Number: 3, Start: 765 * mib, Size: 128 * mib, Type: gptSwap, UUID: "33334444-5555-6666-7777-88889999AAAA", Name: "swap", Content: "swap"},
			}}},
		FileSystems: []repo.SystemFS{
			{Device: "vda2", Type: "ext4", UUID: "7d1c2f5e-0a3b-4c6d-9e8f-102030405060", Label: "rootfs", MountPoint: "/", Size: 700 * mib, Used: 30 * mib},
			{Device: "vda1", Type: "vfat", UUID: "ABCD-1234", Label: "ESP", MountPoint: "/boot/efi", Size: 64 * mib},
		},
		Swap: []repo.SystemFS{{Device: "vda3", Type: "swap", UUID: "5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7081", Size: 128 * mib}},
	}
	head := randomBytes(mib)
	r, sn := buildSystem(t, files, lay, map[string][]byte{"vda": head}, nil)

	img := sparseImage(t, 1<<30)
	res, err := Restore(context.Background(), r, sn, RestoreOptions{Target: img})
	if err != nil {
		t.Fatalf("restore: %v (result %+v)", err, res)
	}
	if err := res.Err(); err != nil {
		t.Fatalf("restore reported file errors: %v %q", err, res.Errors)
	}
	if res.Partitions != 3 {
		t.Errorf("%d partitions restored, want 3", res.Partitions)
	}
	if !strings.Contains(res.Boot, "EFI/debian/shimx64.efi installed as the default boot loader") {
		t.Errorf("boot %q", res.Boot)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "partition 3 grown") {
		t.Errorf("notes %q should say the last partition grew", res.Notes)
	}

	// Partition table: valid, same disk GUID, partition GUIDs, types, names, starts.
	if out := run(t, "sgdisk", "-v", img); !strings.Contains(out, "No problems found") {
		t.Errorf("sgdisk -v:\n%s", out)
	}
	if got := blkidDev(img, "PTUUID"); !strings.EqualFold(got, lay.Disks[0].ID) {
		t.Errorf("disk GUID %q, want %s", got, lay.Disks[0].ID)
	}
	for _, p := range lay.Disks[0].Partitions {
		info := run(t, "sgdisk", "-i", strconv.Itoa(p.Number), img)
		for _, want := range []string{"Partition GUID code: " + p.Type, "Partition unique GUID: " + p.UUID, "Partition name: '" + p.Name + "'", "First sector: " + strconv.FormatUint(p.Start/512, 10) + " "} {
			if !strings.Contains(info, want) {
				t.Errorf("partition %d: %q missing in\n%s", p.Number, want, info)
			}
		}
	}
	// The protective MBR keeps its boot code area from the backup; the GPT behind it stays valid (checked above).
	if got := readHead(t, img, 440); !bytes.Equal(got, head[:440]) {
		t.Error("boot code area (first 440 bytes) not restored")
	}

	loop := attachParts(t, img)
	esp, rootDev, swapDev := loop+"p1", loop+"p2", loop+"p3"
	waitFor(t, swapDev)
	for _, c := range []struct{ dev, tag, want string }{
		{rootDev, "UUID", "7d1c2f5e-0a3b-4c6d-9e8f-102030405060"}, {rootDev, "LABEL", "rootfs"}, {rootDev, "TYPE", "ext4"},
		{esp, "UUID", "ABCD-1234"}, {esp, "LABEL", "ESP"}, {esp, "TYPE", "vfat"},
		{swapDev, "UUID", "5e6f7a8b-9c0d-4e1f-8a2b-3c4d5e6f7081"}, {swapDev, "TYPE", "swap"},
	} {
		if got := blkidDev(c.dev, c.tag); !strings.EqualFold(got, c.want) {
			t.Errorf("%s %s = %q, want %q", c.dev, c.tag, got, c.want)
		}
	}
	root := mountRO(t, rootDev)
	checkFile(t, root, "etc/hostname", []byte("uefi-host\n"), 0o644)
	checkFile(t, root, "usr/local/bin/tool", []byte("#!/bin/sh\necho ok\n"), 0o755)
	checkFile(t, root, "var/lib/data/big.bin", big, 0o600)
	if l, err := os.Readlink(filepath.Join(root, "usr/local/bin/tool-link")); err != nil || l != "tool" {
		t.Errorf("symlink: %q %v", l, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "boot/efi")); len(entries) != 0 {
		t.Errorf("the ESP files landed on the root file system too (%d entries)", len(entries))
	}
	efi := mountRO(t, esp)
	checkFile(t, efi, "EFI/debian/shimx64.efi", shim, 0)
	checkFile(t, efi, "EFI/debian/grubx64.efi", grub, 0)
	checkFile(t, efi, "EFI/BOOT/BOOTX64.EFI", shim, 0)
	checkFile(t, efi, "EFI/BOOT/grubx64.efi", grub, 0)
}

// A BIOS system on an MBR disk: the label id, the partition types and the
// boot flag come back, the boot code (440 bytes) and the gap before the
// first partition (GRUB's core image) are written from the backup, and the
// root partition, the last one, shrinks to fit a smaller target.
func TestRestoreSystemMBRBIOS(t *testing.T) {
	needRestoreTools(t, "sfdisk", "mkswap")
	const mib = 1 << 20
	data := randomBytes(8 * mib)
	files := []tfile{
		{path: "etc/hostname", data: []byte("bios-host\n")},
		{path: "etc/fstab", data: []byte("UUID=9a8b7c6d-5e4f-4321-8765-0fedcba98765 / ext4 errors=remount-ro 0 1\n")},
		{path: "home/user/data.bin", data: data, mode: 0o640},
		{path: "tmp", dir: true},
	}
	lay := &repo.SystemLayout{OS: "Debian GNU/Linux 12 (bookworm)", Hostname: "bios-host", Arch: "amd64",
		Disks: []repo.SystemDisk{{Name: "sda", Size: 3 << 30, SectorSize: 512, Table: "dos", ID: "0x1a2b3c4d",
			Partitions: []repo.SystemPartition{
				{Number: 1, Start: 1 * mib, Size: 64 * mib, Type: "0x82", Content: "swap"},
				{Number: 2, Start: 65 * mib, Size: 2048 * mib, Type: "0x83", Flags: "0x80", Content: "fs"},
			}}},
		FileSystems: []repo.SystemFS{{Device: "sda2", Type: "ext4", UUID: "9a8b7c6d-5e4f-4321-8765-0fedcba98765", MountPoint: "/", Size: 2048 * mib, Used: 40 * mib}},
		Swap:        []repo.SystemFS{{Device: "sda1", Type: "swap", UUID: "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", Size: 64 * mib}},
	}
	head := randomBytes(mib)
	r, sn := buildSystem(t, files, lay, map[string][]byte{"sda": head}, nil)

	img := sparseImage(t, 640*mib) // smaller than the 2 GiB root partition of the backup
	res, err := Restore(context.Background(), r, sn, RestoreOptions{Target: img})
	if err != nil {
		t.Fatalf("restore: %v (result %+v)", err, res)
	}
	if err := res.Err(); err != nil {
		t.Fatalf("restore reported file errors: %v %q", err, res.Errors)
	}
	if res.Boot != "BIOS: boot code restored" {
		t.Errorf("boot %q", res.Boot)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "partition 2 shrunk") {
		t.Errorf("notes %q should say the root partition shrank", res.Notes)
	}
	dump := run(t, "sfdisk", "-d", img)
	if !strings.Contains(dump, "label-id: 0x1a2b3c4d") {
		t.Errorf("label id missing:\n%s", dump)
	}
	var p1, p2 string
	for _, l := range strings.Split(dump, "\n") {
		switch {
		case strings.HasPrefix(l, img+"1 "):
			p1 = l
		case strings.HasPrefix(l, img+"2 "):
			p2 = l
		}
	}
	if !strings.Contains(p1, "start=        2048") || !strings.Contains(p1, "type=82") || strings.Contains(p1, "bootable") {
		t.Errorf("partition 1: %q", p1)
	}
	if !strings.Contains(p2, "start=      133120") || !strings.Contains(p2, "type=83") || !strings.Contains(p2, "bootable") {
		t.Errorf("partition 2: %q", p2)
	}
	b := readHead(t, img, mib)
	if !bytes.Equal(b[:440], head[:440]) {
		t.Error("MBR boot code (first 440 bytes) not restored")
	}
	if !bytes.Equal(b[512:], head[512:]) {
		t.Error("the gap before the first partition (GRUB core image) not restored")
	}

	loop := attachParts(t, img)
	if got := blkidDev(loop+"p1", "UUID"); got != "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d" {
		t.Errorf("swap UUID %q", got)
	}
	if got := blkidDev(loop+"p2", "UUID"); got != "9a8b7c6d-5e4f-4321-8765-0fedcba98765" {
		t.Errorf("root UUID %q", got)
	}
	root := mountRO(t, loop+"p2")
	checkFile(t, root, "etc/hostname", []byte("bios-host\n"), 0o644)
	checkFile(t, root, "home/user/data.bin", data, 0o640)
	if fi, err := os.Stat(filepath.Join(root, "tmp")); err != nil || !fi.IsDir() {
		t.Errorf("empty folder tmp: %v", err)
	}
}

// LVM on GPT with a BIOS boot partition, the usual server layout: the
// physical volume gets its UUID back, the volume group its metadata
// (vgcfgrestore), the logical volumes their file systems and swap with
// their UUIDs; the BIOS boot partition is written as blocks.
func TestRestoreSystemLVM(t *testing.T) {
	needRestoreTools(t, "sgdisk", "mkswap", "pvcreate", "vgcreate", "lvcreate", "vgcfgbackup", "vgcfgrestore", "vgchange", "vgremove", "pvremove", "pvs", "vgs")
	const mib = 1 << 20
	vg := "bztest" + hex.EncodeToString(randomBytes(4))
	cfg, pvUUID := lvmMetadata(t, vg)

	data := randomBytes(16 * mib)
	files := []tfile{
		{path: "etc/hostname", data: []byte("lvm-host\n")},
		{path: "etc/fstab", data: []byte("/dev/mapper/" + vg + "-root / ext4 errors=remount-ro 0 1\n/dev/mapper/" + vg + "-swap none swap sw 0 0\n")},
		{path: "srv/data.bin", data: data},
	}
	lay := &repo.SystemLayout{OS: "Ubuntu 24.04 LTS", Hostname: "lvm-host", Arch: "amd64",
		Disks: []repo.SystemDisk{{Name: "sdb", Size: 1 << 30, SectorSize: 512, Table: "gpt", ID: "0F1E2D3C-4B5A-4968-8776-A5B4C3D2E1F0",
			Partitions: []repo.SystemPartition{
				{Number: 1, Start: 1 * mib, Size: 1 * mib, Type: gptBIOS, UUID: "44445555-6666-7777-8888-9999AAAABBBB", Content: "bios_grub"},
				{Number: 2, Start: 2 * mib, Size: 256 * mib, Type: gptLVM, UUID: "55556666-7777-8888-9999-AAAABBBBCCCC", Content: "lvm", PVUUID: pvUUID, VG: vg},
			}}},
		VGs:         []repo.SystemVG{{Name: vg, Config: cfg}},
		FileSystems: []repo.SystemFS{{Device: vg + "/root", Type: "ext4", UUID: "6b5a4c3d-2e1f-4a0b-9c8d-7e6f5a4b3c2d", Label: "lvroot", MountPoint: "/", Size: 120 * mib, Used: 30 * mib}},
		Swap:        []repo.SystemFS{{Device: vg + "/swap", Type: "swap", UUID: "7c6b5a4d-3e2f-4b1a-8d9c-0e1f2a3b4c5d", Size: 32 * mib}},
	}
	grubCore := randomBytes(mib)
	r, sn := buildSystem(t, files, lay, map[string][]byte{"sdb": randomBytes(mib)}, map[string][]byte{"sdb/1": grubCore})

	img := sparseImage(t, 512*mib)
	res, err := Restore(context.Background(), r, sn, RestoreOptions{Target: img})
	if err != nil {
		t.Fatalf("restore: %v (result %+v)", err, res)
	}
	if err := res.Err(); err != nil {
		t.Fatalf("restore reported file errors: %v %q", err, res.Errors)
	}

	loop := attachParts(t, img)
	pv := loop + "p2"
	waitFor(t, pv)
	b := readHead(t, loop+"p1", mib)
	if !bytes.Equal(b, grubCore) {
		t.Error("BIOS boot partition not restored block for block")
	}
	dev := []string{"--devices", pv}
	if got := strings.TrimSpace(run(t, "pvs", append(dev, "--noheadings", "-o", "pv_uuid", pv)...)); got != pvUUID {
		t.Errorf("PV UUID %q, want %q", got, pvUUID)
	}
	run(t, "vgchange", append(dev, "-ay", vg)...)
	t.Cleanup(func() { _ = exec.Command("vgchange", "--devices", pv, "-an", vg).Run() })
	lvRoot, lvSwap := "/dev/"+vg+"/root", "/dev/"+vg+"/swap"
	waitFor(t, lvSwap)
	if got := blkidDev(lvRoot, "UUID"); got != "6b5a4c3d-2e1f-4a0b-9c8d-7e6f5a4b3c2d" {
		t.Errorf("root LV UUID %q", got)
	}
	if got := blkidDev(lvRoot, "LABEL"); got != "lvroot" {
		t.Errorf("root LV label %q", got)
	}
	if got := blkidDev(lvSwap, "UUID"); got != "7c6b5a4d-3e2f-4b1a-8d9c-0e1f2a3b4c5d" {
		t.Errorf("swap LV UUID %q", got)
	}
	root := mountRO(t, lvRoot)
	checkFile(t, root, "etc/hostname", []byte("lvm-host\n"), 0o644)
	checkFile(t, root, "srv/data.bin", data, 0o644)
}

// lvmMetadata creates a volume group with a root and a swap volume on a
// scratch loop device, returns its vgcfgbackup text and the PV UUID, and
// removes it again, as if the metadata came from the backed up machine.
func lvmMetadata(t *testing.T, vg string) (string, string) {
	t.Helper()
	loop := strings.TrimSpace(run(t, "losetup", "--find", "--show", sparseImage(t, 256<<20)))
	dev := []string{"--devices", loop}
	cleanup := func() {
		_ = exec.Command("vgchange", "--devices", loop, "-an", vg).Run()
		_ = exec.Command("vgremove", "--devices", loop, "-ff", "-y", vg).Run()
		_ = exec.Command("pvremove", "--devices", loop, "-ff", "-y", loop).Run()
		_ = exec.Command("losetup", "-d", loop).Run()
	}
	t.Cleanup(cleanup)
	run(t, "pvcreate", append(dev, "-ff", "-y", loop)...)
	run(t, "vgcreate", append(dev, vg, loop)...)
	run(t, "lvcreate", append(dev, "-y", "-n", "root", "-L", "120M", vg)...)
	run(t, "lvcreate", append(dev, "-y", "-n", "swap", "-L", "32M", vg)...)
	f := filepath.Join(t.TempDir(), "vgcfg")
	run(t, "vgcfgbackup", append(dev, "-f", f, vg)...)
	cfg, err := os.ReadFile(f) // #nosec G304 -- file written by vgcfgbackup above
	if err != nil {
		t.Fatal(err)
	}
	pvUUID := strings.TrimSpace(run(t, "pvs", append(dev, "--noheadings", "-o", "pv_uuid", loop)...))
	cleanup()
	return string(cfg), pvUUID
}
