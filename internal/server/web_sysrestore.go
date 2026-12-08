package server

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/max-zit/backupzit/internal/sysbackup"
)

// LinuxDisks decodes the disks a Linux agent reported; ok is false before
// it reported any (older agents, Windows and Macs).
func (a Agent) LinuxDisks() (disks []sysbackup.BlockDisk, ok bool) {
	if len(a.BlockDisks) == 0 || json.Unmarshal(a.BlockDisks, &disks) != nil {
		return nil, false
	}
	return disks, true
}

// checkReportedTarget refuses a target the agent reported in use: a disk
// with a mounted file system or active swap (the agent checks again).
func checkReportedTarget(a Agent, dev string) error {
	disks, _ := a.LinuxDisks()
	for _, d := range disks {
		if d.Path == dev && d.InUse() {
			return fmt.Errorf("%s on %s is in use (%s); choose an unused disk", dev, a.Hostname, strings.Join(d.Mounts, ", "))
		}
	}
	return nil
}

// sysDiskRow is a disk of a Linux system backup in the restore form.
type sysDiskRow struct {
	Name, Model, Table string
	Size               uint64
	Root               bool
	VGs                []string
	FileSystems        []sysFSRow
	// Cells hold the target field of each Linux agent; the form shows the
	// chosen agent's.
	Cells []sysCell
}

// sysCell is the target field of one disk of the backup on one agent.
type sysCell struct {
	AgentID int64
	// Field is the form name: device_<id> for the disk with /,
	// extra_target_<id> for the others.
	Field    string
	Root     bool
	Reported bool
	Disks    []sysbackup.BlockDisk
	Pick     string
	Need     uint64 // size of the original disk
}

type sysFSRow struct {
	Device, Type, MountPoint string
	Size                     uint64
}

// sysTargetAgent is a Linux agent with the disks it offers as targets.
type sysTargetAgent struct {
	Agent    Agent
	Reported bool
	Disks    []sysbackup.BlockDisk
	// Pick is the preselected target per disk of the backup ("" none).
	Pick map[string]string
}

// partOf matches the partition suffix of a kernel device name: sda2,
// nvme0n1p2.
var partOf = regexp.MustCompile(`^p?[0-9]+$`)

// systemDiskRows lists the disks of a system backup with their file
// systems. Backups of agents before 0.71.3 do not tell which disk holds a
// logical volume; those file systems come back as other.
func systemDiskRows(sys *systemDetails) (rows []sysDiskRow, other []sysFSRow) {
	if sys == nil {
		return nil, nil
	}
	placed := map[string]bool{}
	for _, d := range sys.Disks {
		row := sysDiskRow{Name: d.Name, Model: d.Model, Table: d.Table, Size: d.Size, Root: d.Root, VGs: d.VGs}
		for _, fs := range sys.FileSystems {
			mine := false
			if d.Devices != nil {
				for _, dev := range d.Devices {
					mine = mine || dev == fs.Device
				}
			} else if !strings.Contains(fs.Device, "/") {
				rest, ok := strings.CutPrefix(fs.Device, d.Name)
				mine = ok && (rest == "" || partOf.MatchString(rest))
			}
			if mine && !placed[fs.Device] {
				placed[fs.Device] = true
				row.FileSystems = append(row.FileSystems, sysFSRow{fs.Device, fs.Type, fs.MountPoint, fs.Size})
			}
		}
		rows = append(rows, row)
	}
	// The form restores the disk marked Root onto the first target: a
	// backup without / on a disk still gets one.
	hasRoot := false
	for _, r := range rows {
		hasRoot = hasRoot || r.Root
	}
	if !hasRoot && len(rows) > 0 {
		rows[0].Root = true
	}
	for _, fs := range sys.FileSystems {
		if !placed[fs.Device] {
			other = append(other, sysFSRow{fs.Device, fs.Type, fs.MountPoint, fs.Size})
		}
	}
	return rows, other
}

// systemTargets lists the Linux agents with their disks and a preselected
// target per disk of the backup: the disk of the same name, then any
// other large enough. An installed system gets only empty disks
// preselected; a machine booted from the recovery ISO also disks that hold
// data (usually the old system's), but further disks only by name.
func systemTargets(rows []sysDiskRow, agents []Agent) []sysTargetAgent {
	var out []sysTargetAgent
	for _, a := range linuxAgents(agents) {
		t := sysTargetAgent{Agent: a, Pick: map[string]string{}}
		t.Disks, t.Reported = a.LinuxDisks()
		taken := map[string]bool{}
		usable := func(d sysbackup.BlockDisk, need uint64) bool {
			return !d.InUse() && !d.ReadOnly && !taken[d.Path] && d.Size >= need && (a.Recovery || d.Empty())
		}
		pick := func(row sysDiskRow, anyName bool) {
			for _, byName := range []bool{true, false} {
				if !byName && !anyName {
					return
				}
				for _, d := range t.Disks {
					if (!byName || d.Name == row.Name) && usable(d, row.Size) {
						t.Pick[row.Name], taken[d.Path] = d.Path, true
						return
					}
				}
			}
		}
		for _, row := range rows {
			if row.Root {
				pick(row, true)
			}
		}
		if a.Recovery {
			for _, row := range rows {
				if !row.Root {
					pick(row, false)
				}
			}
		}
		out = append(out, t)
	}
	return out
}

// systemForm is the disk part of the system restore form: the disks of
// the backup, each with a target field per Linux agent. A backup without
// a disk list gets one row for the target of /.
func systemForm(sys *systemDetails, agents []Agent) (rows []sysDiskRow, other []sysFSRow, targets []sysTargetAgent) {
	rows, other = systemDiskRows(sys)
	if len(rows) == 0 {
		rows = []sysDiskRow{{Root: true}}
	}
	targets = systemTargets(rows, agents)
	for i := range rows {
		for _, t := range targets {
			field := fmt.Sprintf("extra_target_%d", t.Agent.ID)
			if rows[i].Root {
				field = fmt.Sprintf("device_%d", t.Agent.ID)
			}
			rows[i].Cells = append(rows[i].Cells, sysCell{AgentID: t.Agent.ID, Field: field, Root: rows[i].Root,
				Reported: t.Reported, Disks: t.Disks, Pick: t.Pick[rows[i].Name], Need: rows[i].Size})
		}
	}
	return rows, other, targets
}
