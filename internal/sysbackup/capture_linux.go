// Package sysbackup backs up and restores whole Linux systems: all local
// file systems as files plus the disk layout (partitions, LVM, file system
// UUIDs, boot code), so the machine can be recreated on an empty disk or as
// a virtual machine. This is the approach of Relax-and-Recover: Linux has
// no built-in snapshot of a running disk, but a file backup of each file
// system is consistent per file and the layout makes it bootable again.
package sysbackup

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/max-zit/backupzit/internal/repo"
)

// Supported file systems; others (network, pseudo) are not part of a system
// backup.
var localFS = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "vfat": true, "btrfs": true}

// Bios boot partition (GRUB core image on GPT disks).
const biosBootType = "21686148-6449-6e6f-744e-656564454649"

var command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- fixed program; arguments are separate values, no shell
	cmd.Env = cLocale(os.Environ())                // output is parsed: untranslated (review R1-3)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Capture records the layout of the disks that hold the mounted local file
// systems and returns the mount points to back up (in order).
func Capture(ctx context.Context, r *repo.Repository) (*repo.SystemLayout, []string, error) {
	// Ask only for the columns this lsblk knows (#123); a failed --help asks
	// for all of them as before.
	help, _ := command(ctx, "lsblk", "--help")
	cols := lsblkColumns(help)
	out, err := command(ctx, "lsblk", "-J", "-b", "-o", strings.Join(cols, ","))
	if err != nil {
		return nil, nil, err
	}
	devices, err := parseLsblk(out)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Contains(cols, "FSUSED") {
		fillUsed(devices)
	}
	host, _ := os.Hostname()
	lay := &repo.SystemLayout{OS: osName(), Hostname: host, Arch: runtime.GOARCH}
	if _, err := os.Stat("/sys/firmware/efi"); err == nil {
		lay.UEFI = true
	}
	if k, err := command(ctx, "uname", "-r"); err == nil {
		lay.Kernel = strings.TrimSpace(string(k))
	}
	if b, err := os.ReadFile("/etc/fstab"); err == nil {
		lay.Fstab = string(b)
	}

	vgs, err := captureDisks(ctx, r, lay, devices)
	if err != nil {
		return nil, nil, err
	}
	if len(lay.FileSystems) == 0 {
		return nil, nil, fmt.Errorf("no local file systems found")
	}
	for vg := range vgs {
		cfg, err := vgConfig(ctx, vg)
		if err != nil {
			return nil, nil, err
		}
		lay.VGs = append(lay.VGs, repo.SystemVG{Name: vg, Config: cfg})
	}
	sort.Slice(lay.VGs, func(i, j int) bool { return lay.VGs[i].Name < lay.VGs[j].Name })
	sort.SliceStable(lay.FileSystems, func(i, j int) bool { return len(lay.FileSystems[i].MountPoint) < len(lay.FileSystems[j].MountPoint) })
	var paths []string
	for _, fs := range lay.FileSystems {
		if fs.Type == "btrfs" {
			return nil, nil, fmt.Errorf("%s is btrfs; btrfs systems are not supported yet", fs.MountPoint)
		}
		paths = append(paths, fs.MountPoint)
	}
	for _, mp := range lay.FilesOnly {
		if !slices.Contains(paths, mp) {
			paths = append(paths, mp)
		}
	}
	return lay, paths, nil
}

