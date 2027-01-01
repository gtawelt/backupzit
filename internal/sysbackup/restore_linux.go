package sysbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/restorer"
)

type restoreJob struct {
	ctx    context.Context
	r      *repo.Repository
	sn     *repo.Snapshot
	lay    *repo.SystemLayout
	disks  []*targetDisk // the disks restored, the one given as Disk first
	opts   RestoreOptions
	res    *RestoreResult
	tmp    string // private folder around mnt
	mnt    string
	mounts []string // mounted paths, in mount order
	vgs    []string // activated volume groups
}

// targetDisk is a disk of the backup and the disk it is restored onto.
type targetDisk struct {
	j      *restoreJob
	disk   *repo.SystemDisk
	target string
	dev    string // whole-disk device used for partitioning
	loop   string // loop device we attached ("" if none)
	parts  map[int]repo.SystemPartition
	sector uint64         // logical sector size of the target
	sizes  map[int]uint64 // new partition sizes
}

func (j *restoreJob) log(format string, args ...any) {
	if j.opts.Log != nil {
		j.opts.Log(fmt.Sprintf(format, args...))
	}
}

// Restore recreates the system of sn on opts.Target.
func Restore(ctx context.Context, r *repo.Repository, sn *repo.Snapshot, opts RestoreOptions) (*RestoreResult, error) {
	if sn.System == nil {
		return nil, fmt.Errorf("snapshot %s is not a system backup", sn.ID.Short())
	}
	if os.Geteuid() != 0 {
		return nil, errors.New("a system restore must run as root")
	}
	if err := checkLayout(sn.System); err != nil { // before anything is written (S10)
		return nil, err
	}
	if !hasRoot(sn.System) {
		return nil, errors.New("the root file system is not in the disk layout of this backup (it was on a thin, cached or RAID logical volume), so the machine cannot be recreated; restore its files instead")
	}
	j := &restoreJob{ctx: ctx, r: r, sn: sn, lay: sn.System, opts: opts, res: &RestoreResult{Target: opts.Target}}
	if err := j.pickDisks(); err != nil {
		return nil, err
	}
	defer j.cleanup()
	steps := []struct {
		name string
		fn   func() error
	}{
		{"check target", j.checkTarget},
		{"check volume groups", j.sameVG},
		{"release target", j.releaseTarget},
		{"partition", j.eachDisk((*targetDisk).partition)},
		{"boot code", j.eachDisk((*targetDisk).bootCode)},
		{"LVM", j.lvm},
		{"file systems", j.mkfs},
		{"mount", j.mount},
		{"files", j.files},
		{"fstab", j.fstab},
		{"boot loader", j.bootloader},
	}
	for _, s := range steps {
		if err := ctx.Err(); err != nil {
			return j.res, err
		}
		j.log("%s", s.name)
		if err := s.fn(); err != nil {
			return j.res, fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return j.res, nil
}

// pickDisks selects the source disks: Disk (default: the disk with /)
// onto Target and the disks of Disks onto theirs.
func (j *restoreJob) pickDisks() error {
	if len(j.lay.Disks) == 0 {
		return errors.New("the backup has no disk layout")
	}
	j.lay = withGroups(j.lay)
	find := func(name string) *repo.SystemDisk {
		for i := range j.lay.Disks {
			if j.lay.Disks[i].Name == name {
				return &j.lay.Disks[i]
			}
		}
		return nil
	}
	name := j.opts.Disk
	switch {
	case name != "":
	case len(j.lay.Disks) == 1:
		name = j.lay.Disks[0].Name
	default:
		if name = j.lay.RootDisk(); name == "" {
			return fmt.Errorf("the system used %d disks and none holds /; choose the disk to restore", len(j.lay.Disks))
		}
	}
	add := func(name, target string) error {
		d := find(name)
		if d == nil {
			return fmt.Errorf("the backup has no disk %s", name)
		}
		for _, t := range j.disks {
			if t.disk.Name == name {
				return fmt.Errorf("disk %s is given twice", name)
			}
			if t.target == target {
				return fmt.Errorf("%s is the target of disks %s and %s; each disk needs its own target", target, t.disk.Name, name)
			}
		}
		td := &targetDisk{j: j, disk: d, target: target, parts: map[int]repo.SystemPartition{}, sizes: map[int]uint64{}}
		for _, p := range d.Partitions {
			td.parts[p.Number] = p
			td.sizes[p.Number] = p.Size
		}
		j.disks = append(j.disks, td)
		return nil
	}
	if err := add(name, j.opts.Target); err != nil {
		return err
	}
	extra := make([]string, 0, len(j.opts.Disks))
	for n := range j.opts.Disks {
		extra = append(extra, n)
	}
	sort.Strings(extra)
	for _, n := range extra {
		if err := add(n, j.opts.Disks[n]); err != nil {
			return err
		}
	}
	for _, d := range j.lay.Disks {
		if j.restored(d.Name) == nil {
			var mps []string
			for _, fs := range j.lay.FileSystems {
				if j.lay.DiskOf(fs.Device) == d.Name {
					mps = append(mps, fs.MountPoint)
				}
			}
			j.res.Notes = append(j.res.Notes, fmt.Sprintf("disk %s (%s, %s) not restored; restore it onto a disk of its own with this backup", d.Name, human(d.Size), strings.Join(mps, ", ")))
		}
	}
	for _, mp := range j.lay.FilesOnly {
		j.res.Notes = append(j.res.Notes, fmt.Sprintf("%s was backed up as files only (its disk could not be recorded); restore its files with a file restore", mp))
	}
	if err := j.checkVGs(); err != nil {
		return err
	}
	return j.checkRootVolume()
}

// withGroups returns the layout as this version records it. Backups before 0.85
// name a volume that lies on two partitions twice, and no volume group for a
// physical volume without logical volumes; the metadata of the group names it.
func withGroups(l *repo.SystemLayout) *repo.SystemLayout {
	lay := *l
	lay.FileSystems, lay.Swap = uniqueFS(l.FileSystems), uniqueFS(l.Swap)
	group := map[string]string{} // by the ID of the physical volume
	for _, vg := range l.VGs {
		pvs, _ := physicalVolumes(vg) // checkVGs refuses what cannot be read
		for _, pv := range pvs {
			group[pv.id] = vg.Name
		}
	}
	lay.Disks = slices.Clone(l.Disks)
	for i := range lay.Disks {
		parts := slices.Clone(lay.Disks[i].Partitions)
		for n, p := range parts {
			if p.Content == "lvm" && p.VG == "" {
				parts[n].VG = group[p.PVUUID]
			}
		}
		lay.Disks[i].Partitions = parts
	}
	return &lay
}

// hasGroup tells whether d holds a physical volume of the volume group.
func hasGroup(d *repo.SystemDisk, vg string) bool {
	return slices.ContainsFunc(d.Partitions, func(p repo.SystemPartition) bool { return p.Content == "lvm" && p.VG == vg })
}

// checkVGs refuses a restore, before anything is written, when a volume group
// of the restored disks has a physical volume that is not in the disk layout:
// LVM would not create the group. One on a disk of the layout that is not
// restored leaves the group out (lvm). Metadata that is not fully understood
// is refused too: LVM could read more physical volumes in it.
func (j *restoreJob) checkVGs() error {
	var parts []repo.SystemPartition
	for _, d := range j.lay.Disks {
		parts = append(parts, d.Partitions...)
	}
	for _, vg := range j.lay.VGs {
		if !slices.ContainsFunc(j.disks, func(t *targetDisk) bool { return hasGroup(t.disk, vg.Name) }) {
			continue
		}
		n, bad := missingVolumes(vg, parts)
		if bad != nil {
			return fmt.Errorf("the metadata of the volume group %s in this backup is not understood (%w), so it cannot be created again; nothing was written; restore the files instead", vg.Name, bad)
		}
		if n > 0 {
			return fmt.Errorf("the volume group %s also used another disk or partition (physical volumes: %d) that is not in this backup, so it cannot be created again; restore the files instead", vg.Name, n)
		}
	}
	return nil
}

// checkRootVolume refuses a restore, before anything is written, that takes the
// disk of the root file system but cannot make the root file system: the
// result would not start. Restoring other disks only is allowed, the files of
// the root file system are left out then (fileSelection).
func (j *restoreJob) checkRootVolume() error {
	for _, fs := range j.lay.FileSystems {
		if fs.MountPoint != "/" {
			continue
		}
		if j.lay.DiskOf(fs.Device) == "" && j.opts.Disk == "" {
			return fmt.Errorf("the root file system (%s) is on no disk of this backup's disk layout", fs.Device)
		}
		vg, _, ok := splitLV(fs.Device)
		if !ok || !slices.ContainsFunc(j.disks, func(t *targetDisk) bool { return hasGroup(t.disk, vg) }) {
			continue // a partition, or its disks are not restored
		}
		if !slices.ContainsFunc(j.lay.VGs, func(v repo.SystemVG) bool { return v.Name == vg }) {
			return fmt.Errorf("the volume group %s of the root file system is not in this backup's disk layout; restore the files instead", vg)
		}
		for i := range j.lay.Disks {
			if d := &j.lay.Disks[i]; hasGroup(d, vg) && j.restored(d.Name) == nil {
				return fmt.Errorf("the root file system (%s) also lies on the disk %s; choose a target for that disk too", fs.Device, d.Name)
			}
		}
	}
	return nil
}

// restored returns the restored disk of the backup's disk name, or nil.
func (j *restoreJob) restored(name string) *targetDisk {
	for _, t := range j.disks {
		if t.disk.Name == name {
			return t
		}
	}
	return nil
}

// eachDisk runs a step on every restored disk.
func (j *restoreJob) eachDisk(fn func(*targetDisk) error) func() error {
	return func() error {
		for _, t := range j.disks {
			if err := fn(t); err != nil {
				if len(j.disks) > 1 {
					return fmt.Errorf("disk %s: %w", t.disk.Name, err)
				}
				return err
			}
		}
		return nil
	}
}

func (j *restoreJob) run(name string, args ...string) (string, error) {
	out, err := command(j.ctx, name, args...)
	return string(out), err
}

// note adds a remark to the result.
func (j *restoreJob) note(format string, args ...any) {
	j.res.Notes = append(j.res.Notes, fmt.Sprintf(format, args...))
}

// sameVG looks for a volume group of the backup that this machine has too, on
// another disk than the targets: LVM cannot have two of one name. It is asked
// before anything is erased (#218: a Proxmox VE host is always "pve"). The same
// goes for a physical volume with the ID of one in the backup: the commands of
// the restore see only the targets (lvmOnly) and would make a second one.
func (j *restoreJob) sameVG() error {
	used, ids := map[string]bool{}, map[string]bool{}
	for _, t := range j.disks {
		for _, p := range t.disk.Partitions {
			if p.Content == "lvm" && p.VG != "" {
				used[p.VG], ids[p.PVUUID] = true, true
			}
		}
	}
	if len(used) == 0 {
		return nil
	}
	out, err := j.run("pvs", "--noheadings", "--separator", "|", "-o", "pv_name,vg_name,pv_uuid")
	if err != nil {
		return nil // looked at again before the volume group is made
	}
	for _, l := range strings.Split(out, "\n") {
		pv, rest, _ := strings.Cut(strings.TrimSpace(l), "|")
		vg, id, _ := strings.Cut(rest, "|")
		if slices.ContainsFunc(j.disks, func(t *targetDisk) bool { return onDisk(pv, t.dev) }) {
			continue
		}
		if used[vg] {
			return errSameVG(vg)
		}
		if id != "" && ids[id] {
			return fmt.Errorf("%s of this machine has the same LVM ID as a physical volume in the backup (a copy of that disk?); restore on another machine, or boot an empty machine or VM from the Linux recovery ISO and restore there", pv)
		}
	}
	return nil
}

// onDisk tells whether dev is the disk or one of its partitions, by the names
// given or by those behind the links (/dev/disk/by-id).
func onDisk(dev, disk string) bool {
	return partOf(dev, disk) || partOf(realDev(dev), realDev(disk))
}

func realDev(name string) string {
	if r, err := filepath.EvalSymlinks(name); err == nil {
		return r
	}
	return name
}

// partOf compares names: /dev/sda3 is a partition of /dev/sda, /dev/sdaa3 is
// one of another disk, as /dev/nvme0n10p3 is for /dev/nvme0n1.
func partOf(dev, disk string) bool {
	rest, ok := strings.CutPrefix(dev, disk)
	if !ok || disk == "" {
		return false
	}
	if rest == "" {
		return true
	}
	last := disk[len(disk)-1]
	mapper := strings.HasPrefix(disk, "/dev/mapper/")
	n, long := strings.CutPrefix(rest, "-part") // by-id, multipath
	switch {
	case long:
	case strings.HasPrefix(disk, "/dev/disk/"):
		return false // without "-part" it is another disk with a longer name
	case last >= '0' && last <= '9':
		if n, ok = strings.CutPrefix(rest, "p"); !ok {
			return false
		}
	case mapper:
		n = strings.TrimPrefix(rest, "p")
	}
	return n != "" && strings.Trim(n, "0123456789") == ""
}

func errSameVG(vg string) error {
	return fmt.Errorf("a volume group named %q already exists on this machine; restore on another machine, or boot an empty machine or VM from the Linux recovery ISO and restore there", vg)
}

// checkTarget makes sure the targets are not in use and large enough, and
// attaches files and logical volumes as loop devices so partitions appear.
func (j *restoreJob) checkTarget() error {
	if err := j.checkTools(); err != nil {
		return err
	}
	seen := map[string]string{}
	for _, t := range j.disks {
		real, err := filepath.EvalSymlinks(t.target)
		if err != nil {
			return err
		}
		if other, ok := seen[real]; ok {
			return fmt.Errorf("disks %s and %s have the same target %s", other, t.disk.Name, t.target)
		}
		seen[real] = t.disk.Name
	}
	return j.eachDisk((*targetDisk).checkTarget)()
}

func (t *targetDisk) checkTarget() error {
	j := t.j
	fi, err := os.Stat(t.target)
	if err != nil {
		return err
	}
	if mounted, err := inUse(t.target); err != nil {
		return err
	} else if mounted != "" {
		return fmt.Errorf("%s is in use (%s); choose an empty disk", t.target, mounted)
	}
	isDisk := false
	if fi.Mode()&os.ModeDevice != 0 {
		out, err := j.run("lsblk", "-dno", "TYPE", t.target)
		isDisk = err == nil && strings.TrimSpace(out) == "disk"
	}
	if isDisk {
		// The partitions are named after the disk, not after a link to it.
		if t.dev, err = filepath.EvalSymlinks(t.target); err != nil {
			return err
		}
	} else {
		if fi.Mode()&os.ModeDevice != 0 {
			// A logical volume, multipath or RAID: the loop device made of it
			// would hide who else uses it.
			t.dev = t.target
			if err := t.claimTarget(); err != nil {
				return err
			}
		}
		out, err := j.run("losetup", "--find", "--show", "--partscan", t.target)
		if err != nil {
			return err
		}
		t.loop = strings.TrimSpace(out)
		t.dev = t.loop
	}
	out, err := j.run("blockdev", "--getsize64", t.dev)
	if err != nil {
		return err
	}
	size, _ := strconv.ParseUint(strings.TrimSpace(out), 10, 64)
	if err := t.readSector(); err != nil {
		return err
	}
	if err := t.plan(size); err != nil {
		return err
	}
	return checkSectors(t.disk.Table, t.parts, t.sizes, t.sector) // the last step before the disk is erased
}

// readSector reads the logical sector size of the target.
func (t *targetDisk) readSector() error {
	out, err := t.j.run("blockdev", "--getss", t.dev)
	if err != nil {
		return err
	}
	if t.sector, err = strconv.ParseUint(strings.TrimSpace(out), 10, 64); err != nil || t.sector < 512 {
		return fmt.Errorf("sector size of %s: %q", t.dev, strings.TrimSpace(out))
	}
	return nil
}

// inUse reports a mount or holder that uses the device or its partitions.
func inUse(dev string) (string, error) {
	real, err := filepath.EvalSymlinks(dev)
	if err != nil {
		return "", err
	}
	// MOUNTPOINT on util-linux < 2.37 (#123): with an unknown column lsblk
	// fails, which would read as "not a block device" and hide a mount.
	mountCol := "MOUNTPOINTS"
	if help, err := command(context.Background(), "lsblk", "--help"); err == nil && !slices.Contains(lsblkColumns(help), "MOUNTPOINTS") {
		mountCol = "MOUNTPOINT"
	}
	out, err := command(context.Background(), "lsblk", "-J", "-o", "NAME,"+mountCol+",TYPE", real)
	if err != nil && mountCol == "MOUNTPOINTS" {
		// The column list could not be read: an older lsblk refuses
		// MOUNTPOINTS, ask for MOUNTPOINT.
		if o, e := command(context.Background(), "lsblk", "-J", "-o", "NAME,MOUNTPOINT,TYPE", real); e == nil {
			out, err = o, nil
		}
	}
	// A device whose mounts cannot be read is not taken for unused: the
	// restore would write over mounted file systems (0.72 review R1-3).
	isDev := false
	if fi, serr := os.Stat(real); serr == nil && fi.Mode()&os.ModeDevice != 0 {
		isDev = true
	}
	if err != nil {
		if isDev {
			return "", fmt.Errorf("cannot tell whether %s has mounted file systems: %w", real, err)
		}
		return "", nil // not a block device (file)
	}
	var tree struct {
		BlockDevices []lsblkDev `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &tree); err != nil && isDev {
		return "", fmt.Errorf("cannot tell whether %s has mounted file systems: %w", real, err)
	}
	var find func(d lsblkDev) string
	find = func(d lsblkDev) string {
		if m := d.mounts(); len(m) > 0 {
			return d.Name + " mounted at " + m[0]
		}
		for _, c := range d.Children {
			if s := find(c); s != "" {
				return s
			}
		}
		return ""
	}
	for _, d := range tree.BlockDevices {
		if s := find(d); s != "" {
			return s, nil
		}
	}
	return "", nil
}

// plan fits the partitions on a target of the given size: the last
// partition grows or shrinks with the disk (its file system is created new,
// so only the data has to fit). A disk without a partition table takes the
// whole target.
func (t *targetDisk) plan(size uint64) error {
	j := t.j
	nums := t.partNumbers()
	if len(nums) == 0 {
		return errors.New("the disk has no partitions")
	}
	last := t.parts[nums[len(nums)-1]]
	for _, n := range nums {
		if p := t.parts[n]; p.Start+p.Size > last.Start+last.Size {
			last = p
		}
	}
	const mib = 1 << 20
	what := fmt.Sprintf("partition %d", last.Number)
	var room, keep uint64 // what the target has for the last partition, and what stays free behind it
	if t.disk.Table == "none" {
		what, room = "disk "+t.disk.Name, size
	} else {
		keep = mib
		tail := uint64(0)
		if t.disk.Table == "gpt" { // the second copy of the table: 16 KiB and its header
			tail = 16<<10 + max(t.sector, 512)
		}
		if size > last.Start+mib { // whole MiB, 1 MiB kept free at the end
			room = (size - last.Start - mib) &^ (mib - 1)
		}
		// A disk of the same size takes the partition as it was: rounded down,
		// the last extents of a volume group would not fit.
		if room < last.Size && last.Start+last.Size+tail <= size && last.Size%max(t.sector, 512) == 0 {
			room = last.Size
		}
	}
	if minimum := t.minimumSize(last); room == 0 || room < minimum {
		return fmt.Errorf("target %s is too small: %s needed, %s available", t.target, human(last.Start+minimum+keep), human(size))
	}
	if room+64*mib < last.Size {
		j.note("%s shrunk from %s to %s to fit the target", what, human(last.Size), human(room))
	} else if room > last.Size+64*mib {
		j.note("%s grown from %s to %s to use the target", what, human(last.Size), human(room))
	}
	t.sizes[last.Number] = room
	return nil
}

// minimumSize is what the last partition needs at least: the data of its file
// system with some room, a physical volume up to its last extent, anything else
// its size but for 64 MiB.
func (t *targetDisk) minimumSize(p repo.SystemPartition) uint64 {
	if p.Size <= 64<<20 {
		return p.Size
	}
	less := p.Size - 64<<20
	switch p.Content {
	case "fs":
		for _, f := range t.j.lay.FileSystems {
			if f.Device == t.partName(p) {
				return min(less, max(f.Used+f.Used/5+256<<20, 512<<20))
			}
		}
	case "raw", "bios_grub": // written back as it was
		return p.Size
	case "lvm":
		for _, vg := range t.j.lay.VGs {
			pvs, _ := physicalVolumes(vg) // checkVGs refused what cannot be read
			for _, pv := range pvs {
				if pv.id == p.PVUUID && pv.need > 0 {
					return min(p.Size, pv.need)
				}
			}
		}
		return p.Size
	}
	return less
}

func (t *targetDisk) partNumbers() []int {
	var nums []int
	for n := range t.parts {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	return nums
}

// partName is the name of a partition in the layout.
func (t *targetDisk) partName(p repo.SystemPartition) string {
	return t.disk.PartName(p)
}

// partDev returns the target device of partition n (the whole target for
// a disk without a partition table).
func (t *targetDisk) partDev(n int) string {
	if t.disk.Table == "none" {
		return t.dev
	}
	return path.Join(devDir, repo.PartDevName(filepath.Base(t.dev), n))
}

// gptArgs are the arguments of sgdisk that make the partitions where they were.
func (t *targetDisk) gptArgs() []string {
	// sgdisk moves the start of a partition to the next 2048 sectors unless it is
	// told otherwise. The first one of a Proxmox VE installation goes from sector
	// 34 to 2047 and could not be made at all (#218); others would not lie where
	// they were.
	args := []string{"--clear", "--set-alignment=1"}
	if t.disk.ID != "" {
		args = append(args, "--disk-guid="+t.disk.ID)
	}
	for _, n := range t.partNumbers() {
		p := t.parts[n]
		first := p.Start / t.sector
		lastS := (p.Start+t.sizes[n])/t.sector - 1
		args = append(args, fmt.Sprintf("--new=%d:%d:%d", n, first, lastS), fmt.Sprintf("--typecode=%d:%s", n, p.Type))
		if p.UUID != "" {
			args = append(args, fmt.Sprintf("--partition-guid=%d:%s", n, p.UUID))
		}
		if p.Name != "" {
			args = append(args, fmt.Sprintf("--change-name=%d:%s", n, p.Name))
		}
		if bits, err := strconv.ParseUint(strings.TrimPrefix(p.Flags, "0x"), 16, 64); err == nil {
			for b := 0; b < 64; b++ {
				if bits&(1<<b) != 0 {
					args = append(args, fmt.Sprintf("--attributes=%d:set:%d", n, b))
				}
			}
		}
	}
	return args
}

// clearStarts writes zeros over the first and last MiB of every place a
// partition will be. What an earlier system left there would be found as soon as
// the partition appears: udev starts the old volume group at once, and then the
// partition is in use (#218, a second restore onto the same disk).
func (t *targetDisk) clearStarts() error {
	const mib = 1 << 20
	f, err := os.OpenFile(t.dev, os.O_WRONLY, 0) // #nosec G304 -- the target disk, which is erased
	if err != nil {
		return err
	}
	zero := make([]byte, mib)
	for n, p := range t.parts {
		size := t.sizes[n]
		for _, at := range []uint64{p.Start, p.Start + size - min(size, mib)} {
			if _, err := f.WriteAt(zero[:min(size, mib)], int64(at)); err != nil { // #nosec G115 -- disk offsets are below 2^63
				_ = f.Close()
				return fmt.Errorf("clear the place of partition %d: %w", n, err)
			}
		}
	}
	return errors.Join(f.Sync(), f.Close())
}

// releaseTarget makes sure that nothing uses the target disks, before anything
// is erased. The volume groups of the system that was on them are active as soon
// as a machine (or the recovery medium) has started with the disks: they are
// deactivated, or LVM would refuse the new partitions once the old ones are gone.
func (j *restoreJob) releaseTarget() error {
	out, err := j.run("pvs", "--noheadings", "--separator", "|", "-o", "pv_name,vg_uuid,vg_name")
	if err != nil {
		out = "" // no LVM here
	}
	// By ID: this machine can have another group of the same name ("pve").
	type group struct {
		name   string
		target string   // the first target it is on
		pvs    []string // on the targets
		other  bool     // physical volumes on other disks too
	}
	groups := map[string]*group{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimSpace(l), "|", 3)
		if len(f) != 3 || f[1] == "" || !strings.HasPrefix(f[0], "/") {
			continue // in no group, or a missing volume ("[unknown]")
		}
		g := groups[f[1]]
		if g == nil {
			g = &group{name: f[2]}
			groups[f[1]] = g
		}
		i := slices.IndexFunc(j.disks, func(t *targetDisk) bool { return onDisk(f[0], t.dev) || onDisk(f[0], t.target) })
		if i < 0 {
			g.other = true
			continue
		}
		g.pvs = append(g.pvs, f[0])
		if g.target == "" {
			g.target = j.disks[i].target
		}
	}
	// All of them are looked at before the first one is switched off.
	for _, g := range groups {
		if len(g.pvs) > 0 && g.other {
			return fmt.Errorf("a volume group (%s) on %s also uses other disks of this machine; nothing was written; choose another disk", g.name, g.target)
		}
	}
	for _, g := range groups {
		if len(g.pvs) == 0 {
			continue
		}
		// Only the volumes of the targets are seen, so the name is clear.
		if _, err := j.run("vgchange", "--config", lvmOnly(g.pvs), "-an", g.name); err != nil {
			return fmt.Errorf("%s is in use (volume group %s): %w", g.target, g.name, err)
		}
	}
	return j.eachDisk((*targetDisk).claimTarget)()
}

// claimTarget refuses a disk that something still uses (LVM, RAID, encryption,
// a mount in another namespace): it cannot be opened exclusively. It is opened
// for reading only, as udev looks for volume groups again after a disk was
// open for writing.
func (t *targetDisk) claimTarget() error {
	for try := 0; ; try++ {
		f, err := os.OpenFile(t.dev, os.O_RDONLY|syscall.O_EXCL, 0) // #nosec G304 -- the target disk
		if err == nil {
			return f.Close()
		}
		if !errors.Is(err, syscall.EBUSY) {
			return err
		}
		if try == 10 {
			return fmt.Errorf("%s is in use by something on this machine (LVM, RAID, encryption or a mount); nothing was written; choose another disk, or stop what uses it", t.target)
		}
		time.Sleep(300 * time.Millisecond) // udev looks at the disk after every change
	}
}

func (t *targetDisk) partition() error {
	j := t.j
	nums := t.partNumbers()
	_, _ = j.run("wipefs", "-a", t.dev)
	if t.disk.Table == "none" {
		// No partition table: the file system, physical volume or swap
		// area is created on the whole target; wipefs removed what was on it.
		return nil
	}
	if t.disk.Table == "gpt" {
		if _, err := j.run("sgdisk", "--zap-all", t.dev); err != nil {
			return err
		}
	}
	if err := t.clearStarts(); err != nil {
		return err
	}
	if t.disk.Table == "gpt" {
		if _, err := j.run("sgdisk", append(t.gptArgs(), t.dev)...); err != nil {
			return err
		}
	} else {
		var b strings.Builder
		b.WriteString("label: dos\n")
		if t.disk.ID != "" {
			fmt.Fprintf(&b, "label-id: 0x%s\n", strings.TrimPrefix(t.disk.ID, "0x"))
		}
		b.WriteString("unit: sectors\n\n")
		for _, n := range nums {
			p := t.parts[n]
			fmt.Fprintf(&b, "%s : start=%d, size=%d, type=%s", t.partDev(n), p.Start/t.sector, t.sizes[n]/t.sector, strings.TrimPrefix(p.Type, "0x"))
			if p.Flags == "0x80" {
				b.WriteString(", bootable")
			}
			b.WriteString("\n")
		}
		f, err := os.CreateTemp("", "bz-sfdisk-*")
		if err != nil {
			return err
		}
		_, _ = f.WriteString(b.String())
		_ = f.Close()
		defer os.Remove(f.Name())
		in, err := os.Open(f.Name())
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(j.ctx, "sfdisk", "--wipe", "always", t.dev) // #nosec G204 -- fixed program; arguments are separate values, no shell
		cmd.Stdin = in
		out, err := cmd.CombinedOutput()
		_ = in.Close()
		if err != nil {
			return fmt.Errorf("sfdisk: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	_, _ = j.run("partprobe", t.dev)
	_, _ = j.run("udevadm", "settle")
	for _, n := range nums {
		if err := waitDev(j.ctx, t.partDev(n)); err != nil {
			return err
		}
	}
	j.res.Partitions += len(nums)
	return nil
}

func waitDev(ctx context.Context, p string) error {
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(p); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s did not appear", p)
}

// bootCode writes the BIOS boot code: the MBR code area and, on MBR disks,
// the gap before the first partition (GRUB core image); on GPT disks the
// BIOS boot partition is written in partition order below.
func (t *targetDisk) bootCode() error {
	j := t.j
	if t.disk.Table == "none" {
		return nil // no boot code without a partition table
	}
	head, err := j.r.LoadBlob(j.ctx, repo.DataBlob, t.disk.Head)
	if err != nil {
		return fmt.Errorf("load disk head: %w", err)
	}
	f, err := os.OpenFile(t.dev, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if len(head) >= 440 {
		if _, err := f.WriteAt(head[:440], 0); err != nil {
			return err
		}
	}
	if t.disk.Table == "dos" {
		first := uint64(len(head))
		for _, p := range t.parts {
			first = min(first, p.Start)
		}
		if first > 512 {
			if _, err := f.WriteAt(head[512:first], 512); err != nil {
				return err
			}
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	for _, n := range t.partNumbers() {
		p := t.parts[n]
		if len(p.Raw) == 0 {
			continue
		}
		pf, err := os.OpenFile(t.partDev(n), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		var off int64
		for _, id := range p.Raw {
			data, err := j.r.LoadBlob(j.ctx, repo.DataBlob, id)
			if err != nil {
				_ = pf.Close()
				return err
			}
			if _, err := pf.WriteAt(data, off); err != nil {
				_ = pf.Close()
				return err
			}
			off += int64(len(data))
		}
		_ = pf.Sync()
		_ = pf.Close()
	}
	return nil
}

// lvmRun runs an LVM command that sees only the physical volumes this restore
// makes.
func (j *restoreJob) lvmRun(name string, args ...string) (string, error) {
	var devs []string
	for _, t := range j.disks {
		for _, n := range t.partNumbers() {
			if t.parts[n].Content == "lvm" {
				devs = append(devs, t.partDev(n))
			}
		}
	}
	return j.run(name, append([]string{"--config", lvmOnly(devs)}, args...)...)
}

func (j *restoreJob) lvm() error {
	// A volume group is restored when all its physical volumes are on
	// restored disks.
	pvs := map[string]int{}
	have := map[string]int{}
	for _, d := range j.lay.Disks {
		for _, p := range d.Partitions {
			if p.Content == "lvm" && p.VG != "" {
				pvs[p.VG]++
				if j.restored(d.Name) != nil {
					have[p.VG]++
				}
			}
		}
	}
	for _, vg := range j.lay.VGs {
		if have[vg.Name] == 0 {
			continue
		}
		if have[vg.Name] < pvs[vg.Name] {
			j.res.Notes = append(j.res.Notes, fmt.Sprintf("LVM volume group %s not restored: it also uses a disk that is not restored", vg.Name))
			continue
		}
		// Asked of the whole machine, unlike everything below.
		if out, err := j.run("vgs", "--noheadings", "-o", "vg_name", vg.Name); err == nil && strings.TrimSpace(out) != "" {
			return errSameVG(vg.Name)
		}
		cfg, err := os.CreateTemp("", "bz-vgcfg-*")
		if err != nil {
			return err
		}
		defer os.Remove(cfg.Name())
		_, err = cfg.WriteString(vg.Config)
		if err := errors.Join(err, cfg.Close()); err != nil {
			return err
		}
		for _, t := range j.disks {
			for _, n := range t.partNumbers() {
				p := t.parts[n]
				if p.Content != "lvm" || p.VG != vg.Name {
					continue
				}
				if _, err := j.lvmRun("pvcreate", "-ff", "-y", "--uuid", p.PVUUID, "--restorefile", cfg.Name(), t.partDev(n)); err != nil {
					return err
				}
			}
		}
		if _, err := j.lvmRun("vgcfgrestore", "--force", "-f", cfg.Name(), vg.Name); err != nil {
			return err
		}
		pools, err := j.dropThin(vg.Name)
		if err != nil {
			return err
		}
		if _, err := j.lvmRun("vgchange", "-ay", vg.Name); err != nil {
			return err
		}
		j.makeThin(vg.Name, pools)
		j.vgs = append(j.vgs, vg.Name)
	}
	_, _ = j.run("udevadm", "settle")
	return nil
}

// thinPool is a thin pool of the machine that was backed up.
type thinPool struct{ name, size, meta, chunk string }

// parseThin finds the thin pools and the number of volumes in them in the
// output of lvs (fields separated by |).
func parseThin(out string) (pools []thinPool, volumes int) {
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "|")
		if len(f) != 5 {
			continue
		}
		switch f[1] {
		case "thin":
			volumes++
		case "thin-pool":
			pools = append(pools, thinPool{f[0], f[2], f[3], f[4]})
		}
	}
	return pools, volumes
}

// dropThin removes the thin pools of a volume group that was just recreated,
// with their volumes. A system backup does not hold what was in them (on a
// Proxmox VE host the disks of its VMs, #218), so the pool's own bookkeeping on
// the new disk is empty or rubbish, and the volume group could not be used.
func (j *restoreJob) dropThin(vg string) ([]thinPool, error) {
	out, err := j.lvmRun("lvs", "--noheadings", "--nosuffix", "--units", "b", "--separator", "|", "-o", "lv_name,segtype,lv_size,lv_metadata_size,chunk_size", vg)
	if err != nil {
		return nil, err
	}
	pools, volumes := parseThin(out)
	for _, p := range pools {
		if _, err := j.lvmRun("lvremove", "-ff", "-y", vg+"/"+p.name); err != nil {
			return nil, err
		}
	}
	if volumes > 0 {
		j.note("what was in the thin pools of the volume group %s (volumes: %d) is not in a system backup; on a Proxmox VE host these are the disks of VMs and containers, which come back from their own backups", vg, volumes)
	}
	return pools, nil
}

// makeThin creates the thin pools again, empty. The machine starts without
// them too.
func (j *restoreJob) makeThin(vg string, pools []thinPool) {
	for _, p := range pools {
		args := []string{"-y", "--type", "thin-pool", "-L", p.size + "b", "-n", p.name}
		if p.meta != "" && p.meta != "0" {
			args = append(args, "--poolmetadatasize", p.meta+"b")
		}
		if p.chunk != "" && p.chunk != "0" {
			args = append(args, "--chunksize", p.chunk+"b")
		}
		if _, err := j.lvmRun("lvcreate", append(args, vg)...); err != nil {
			j.note("the empty thin pool %s/%s could not be created again, create it by hand: %v", vg, p.name, err)
		}
	}
}

// devDir holds the device nodes (tests replace it).
var devDir = "/dev"

// fsDev maps a file system device of the layout to the target device: a
// partition of a restored disk, or a logical volume of a volume group this
// restore made. The second result is false for anything else, which was on a
// disk or volume group that is not restored.
func (j *restoreJob) fsDev(device string) (string, bool) {
	for _, t := range j.disks {
		for _, n := range t.partNumbers() {
			if t.partName(t.parts[n]) == device {
				return t.partDev(n), true
			}
		}
	}
	if vg, lv, ok := splitLV(device); ok && slices.Contains(j.vgs, vg) {
		return path.Join(devDir, vg, lv), true
	}
	return "", false
}

// checkLV makes sure that dev, found by its name below /dev, is the volume of
// that volume group: a group can have the name of a folder there
// ("mapper"), and the device of another disk would be meant.
func (j *restoreJob) checkLV(device, dev string) error {
	vg, lv, ok := splitLV(device)
	if !ok || !slices.Contains(j.vgs, vg) {
		return nil // a partition
	}
	double := func(s string) string { return strings.ReplaceAll(s, "-", "--") }
	own := path.Join(devDir, "mapper", double(vg)+"-"+double(lv))
	if err := waitDev(j.ctx, own); err != nil {
		return err
	}
	a, err := filepath.EvalSymlinks(dev)
	if err != nil {
		return err
	}
	b, err := filepath.EvalSymlinks(own)
	if err != nil {
		return err
	}
	if a != b {
		return fmt.Errorf("%s is not the logical volume %s of the restored disk; nothing was written to it", dev, device)
	}
	return nil
}

func (j *restoreJob) mkfs() error {
	for _, fs := range append(append([]repo.SystemFS{}, j.lay.FileSystems...), j.lay.Swap...) {
		dev, ok := j.fsDev(fs.Device)
		if !ok {
			// pickDisks names what was on the other disks of the layout.
			if fs.Type != "swap" && j.lay.DiskOf(fs.Device) == "" {
				j.note("%s was on a disk or volume that is not in the disk layout (%s) and is not restored; restore its files with a file restore", fs.MountPoint, fs.Device)
			}
			continue // on another disk
		}
		if err := waitDev(j.ctx, dev); err != nil {
			return err
		}
		if err := j.checkLV(fs.Device, dev); err != nil {
			return err
		}
		var args []string
		var tool string
		switch fs.Type {
		case "ext2", "ext3", "ext4":
			tool = "mkfs." + fs.Type
			args = append([]string{"-F", "-q", "-U", fs.UUID}, fs.MkfsArgs...)
			if fs.Label != "" {
				args = append(args, "-L", fs.Label)
			}
		case "xfs":
			tool = "mkfs.xfs"
			m := "uuid=" + fs.UUID
			for i := 0; i+1 < len(fs.MkfsArgs); i += 2 {
				if fs.MkfsArgs[i] == "-m" {
					m += "," + fs.MkfsArgs[i+1]
				}
			}
			args = []string{"-f", "-q", "-m", m}
			if fs.Label != "" {
				args = append(args, "-L", fs.Label)
			}
		case "vfat":
			tool = "mkfs.vfat"
			args = append(append([]string{}, fs.MkfsArgs...), "-i", strings.ReplaceAll(fs.UUID, "-", ""))
			if fs.Label != "" {
				args = append(args, "-n", fs.Label)
			}
		case "swap":
			tool = "mkswap"
			args = []string{"-U", fs.UUID}
			if fs.Label != "" {
				args = append(args, "-L", fs.Label)
			}
		default:
			return fmt.Errorf("cannot create a %s file system", fs.Type)
		}
		args = append(args, dev)
		if out, err := j.run(tool, args...); err != nil {
			return fmt.Errorf("%s: %w %s", dev, err, out)
		}
		if fs.Type != "swap" {
			j.res.FileSystems = append(j.res.FileSystems, fmt.Sprintf("%s %s on %s", fs.MountPoint, fs.Type, dev))
		}
	}
	return nil
}

// mount mounts the new file systems on a folder inside a private one (0700,
// root's): a mount hides the mode of the folder it is on, so mounted straight
// on the private folder every local user could reach the restored files while
// the restore runs. Setuid programs and device files of the backup get their
// modes as always but do not work here.
func (j *restoreJob) mount() error {
	dir, err := os.MkdirTemp("", "backupzit-restore-")
	if err != nil {
		return err
	}
	j.tmp, j.mnt = dir, filepath.Join(dir, "root")
	if err := os.Mkdir(j.mnt, 0o700); err != nil {
		return err
	}
	for _, fs := range j.lay.FileSystems { // sorted by mount point length
		dev, ok := j.fsDev(fs.Device)
		if !ok {
			continue
		}
		mp := filepath.Join(j.mnt, fs.MountPoint)
		if err := os.MkdirAll(mp, 0o755); err != nil { // #nosec G301 -- folder of restored or copied files, like the original
			return err
		}
		if _, err := j.run("mount", "-t", fs.Type, "-o", "nosuid,nodev", dev, mp); err != nil {
			return err
		}
		j.mounts = append(j.mounts, mp)
	}
	return nil
}

// files restores the files of the restored file systems. The mount points
// of the others (other disks, files-only) are restored as empty folders,
// so their files do not fill the file system above them.
func (j *restoreJob) files() error {
	inc, exc := j.fileSelection()
	st, err := restorer.Run(j.ctx, j.r, j.sn, restorer.Options{Target: j.mnt, IncludeComps: inc, ExcludeBelow: exc, Progress: j.opts.Progress, CheckSpace: true})
	if st != nil {
		j.res.Files, j.res.Bytes = st.Files, st.Bytes
		errs := systemPaths(j.mnt, st.Errors)
		if len(errs) > 20 {
			errs = append(errs[:20], fmt.Sprintf("... and %d more", len(errs)-20))
		}
		j.res.Errors = errs
	}
	return err
}

// fileSelection returns the snapshot paths to restore (nil: all) and those
// to leave out below.
func (j *restoreJob) fileSelection() (include, excludeBelow [][]string) {
	var restored, skipped []string
	for _, fs := range j.lay.FileSystems {
		if _, ok := j.fsDev(fs.Device); ok {
			restored = append(restored, fs.MountPoint)
		} else {
			skipped = append(skipped, fs.MountPoint)
		}
	}
	skipped = append(skipped, j.lay.FilesOnly...)
	comps := func(p string) []string {
		var c []string
		for _, s := range strings.Split(p, "/") {
			if s != "" {
				c = append(c, s)
			}
		}
		return c
	}
	if !slices.Contains(restored, "/") {
		for _, mp := range restored {
			include = append(include, comps(mp))
		}
	}
	for _, mp := range skipped {
		// A restored file system mounted below a skipped one still gets
		// its files (they go into the folder above it).
		below := false
		for _, r := range restored {
			below = below || strings.HasPrefix(r, strings.TrimSuffix(mp, "/")+"/")
		}
		if !below {
			excludeBelow = append(excludeBelow, comps(mp))
		}
	}
	return include, excludeBelow
}

// rootRestored reports whether the file system of / was restored.
func (j *restoreJob) rootRestored() bool {
	for _, fs := range j.lay.FileSystems {
		if fs.MountPoint == "/" {
			_, ok := j.fsDev(fs.Device)
			return ok
		}
	}
	return false
}

// fstab marks the file systems and swap areas that were not restored as
// "nofail" in the restored /etc/fstab: the system would otherwise wait for
// them at boot and stop in the emergency shell.
func (j *restoreJob) fstab() error {
	if !j.rootRestored() {
		return nil
	}
	p := filepath.Join(j.mnt, "etc/fstab")
	b, err := os.ReadFile(p) // #nosec G304 -- file of the restored system below its mount point
	if err != nil {
		return nil // no fstab (systemd mount units)
	}
	var skip []repo.SystemFS
	for _, fs := range append(append([]repo.SystemFS{}, j.lay.FileSystems...), j.lay.Swap...) {
		if _, ok := j.fsDev(fs.Device); !ok {
			skip = append(skip, fs)
		}
	}
	for _, mp := range j.lay.FilesOnly {
		skip = append(skip, repo.SystemFS{MountPoint: mp})
	}
	out, changed := fstabNofail(string(b), skip)
	if len(changed) == 0 {
		return nil
	}
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(out), fi.Mode().Perm()); err != nil { // #nosec G703 -- file of the restored system below its mount point
		return err
	}
	j.res.Notes = append(j.res.Notes, fmt.Sprintf("/etc/fstab: %s marked nofail (not restored), the system boots without them", strings.Join(changed, ", ")))
	return nil
}

// fstabNofail adds "nofail" to the fstab entries of the given file systems
// (matched by mount point, UUID=, LABEL= or device name) and returns the
// new text and the entries changed.
func fstabNofail(text string, skip []repo.SystemFS) (string, []string) {
	lines := strings.Split(text, "\n")
	var changed []string
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) < 4 || strings.HasPrefix(f[0], "#") {
			continue
		}
		match := false
		for _, fs := range skip {
			switch {
			case fs.MountPoint != "" && f[1] == fs.MountPoint,
				fs.UUID != "" && strings.EqualFold(f[0], "UUID="+fs.UUID),
				fs.Label != "" && f[0] == "LABEL="+fs.Label,
				fs.Device != "" && (f[0] == "/dev/"+fs.Device || f[0] == "/dev/mapper/"+strings.ReplaceAll(strings.ReplaceAll(fs.Device, "-", "--"), "/", "-")):
				match = true
			}
		}
		if !match || slices.Contains(strings.Split(f[3], ","), "nofail") {
			continue
		}
		// Replace the options field in place, keeping the spacing.
		idx := 0
		for k := 0; k < 3; k++ {
			idx += strings.Index(l[idx:], f[k]) + len(f[k])
		}
		o := idx + strings.Index(l[idx:], f[3])
		lines[i] = l[:o] + f[3] + ",nofail" + l[o+len(f[3]):]
		if f[1] == "none" || f[1] == "swap" {
			changed = append(changed, "swap "+f[0])
		} else {
			changed = append(changed, f[1])
		}
	}
	return strings.Join(lines, "\n"), changed
}

// bootloader makes the restored system bootable. BIOS: the boot code was
// written as blocks. UEFI: the firmware of a new machine has no boot entry,
// so the boot loader is also installed at the removable-media path
// \EFI\BOOT\BOOTX64.EFI, which every UEFI firmware starts.
func (j *restoreJob) bootloader() error {
	if !j.rootRestored() {
		j.res.Boot = "data disks only (/ not restored)"
		return nil
	}
	if j.opts.NewHardware {
		j.adaptNetwork()
	}
	if j.opts.DisableAgent {
		const cfg = "etc/backupzit/agent.json"
		if j.inRoot(func(r *os.Root) error { return r.Rename(cfg, cfg+".original") }) == nil {
			j.res.Notes = append(j.res.Notes, "the BackupZit agent in the restored system was unenrolled (it would report as the original machine); enroll it as a new machine if needed")
		}
	}
	j.selinuxRelabel()
	if j.opts.RebuildInitramfs || j.opts.NewHardware {
		j.rebuildInitramfs()
	}
	if !j.lay.UEFI {
		j.res.Boot = "BIOS: boot code restored"
		return nil
	}
	var esp string
	for _, fs := range j.lay.FileSystems {
		if fs.Type == "vfat" && (fs.MountPoint == "/boot/efi" || fs.MountPoint == "/efi" || fs.MountPoint == "/boot") {
			esp = strings.TrimPrefix(fs.MountPoint, "/")
		}
	}
	if esp == "" {
		j.res.Boot = "UEFI: no EFI system partition found"
		j.res.Notes = append(j.res.Notes, "no EFI system partition in the backup; the system may not boot")
		return nil
	}
	return j.inRoot(func(r *os.Root) error { return j.defaultLoader(r, esp) })
}

// defaultLoader installs the boot loader in the EFI system partition esp (a
// folder of the restored system) at the path every UEFI firmware starts. A
// partition that was on another disk is not mounted there: then esp is an
// ordinary folder of the backup, which could be a link.
func (j *restoreJob) defaultLoader(r *os.Root, esp string) error {
	efi := findFold(r, esp, "EFI", true)
	if efi == "" {
		j.res.Boot = "UEFI: EFI directory missing"
		return nil
	}
	boot := findFold(r, efi, "BOOT", true)
	if boot != "" && findFold(r, boot, "BOOTX64.EFI", false) != "" {
		j.res.Boot = "UEFI: boot loader at the default path"
		return nil
	}
	for _, e := range readDir(r, efi) {
		if !e.IsDir() || strings.EqualFold(e.Name(), "BOOT") {
			continue
		}
		dir := filepath.Join(efi, e.Name())
		loader := findFold(r, dir, "shimx64.efi", false)
		if loader == "" {
			loader = findFold(r, dir, "grubx64.efi", false)
		}
		if loader == "" {
			continue
		}
		if boot == "" {
			boot = filepath.Join(efi, "BOOT")
			_ = r.Mkdir(boot, 0o755)
		}
		for _, f := range readDir(r, dir) {
			if f.Type().IsRegular() {
				_ = copyFile(r, filepath.Join(dir, f.Name()), filepath.Join(boot, f.Name()))
			}
		}
		if err := copyFile(r, loader, filepath.Join(boot, "BOOTX64.EFI")); err != nil {
			return err
		}
		j.res.Boot = fmt.Sprintf("UEFI: %s installed as the default boot loader", filepath.Join("EFI", e.Name(), filepath.Base(loader)))
		return nil
	}
	j.res.Boot = "UEFI: no GRUB or shim found in the EFI partition"
	j.res.Notes = append(j.res.Notes, "the EFI partition has no known boot loader; add a boot entry in the firmware")
	return nil
}

// initramfsScript runs dracut of the restored system. Its programs are those
// of the backup, and a taken-over machine's dracut must not become root on
// the Proxmox host or the machine that restores (0.80): it gets namespaces of
// its own, a /dev with only the harmless devices, a read-only /sys, a /proc
// whose switches for the whole machine are read-only (/proc/sysrq-trigger
// restarts it, whatever the namespace), an empty /run, and few capabilities (no mounts, devices, modules or tracing). The
// restored root is moved over / first, so that leaving the chroot leads
// nowhere else. The mounts end with the command; the host's own, such as
// /sys/fs/cgroup, are never touched (unmounting them kept every VM of a node
// from starting: "unknown cgroup mode").
const initramfsScript = `set -e
cd "$1"
for d in dev proc sys run; do [ -L "$d" ] && exit 1; mkdir -p "$d"; done
mount -t tmpfs -o mode=755,nosuid tmpfs dev
for n in null zero full random urandom tty; do : > "dev/$n"; mount --bind "/dev/$n" "dev/$n"; done
ln -s /proc/self/fd dev/fd; ln -s fd/0 dev/stdin; ln -s fd/1 dev/stdout; ln -s fd/2 dev/stderr; mkdir dev/shm
mount -t proc -o nosuid,nodev,noexec proc proc
for p in sys sysrq-trigger irq bus fs acpi scsi; do
  [ -e "proc/$p" ] || continue
  mount --bind "proc/$p" "proc/$p"; mount -o remount,bind,ro,nosuid,nodev,noexec "proc/$p"
done
for p in kcore keys key-users timer_list latency_stats sched_debug kmsg kallsyms; do
  [ ! -f "proc/$p" ] || mount --bind /dev/null "proc/$p"
done
mount -t sysfs -o ro,nosuid,nodev,noexec sysfs sys
mount -t tmpfs -o mode=755,nosuid,nodev tmpfs run
mount --move . /
exec env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/root LC_ALL=C DRACUT_NO_MKNOD=1 setpriv --no-new-privs --inh-caps=-all \
  --bounding-set=-all,+chown,+dac_override,+fowner,+fsetid,+setuid,+setgid,+setfcap,+sys_chroot \
  chroot . dracut -f --regenerate-all --no-hostonly`

// rebuildInitramfs runs dracut in the restored system so it contains all
// storage drivers (RHEL-like systems build host-only images).
func (j *restoreJob) rebuildInitramfs() {
	if _, err := os.Stat(filepath.Join(j.mnt, "usr/bin/dracut")); err != nil {
		return // Debian/Ubuntu include the common drivers by default
	}
	if out, err := j.run("unshare", "--mount", "--propagation", "private", "--pid", "--fork", "--net", "--ipc", "--uts", "sh", "-c", initramfsScript, "sh", j.mnt); err != nil {
		j.res.Notes = append(j.res.Notes, "initramfs not rebuilt: "+strings.TrimSpace(out)+" "+err.Error())
	} else {
		j.res.Notes = append(j.res.Notes, "initramfs rebuilt with all drivers (dracut)")
	}
}

func (j *restoreJob) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	j.ctx = ctx
	if len(j.mounts) > 0 {
		_, _ = j.run("sync")
	}
	for i := len(j.mounts) - 1; i >= 0; i-- {
		if _, err := j.run("umount", j.mounts[i]); err != nil {
			_, _ = j.run("umount", "-l", j.mounts[i])
		}
	}
	if j.tmp != "" { // empty once everything is unmounted
		_ = os.Remove(j.mnt)
		_ = os.Remove(j.tmp)
	}
	for _, vg := range j.vgs {
		_, _ = j.lvmRun("vgchange", "-an", vg)
	}
	for _, t := range j.disks {
		if t.loop != "" {
			_, _ = j.run("losetup", "-d", t.loop)
		}
	}
}

func human(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

// inRoot changes files of the restored system. Links in it are followed only
// inside it: a backup can hold /.autorelabel as a link to a file of the
// machine that restores.
func (j *restoreJob) inRoot(fn func(r *os.Root) error) error {
	r, err := os.OpenRoot(j.mnt)
	if err != nil {
		return err
	}
	defer r.Close()
	return fn(r)
}

// adaptNetwork rewrites network settings that only apply to the old
// network cards: netplan "match: macaddress" (common in cloud images) and
// udev persistent-net rules.
func (j *restoreJob) adaptNetwork() {
	_ = j.inRoot(func(r *os.Root) error { j.adaptNetworkIn(r); return nil })
}

func (j *restoreJob) adaptNetworkIn(r *os.Root) {
	for _, e := range readDir(r, "etc/netplan") {
		if !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		f := filepath.Join("etc/netplan", e.Name())
		b, perm, err := readConfig(r, f)
		if err != nil {
			continue
		}
		var out []string
		changed := false
		for _, line := range strings.Split(string(b), "\n") {
			t := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(t, "macaddress:"):
				indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
				out = append(out, indent+`name: "e*"`)
				changed = true
				continue
			case strings.HasPrefix(t, "set-name:"):
				changed = true
				continue
			}
			out = append(out, line)
		}
		if changed {
			if err := r.WriteFile(f, []byte(strings.Join(out, "\n")), perm); err != nil {
				continue
			}
			j.res.Notes = append(j.res.Notes, fmt.Sprintf("/%s: network settings now apply to any wired interface instead of the old MAC address", f))
		}
	}
	const rules = "etc/udev/rules.d/70-persistent-net.rules"
	if r.Rename(rules, rules+".backupzit-old") == nil {
		j.res.Notes = append(j.res.Notes, "/etc/udev/rules.d/70-persistent-net.rules disabled (bound to the old network cards)")
	}
	if b, _, err := readConfig(r, "etc/network/interfaces"); err == nil && strings.Contains(string(b), "hwaddress") {
		j.res.Notes = append(j.res.Notes, "/etc/network/interfaces refers to MAC addresses; check the network settings of the restored system")
	}
}

// checkTools makes sure the programs needed for this layout exist (a Linux
// live system may lack some) and names the packages to install.
func (j *restoreJob) checkTools() error {
	need := map[string]string{"wipefs": "util-linux", "blockdev": "util-linux", "losetup": "util-linux", "mount": "util-linux", "lsblk": "util-linux", "unshare": "util-linux"}
	for _, t := range j.disks {
		switch t.disk.Table {
		case "gpt":
			need["sgdisk"] = "gdisk"
		case "dos":
			need["sfdisk"] = "fdisk"
		}
	}
	for _, fs := range append(append([]repo.SystemFS{}, j.lay.FileSystems...), j.lay.Swap...) {
		switch fs.Type {
		case "ext2", "ext3", "ext4":
			need["mkfs."+fs.Type] = "e2fsprogs"
		case "xfs":
			need["mkfs.xfs"] = "xfsprogs"
		case "vfat":
			need["mkfs.vfat"] = "dosfstools"
		case "swap":
			need["mkswap"] = "util-linux"
		}
	}
	if len(j.lay.VGs) > 0 {
		need["pvcreate"], need["vgcfgrestore"], need["vgchange"] = "lvm2", "lvm2", "lvm2"
	}
	var missing []string
	pkgs := map[string]bool{}
	for tool, pkg := range need {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
			pkgs[pkg] = true
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	var p []string
	for k := range pkgs {
		p = append(p, k)
	}
	sort.Strings(p)
	return fmt.Errorf("missing programs %s; install the packages %s (e.g. apt install %s)", strings.Join(missing, ", "), strings.Join(p, ", "), strings.Join(p, " "))
}

// selinuxRelabel makes a restored SELinux system (RHEL, Rocky, Alma, Fedora)
// relabel its files on the first boot. The files keep their labels from the
// backup, but the root folder of each file system is not a file of the
// backup and stays unlabeled; with SELinux enforcing, that alone blocks
// every program ("libc.so.6: Permission denied"). /.autorelabel makes the
// system relabel everything once and restart, as after a restore with
// Relax-and-Recover.
func (j *restoreJob) selinuxRelabel() {
	var config []byte
	if err := j.inRoot(func(r *os.Root) (err error) {
		config, _, err = readConfig(r, "etc/selinux/config")
		return err
	}); err != nil || !selinuxActive(config) {
		return
	}
	if err := j.inRoot(func(r *os.Root) error {
		f, err := createNew(r, ".autorelabel", 0o644)
		if err != nil {
			return err
		}
		return f.Close()
	}); err != nil {
		j.res.Notes = append(j.res.Notes, "SELinux: could not request a relabel on the first boot ("+err.Error()+"); run fixfiles -F onboot in the restored system")
		return
	}
	j.res.Notes = append(j.res.Notes, "SELinux: the restored system relabels its files on the first boot and restarts once")
}