// captureDisks records the disks that hold mounted local file systems and
// returns the volume groups on them. A disk whose layout cannot be
// recorded (a partition table other than GPT or MBR, LUKS, software RAID)
// is left out of the layout with a warning, its files are still backed up
// (FilesOnly); only the disk with / has to be recorded.
func captureDisks(ctx context.Context, r *repo.Repository, lay *repo.SystemLayout, devices []lsblkDev) (map[string]bool, error) {
	vgs := map[string]bool{}
	for _, disk := range devices {
		if disk.Type != "disk" || !holdsSystem(disk) {
			continue
		}
		c := &diskCapture{ctx: ctx, r: r, vgs: map[string]bool{}}
		sd, err := c.disk(disk)
		if err != nil {
			mounts := localMounts(disk)
			if slices.Contains(mounts, "/") {
				return nil, err
			}
			lay.Warnings = append(lay.Warnings, fmt.Sprintf("disk %s left out of the disk layout: %v; its files (%s) are backed up, restore them with a file restore",
				disk.Name, err, strings.Join(mounts, ", ")))
			lay.FilesOnly = append(lay.FilesOnly, mounts...)
			continue
		}
		lay.Disks = append(lay.Disks, sd)
		lay.FileSystems = append(lay.FileSystems, c.fs...)
		lay.Swap = append(lay.Swap, c.swap...)
		for vg := range c.vgs {
			vgs[vg] = true
		}
	}
	return vgs, nil
}

// localMounts lists the mount points of the local file systems on d.
func localMounts(d lsblkDev) []string {
	var out []string
	if localFS[d.FSType] {
		m := d.mounts()
		sort.Slice(m, func(i, j int) bool { return len(m[i]) < len(m[j]) })
		if len(m) > 0 {
			out = append(out, m[0])
		}
	}
	for _, c := range d.Children {
		out = append(out, localMounts(c)...)
	}
	return out
}

// diskCapture collects one disk; its results count only when the whole
// disk could be recorded.
type diskCapture struct {
	ctx  context.Context
	r    *repo.Repository
	fs   []repo.SystemFS
	swap []repo.SystemFS
	vgs  map[string]bool
}

func (c *diskCapture) disk(disk lsblkDev) (repo.SystemDisk, error) {
	sd := repo.SystemDisk{Name: disk.Name, Model: strings.TrimSpace(disk.Model), Size: disk.Size, SectorSize: max(disk.LogSec, 512),
		Table: disk.PTType, ID: disk.PTUUID}
	if sd.Table == "" {
		// A file system, physical volume or swap area on the whole disk
		// (common for data disks of VMs): one partition 0 stands for it.
		sd.Table, sd.ID = "none", ""
		sp := repo.SystemPartition{Number: 0, Start: 0, Size: disk.Size}
		if err := c.content(&sp, disk); err != nil {
			return sd, err
		}
		if sp.Content == "" || sp.Content == "raw" {
			return sd, fmt.Errorf("no file system, LVM or swap directly on the disk (%s)", orNone(disk.FSType))
		}
		sd.Partitions = []repo.SystemPartition{sp}
		return sd, nil
	}
	if sd.Table != "gpt" && sd.Table != "dos" {
		return sd, fmt.Errorf("partition table %q is not supported (GPT or MBR needed)", disk.PTType)
	}
	head, err := readBlocks(disk.Path, 0, 1<<20)
	if err != nil {
		return sd, fmt.Errorf("read the start of %s: %w", disk.Path, err)
	}
	if sd.Head, _, err = c.r.SaveBlob(c.ctx, repo.DataBlob, head); err != nil {
		return sd, err
	}
	for _, part := range disk.Children {
		if part.Type != "part" {
			continue
		}
		sp, err := partitionInfo(part)
		if err != nil {
			return sd, err
		}
		if err := c.content(&sp, part); err != nil {
			return sd, err
		}
		sd.Partitions = append(sd.Partitions, sp)
	}
	return sd, nil
}

func orNone(s string) string {
	if s == "" {
		return "nothing recognized"
	}
	return s
}

// content records what is on a partition (or on a whole disk, number 0).
func (c *diskCapture) content(sp *repo.SystemPartition, part lsblkDev) error {
	switch {
	case localFS[part.FSType] && len(part.mounts()) > 0:
		sp.Content = "fs"
		c.fs = append(c.fs, fsInfo(c.ctx, part, part.Name))
	case part.FSType == "swap":
		sp.Content = "swap"
		c.swap = append(c.swap, repo.SystemFS{Device: part.Name, Type: "swap", UUID: part.UUID, Label: part.Label, Size: part.Size})
	case part.FSType == "LVM2_member":
		sp.Content = "lvm"
		sp.PVUUID = part.UUID
		for _, lv := range part.Children {
			vg, lvName := lvNames(c.ctx, lv.Path)
			if vg == "" {
				continue
			}
			sp.VG = vg
			c.vgs[vg] = true
			dev := vg + "/" + lvName
			switch {
			case localFS[lv.FSType] && len(lv.mounts()) > 0:
				c.fs = append(c.fs, fsInfo(c.ctx, lv, dev))
			case lv.FSType == "swap":
				c.swap = append(c.swap, repo.SystemFS{Device: dev, Type: "swap", UUID: lv.UUID, Label: lv.Label, Size: lv.Size})
			}
		}
	case sp.Number > 0 && (strings.EqualFold(part.PartType, biosBootType) || (part.FSType == "" && part.Size <= 16<<20)):
		// BIOS boot partition (GRUB core) or other small raw area.
		sp.Content = "raw"
		if strings.EqualFold(part.PartType, biosBootType) {
			sp.Content = "bios_grub"
		}
		data, err := readBlocks(part.Path, 0, part.Size)
		if err != nil {
			return fmt.Errorf("read %s: %w", part.Path, err)
		}
		for off := 0; off < len(data); off += 1 << 20 {
			id, _, err := c.r.SaveBlob(c.ctx, repo.DataBlob, data[off:min(off+1<<20, len(data))])
			if err != nil {
				return err
			}
			sp.Raw = append(sp.Raw, id)
		}
	case part.FSType == "crypto_LUKS":
		return fmt.Errorf("%s is encrypted (LUKS); encrypted system disks are not supported yet", part.Path)
	case part.FSType == "linux_raid_member":
		return fmt.Errorf("%s is part of a software RAID; RAID systems are not supported yet", part.Path)
	}
	return nil
}

// holdsSystem reports whether a disk carries a mounted local file system
// (directly or through LVM).
func holdsSystem(d lsblkDev) bool {
	if localFS[d.FSType] && len(d.mounts()) > 0 {
		return true
	}
	for _, c := range d.Children {
		if holdsSystem(c) {
			return true
		}
	}
	return false
}

func partitionInfo(p lsblkDev) (repo.SystemPartition, error) {
	sys := filepath.Join("/sys/class/block", p.Name)
	num, err := readInt(filepath.Join(sys, "partition"))
	if err != nil {
		return repo.SystemPartition{}, fmt.Errorf("partition number of %s: %w", p.Name, err)
	}
	start, err := readInt(filepath.Join(sys, "start"))
	if err != nil {
		return repo.SystemPartition{}, fmt.Errorf("start of %s: %w", p.Name, err)
	}
	return repo.SystemPartition{Number: int(num), Start: uint64(start) * 512, Size: p.Size, Type: strings.ToLower(p.PartType), // #nosec G115 -- disk sizes are below 2^63
		UUID: strings.ToLower(p.PartUUID), Name: p.PartLabel, Flags: p.PartFlags}, nil
}

func readInt(p string) (int64, error) {
	b, err := os.ReadFile(p) // #nosec G304 -- system files read for the backup or written to the restored system
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

func readBlocks(dev string, off int64, n uint64) ([]byte, error) {
	f, err := os.Open(dev) // #nosec G304 -- system files read for the backup or written to the restored system
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	k, err := f.ReadAt(buf, off)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return buf[:k], nil
}

// fsInfo describes a mounted file system and how to recreate it.
func fsInfo(ctx context.Context, d lsblkDev, dev string) repo.SystemFS {
	m := d.mounts()
	sort.Slice(m, func(i, j int) bool { return len(m[i]) < len(m[j]) })
	fs := repo.SystemFS{Device: dev, Type: d.FSType, UUID: d.UUID, Label: d.Label, MountPoint: m[0], Size: d.Size, Used: d.FSUsed}
	switch d.FSType {
	case "ext2", "ext3", "ext4":
		if out, err := command(ctx, "tune2fs", "-l", d.Path); err == nil {
			var feats []string
			sc := bufio.NewScanner(bytes.NewReader(out))
			for sc.Scan() {
				k, v, ok := strings.Cut(sc.Text(), ":")
				if !ok {
					continue
				}
				v = strings.TrimSpace(v)
				switch strings.TrimSpace(k) {
				case "Filesystem features":
					for _, f := range strings.Fields(v) {
						switch f {
						case "needs_recovery", "orphan_present", "recover", "snapshot_bitmap", "mmp":
							continue
						}
						feats = append(feats, f)
					}
				case "Block size":
					fs.MkfsArgs = append(fs.MkfsArgs, "-b", v)
				case "Inode size":
					fs.MkfsArgs = append(fs.MkfsArgs, "-I", v)
				}
			}
			if len(feats) > 0 {
				fs.MkfsArgs = append(fs.MkfsArgs, "-O", "none,"+strings.Join(feats, ","))
			}
		}
	case "vfat":
		ver := d.FSVer
		if ver == "" { // lsblk before 2.36 has no FSVER column (#123)
			if out, err := command(ctx, "blkid", "-o", "value", "-s", "VERSION", d.Path); err == nil {
				ver = strings.TrimSpace(string(out))
			}
		}
		switch ver {
		case "FAT12":
			fs.MkfsArgs = []string{"-F", "12"}
		case "FAT16":
			fs.MkfsArgs = []string{"-F", "16"}
		default:
			fs.MkfsArgs = []string{"-F", "32"}
		}
	case "xfs":
		// Recreate with the on-disk features of the original so older
		// kernels and boot loaders can read it.
		if out, err := command(ctx, "xfs_info", m[0]); err == nil {
			s := string(out)
			var opts []string
			for _, f := range []string{"crc", "finobt", "rmapbt", "reflink", "bigtime", "inobtcount"} {
				if v := xfsFlag(s, f); v != "" {
					opts = append(opts, f+"="+v)
				}
			}
			if len(opts) > 0 {
				fs.MkfsArgs = []string{"-m", strings.Join(opts, ",")}
			}
		}
	}
	return fs
}

func xfsFlag(info, name string) string {
	i := strings.Index(info, name+"=")
	if i < 0 {
		return ""
	}
	v := info[i+len(name)+1:]
	if j := strings.IndexAny(v, " ,\n"); j >= 0 {
		v = v[:j]
	}
	return v
}

func lvNames(ctx context.Context, path string) (vg, lv string) {
	out, err := command(ctx, "lvs", "--noheadings", "-o", "vg_name,lv_name", path)
	if err != nil {
		return "", ""
	}
	f := strings.Fields(string(out))
	if len(f) != 2 {
		return "", ""
	}
	return f[0], f[1]
}

func vgConfig(ctx context.Context, vg string) (string, error) {
	tmp, err := os.CreateTemp("", "bz-vg-*")
	if err != nil {
		return "", err
	}
	_ = tmp.Close()
	defer os.Remove(tmp.Name())
	if _, err := command(ctx, "vgcfgbackup", "-f", tmp.Name(), vg); err != nil {
		return "", err
	}
	b, err := os.ReadFile(tmp.Name())
	return string(b), err
}

func osName() string {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "Linux"
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return "Linux"
}

// fillUsed sets the used size of the mounted file systems from statfs where
// lsblk cannot tell it (util-linux before 2.33 has no FSUSED column): a restore
// sizes the new file systems by it.
func fillUsed(devs []lsblkDev) {
	for i := range devs {
		if m := devs[i].mounts(); len(m) > 0 && devs[i].FSUsed == 0 {
			var st syscall.Statfs_t
			if syscall.Statfs(m[0], &st) == nil {
				devs[i].FSUsed = (st.Blocks - st.Bfree) * uint64(st.Bsize) // #nosec G115 -- block size is positive
			}
		}
		fillUsed(devs[i].Children)
	}
}
